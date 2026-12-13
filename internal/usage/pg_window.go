package usage

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// LoadWindowSnapshot aggregates the entire interval in one database snapshot.
// Only event samples are bounded; older rows still contribute to pricing and counts.
func (s *PGStore) LoadWindowSnapshot(ctx context.Context, start, end time.Time, maxDetails int, visit func(string, time.Time, bool, TokenStats)) (StatisticsSnapshot, bool, error) {
	query := fmt.Sprintf(`SELECT recorded_at, stats_key, model, source, auth_index, failed, latency_ms,
		input_tokens, output_tokens, reasoning_tokens, cached_tokens, total_tokens
		FROM %s WHERE recorded_at BETWEEN $1 AND $2 ORDER BY recorded_at DESC, id DESC`, s.detailsTable)
	rows, err := s.db.QueryContext(ctx, query, start, end)
	if err != nil {
		return StatisticsSnapshot{}, false, fmt.Errorf("query usage window: %w", err)
	}
	defer rows.Close()

	snapshot := StatisticsSnapshot{APIs: make(map[string]APISnapshot)}
	for rows.Next() {
		var key, model string
		var d RequestDetail
		t := &d.Tokens
		if err := rows.Scan(&d.Timestamp, &key, &model, &d.Source, &d.AuthIndex, &d.Failed, &d.LatencyMs,
			&t.InputTokens, &t.OutputTokens, &t.ReasoningTokens, &t.CachedTokens, &t.TotalTokens); err != nil {
			return StatisticsSnapshot{}, false, fmt.Errorf("scan usage window: %w", err)
		}
		if model == "" {
			model = "unknown"
		}
		api := snapshot.APIs[key]
		if api.Models == nil {
			api.Models = make(map[string]ModelSnapshot)
		}
		m, exists := api.Models[model]
		if !exists {
			m.Details = []RequestDetail{}
			m.TokenStatsComplete = true
			m.LongContextComplete = true
		}
		snapshot.TotalRequests++
		api.TotalRequests++
		m.TotalRequests++
		if d.Failed {
			snapshot.FailureCount++
			api.FailureCount++
			m.FailureCount++
		} else {
			snapshot.SuccessCount++
			api.SuccessCount++
			m.SuccessCount++
		}
		snapshot.TotalTokens += t.TotalTokens
		api.TotalTokens += t.TotalTokens
		m.TotalTokens += t.TotalTokens
		m.Tokens = addTokenStats(m.Tokens, *t)
		if LongContextRuleFor(model).Applies(*t) {
			m.LongContextTokens = addTokenStats(m.LongContextTokens, *t)
		}
		if visit != nil {
			visit(model, d.Timestamp, d.Failed, *t)
		}
		if snapshot.TotalRequests <= int64(maxDetails) {
			m.Details = append(m.Details, d)
		}
		api.Models[model] = m
		snapshot.APIs[key] = api
	}
	if err := rows.Err(); err != nil {
		return StatisticsSnapshot{}, false, fmt.Errorf("read usage window: %w", err)
	}
	for _, api := range snapshot.APIs {
		for _, m := range api.Models {
			slices.Reverse(m.Details)
		}
	}
	return snapshot, snapshot.TotalRequests > int64(maxDetails), nil
}

// VisitChartHistory skips the event sort, identifiers and snapshot construction
// when only the retained history is needed for the all-time charts.
func (s *PGStore) VisitChartHistory(ctx context.Context, start, end time.Time, visit func(string, time.Time, bool, TokenStats)) error {
	query := fmt.Sprintf(`SELECT recorded_at, model, failed, input_tokens, output_tokens,
		reasoning_tokens, cached_tokens, total_tokens
		FROM %s WHERE recorded_at BETWEEN $1 AND $2`, s.detailsTable)
	rows, err := s.db.QueryContext(ctx, query, start, end)
	if err != nil {
		return fmt.Errorf("query chart history: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ts time.Time
		var model string
		var failed bool
		var t TokenStats
		if err := rows.Scan(&ts, &model, &failed, &t.InputTokens, &t.OutputTokens, &t.ReasoningTokens, &t.CachedTokens, &t.TotalTokens); err != nil {
			return fmt.Errorf("scan chart history: %w", err)
		}
		if model == "" {
			model = "unknown"
		}
		visit(model, ts, failed, t)
	}
	return rows.Err()
}
