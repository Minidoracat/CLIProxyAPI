package management

import (
	"math"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usage"
)

func TestLongContextRequestCost(t *testing.T) {
	price := config.ModelPrice{Prompt: 2, Completion: 10, Cache: 0.1}
	for _, tc := range []struct {
		model                string
		input, cached, total int64
		want                 float64
	}{
		{"gpt-6.2-sol", 272000, 200000, 0, .174},
		{"gpt-6.2-sol", 272001, 200000, 0, .343004},
		{"gpt-6.1-sol-fast", 300000, 0, 0, 1.215},
		{"gpt-5.6-sol-fast", 300000, 0, 0, 1.215},
		{"gpt-5.4-mini", 300000, 0, 0, .61},
		{"gemini-3.1-pro-high", 200000, 100000, 0, .22},
		{"gemini-2.5-pro", 200001, 100000, 0, .435004},
		{"grok-4.7", 199999, 0, 0, .409998},
		{"grok-4.7", 200000, 100000, 0, .44},
		{"grok-4.7-build-fast", 200000, 100000, 0, .44},
		{"muse-ember-1.0", 200000, 0, 0, .41},
		{"muse-ember-1.0", 200001, 0, 0, 1.230006},
		{"claude-haiku-5-5", 80000, 20000, 101000, .172},
		{"claude-haiku-5.5", 80001, 20000, 101001, .86001},
		{"claude-haiku-5-5", 80000, 20000, 101001, .86},
		{"claude-sonnet-4-6", 500000, 100000, 0, 1.02},
		{"unpriced-tier", 900000, 0, 0, 1.81},
	} {
		tokens := usage.TokenStats{InputTokens: tc.input, CachedTokens: tc.cached, TotalTokens: tc.total, OutputTokens: 1000}
		if got := tokenCost(tc.model, tokens, price); math.Abs(got-tc.want) > 1e-10 {
			t.Errorf("%s %+v: got %.9f, want %.9f", tc.model, tokens, got, tc.want)
		}
	}
}

func TestLongContextCostsAfterEvictionAndRestore(t *testing.T) {
	const model = "gpt-6.2-sol"
	stats := usage.NewRequestStatistics()
	merge := func(details []usage.RequestDetail) {
		stats.MergeSnapshot(usage.StatisticsSnapshot{APIs: map[string]usage.APISnapshot{"key": {Models: map[string]usage.ModelSnapshot{model: {Details: details}}}}})
	}
	check := func(price config.ModelPrice, want, last float64) {
		t.Helper()
		s := stats.Snapshot()
		enrichSnapshotWithCosts(&s, map[string]config.ModelPrice{model: price})
		a := s.APIs["key"]
		m := a.Models[model]
		for _, got := range []float64{s.TotalCost, a.TotalCost, m.TotalCost} {
			if math.Abs(got-want) > 1e-10 {
				t.Fatalf("cost %v, want %v", got, want)
			}
		}
		if got := m.Details[len(m.Details)-1].Cost; math.Abs(got-last) > 1e-10 {
			t.Fatalf("last cost %v, want %v", got, last)
		}
	}
	request := func(id, input int64) usage.RequestDetail {
		return usage.RequestDetail{Timestamp: time.Unix(id, 0), Tokens: usage.TokenStats{InputTokens: input, OutputTokens: 1000}}
	}
	price := config.ModelPrice{Prompt: 2, Completion: 10}
	merge([]usage.RequestDetail{request(1, 150000), request(2, 150000)})
	check(price, .62, .31)
	merge([]usage.RequestDetail{request(3, 300000)})
	check(price, .62+1.215, 1.215)
	short := make([]usage.RequestDetail, usage.DefaultMaxDetailsPerModel)
	for i := range short {
		short[i] = request(int64(i)+4, 1000)
	}
	merge(short)
	stats.ReplaceFromSnapshot(stats.Snapshot())
	check(price, .62+1.215+float64(len(short))*.012, .012)
	check(config.ModelPrice{Prompt: 4, Completion: 20}, 2*(.62+1.215+float64(len(short))*.012), .024)
}
