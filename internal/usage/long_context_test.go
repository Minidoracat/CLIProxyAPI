package usage

import (
	"context"
	"fmt"
	"testing"
	"time"

	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func TestLongContextClaudeGatewayCountsCacheOnce(t *testing.T) {
	const model = "claude-haiku-5-5"
	record := coreusage.Record{APIKey: "key", Model: model, Detail: coreusage.Detail{
		InputTokens: 100000, CachedTokens: 20000, OutputTokens: 500, TotalTokens: 100500,
		TokenBreakdown: coreusage.NewSeparateReasoningTokenBreakdown(100000, 20000, 0, 500, 0, 100500),
	}}
	stats := NewRequestStatistics()
	stats.Record(context.Background(), record)
	m := stats.Snapshot().APIs["key"].Models[model]
	row := recordToPGDetail(record, "key")
	if !tokenStatsEmpty(m.LongContextTokens) || m.Tokens.InputTokens != 80000 || row.InputTokens != 80000 {
		t.Fatalf("cache charged twice: in-memory=%+v, persisted input=%d", m, row.InputTokens)
	}
}

func TestLongContextPartialSnapshot(t *testing.T) {
	const model = "gpt-6.2-sol"
	long := TokenStats{InputTokens: 300000, TotalTokens: 300000}
	s := StatisticsSnapshot{APIs: map[string]APISnapshot{"key": {Models: map[string]ModelSnapshot{model: {
		TotalRequests: 3, TotalTokens: 900000, Tokens: TokenStats{InputTokens: 900000, TotalTokens: 900000}, TokenStatsComplete: true,
		Details: []RequestDetail{{Tokens: long}},
	}}}}}
	backfillModelTokenAggregates(&s, []modelTokenAggregate{{StatsKey: "key", Model: model, TotalRequests: 2, Tokens: long, LongContextComplete: true, LongContextTokens: long}})
	stats := NewRequestStatistics()
	stats.ReplaceFromSnapshot(s)
	for range DefaultMaxDetailsPerModel {
		stats.Record(context.Background(), coreusage.Record{APIKey: "key", Model: model, Detail: coreusage.Detail{InputTokens: 5000}})
	}
	stats.ReplaceFromSnapshot(stats.Snapshot())
	m := stats.Snapshot().APIs["key"].Models[model]
	if m.LongContextComplete || m.LongContextTokens != long {
		t.Fatalf("partial history: complete=%v tokens=%+v", m.LongContextComplete, m.LongContextTokens)
	}
}

func TestLongContextPostgresBackfill(t *testing.T) {
	ctx := context.Background()
	schema := fmt.Sprintf("long_context_test_%d", time.Now().UnixNano())
	store, err := NewPGStore(ctx, skipIfNoPG(t), schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := store.db.ExecContext(ctx, "DROP SCHEMA "+pgQuoteIdentifier(schema)+" CASCADE"); err != nil {
			t.Error(err)
		}
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	const model = "gpt-6.2-sol"
	t0 := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	rows := []pgDetail{
		{StatsKey: "k", Model: model, RecordedAt: t0, InputTokens: 300000, CachedTokens: 200000, OutputTokens: 500, TotalTokens: 300500},
		{StatsKey: "k", Model: model, RecordedAt: t0.Add(time.Minute), InputTokens: 272000, CachedTokens: 270000, TotalTokens: 272000},
	}
	if err := store.InsertDetails(ctx, rows); err != nil {
		t.Fatal(err)
	}
	id, err := store.LastDetailID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	old := StatisticsSnapshot{TotalRequests: 2, TotalTokens: 572500, APIs: map[string]APISnapshot{"k": {Models: map[string]ModelSnapshot{model: {
		TotalRequests: 2, TotalTokens: 572500, TokenStatsComplete: true, Tokens: TokenStats{InputTokens: 572000, OutputTokens: 500, CachedTokens: 470000, TotalTokens: 572500},
		Details: []RequestDetail{{Timestamp: rows[1].RecordedAt, Tokens: TokenStats{InputTokens: 272000, CachedTokens: 270000, TotalTokens: 272000}}},
	}}}}}
	if err := store.UpsertSnapshot(ctx, snapshotStateName, old, id); err != nil {
		t.Fatal(err)
	}
	rows[0].RecordedAt = t0.Add(2 * time.Minute)
	if err := store.InsertDetails(ctx, rows[:1]); err != nil {
		t.Fatal(err)
	}
	want := TokenStats{InputTokens: 600000, CachedTokens: 400000, OutputTokens: 1000, TotalTokens: 601000}
	for i := range 2 {
		stats := NewRequestStatistics()
		if err := BootstrapFromPG(store, stats); err != nil {
			t.Fatal(err)
		}
		s := stats.Snapshot()
		m := s.APIs["k"].Models[model]
		if !m.LongContextComplete || m.LongContextTokens != want || m.TotalRequests != 3 {
			t.Fatalf("restore %d: %+v", i, m)
		}
		if i == 0 {
			last, err := store.LastDetailID(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.UpsertSnapshot(ctx, snapshotStateName, s, last); err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.ExecContext(ctx, "DELETE FROM "+store.detailsTable+" WHERE id <= $1", id); err != nil {
				t.Fatal(err)
			}
		}
	}
}
