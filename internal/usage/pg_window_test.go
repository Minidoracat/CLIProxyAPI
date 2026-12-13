package usage

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestPGWindowSnapshot(t *testing.T) {
	ctx := context.Background()
	schema := fmt.Sprintf("usage_window_%d", time.Now().UnixNano())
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
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(7 * 24 * time.Hour)
	rows := []pgDetail{
		{RecordedAt: start.Add(-time.Microsecond), StatsKey: "old"},
		{RecordedAt: end.Add(time.Microsecond), StatsKey: "future"},
		{RecordedAt: start, StatsKey: "a", Model: model, Failed: true, InputTokens: 300000, CachedTokens: 200000, OutputTokens: 10, TotalTokens: 300010},
		{RecordedAt: start, StatsKey: "b", TotalTokens: 1, InputTokens: 1},
	}
	for i := range 201 {
		rows = append(rows, pgDetail{RecordedAt: end, StatsKey: "a", Model: model, LatencyMs: int64(i), InputTokens: 2000, TotalTokens: 2000})
	}
	if err := store.InsertDetails(ctx, rows); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{2, 203} {
		var visited, failed, tokens int64
		visit := func(_ string, _ time.Time, failure bool, t TokenStats) {
			visited++
			tokens += t.TotalTokens
			if failure {
				failed++
			}
		}
		s, truncated, err := store.LoadWindowSnapshot(ctx, start, end, limit, visit)
		if err != nil {
			t.Fatal(err)
		}
		if visited != s.TotalRequests || tokens != s.TotalTokens || failed != s.FailureCount {
			t.Fatalf("limit %d: chart rows=%d tokens=%d failed=%d", limit, visited, tokens, failed)
		}
		visited, failed, tokens = 0, 0, 0
		if err := store.VisitChartHistory(ctx, start, end, visit); err != nil {
			t.Fatal(err)
		}
		if visited != s.TotalRequests || tokens != s.TotalTokens || failed != s.FailureCount {
			t.Fatalf("history rows=%d tokens=%d failed=%d", visited, tokens, failed)
		}
		a := s.APIs["a"]
		m := a.Models[model]
		if details := s.APIs["b"].Models["unknown"].Details; details == nil || (truncated && len(details) != 0) {
			t.Fatalf("limit %d: expected an array of retained events, got %#v", limit, details)
		}
		if truncated != (limit < 203) || len(s.APIs) != 2 || s.TotalRequests != 203 || s.TotalTokens != 702011 || s.SuccessCount != 202 || s.FailureCount != 1 || s.APIs["b"].Models["unknown"].SuccessCount != 1 {
			t.Fatalf("limit %d: truncated=%v requests=%d tokens=%d successes=%d failures=%d", limit, truncated, s.TotalRequests, s.TotalTokens, s.SuccessCount, s.FailureCount)
		}
		if a.TotalRequests != 202 || a.SuccessCount != 201 || a.FailureCount != 1 || a.TotalTokens != 702010 || m.TotalTokens != a.TotalTokens || m.TotalRequests != 202 || m.SuccessCount != 201 || m.FailureCount != 1 {
			t.Fatalf("limit %d: api or model totals do not match window", limit)
		}
		if !m.TokenStatsComplete || !m.LongContextComplete || m.Tokens.InputTokens != 702000 || m.LongContextTokens.InputTokens != 300000 || m.LongContextTokens.CachedTokens != 200000 {
			t.Fatalf("limit %d: tokens=%+v long=%+v", limit, m.Tokens, m.LongContextTokens)
		}
		if len(m.Details) != min(202, limit) || m.Details[len(m.Details)-2].LatencyMs != 199 || m.Details[len(m.Details)-1].LatencyMs != 200 {
			t.Fatalf("limit %d: wrong recent events or order", limit)
		}
	}
	empty, truncated, err := store.LoadWindowSnapshot(ctx, start.Add(time.Hour), end.Add(-time.Hour), 2, nil)
	if err != nil || truncated || empty.TotalRequests != 0 || len(empty.APIs) != 0 {
		t.Fatalf("empty interval: %+v, truncated=%v, err=%v", empty, truncated, err)
	}
}
