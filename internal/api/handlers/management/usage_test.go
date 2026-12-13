package management

import (
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/redisqueue"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usage"
)

func TestGetUsageQueuePopsRequestedRecords(t *testing.T) {
	withManagementUsageQueue(t, func() {
		redisqueue.Enqueue([]byte(`{"id":1}`))
		redisqueue.Enqueue([]byte(`{"id":2}`))
		redisqueue.Enqueue([]byte(`{"id":3}`))

		rec := httptest.NewRecorder()
		ginCtx, _ := gin.CreateTestContext(rec)
		ginCtx.Request = httptest.NewRequest(http.MethodGet, "/v0/management/usage-queue?count=2", nil)

		h := &Handler{}
		h.GetUsageQueue(ginCtx)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d body=%s", rec.Code, http.StatusOK, rec.Body.String())
		}

		var payload []json.RawMessage
		if errUnmarshal := json.Unmarshal(rec.Body.Bytes(), &payload); errUnmarshal != nil {
			t.Fatalf("unmarshal response: %v", errUnmarshal)
		}
		if len(payload) != 2 {
			t.Fatalf("response records = %d, want 2", len(payload))
		}
		requireRecordID(t, payload[0], 1)
		requireRecordID(t, payload[1], 2)

		remaining := redisqueue.PopOldest(10)
		if len(remaining) != 1 || string(remaining[0]) != `{"id":3}` {
			t.Fatalf("remaining queue = %q, want third item only", remaining)
		}
	})
}

func TestGetUsageQueueInvalidCountDoesNotPop(t *testing.T) {
	withManagementUsageQueue(t, func() {
		redisqueue.Enqueue([]byte(`{"id":1}`))

		rec := httptest.NewRecorder()
		ginCtx, _ := gin.CreateTestContext(rec)
		ginCtx.Request = httptest.NewRequest(http.MethodGet, "/v0/management/usage-queue?count=0", nil)

		h := &Handler{}
		h.GetUsageQueue(ginCtx)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
		}

		remaining := redisqueue.PopOldest(10)
		if len(remaining) != 1 || string(remaining[0]) != `{"id":1}` {
			t.Fatalf("remaining queue = %q, want original item", remaining)
		}
	})
}

func withManagementUsageQueue(t *testing.T, fn func()) {
	t.Helper()

	prevQueueEnabled := redisqueue.Enabled()
	redisqueue.SetEnabled(false)
	redisqueue.SetEnabled(true)

	defer func() {
		redisqueue.SetEnabled(false)
		redisqueue.SetEnabled(prevQueueEnabled)
	}()

	fn()
}

func requireRecordID(t *testing.T, raw json.RawMessage, want int) {
	t.Helper()

	var payload struct {
		ID int `json:"id"`
	}
	if errUnmarshal := json.Unmarshal(raw, &payload); errUnmarshal != nil {
		t.Fatalf("unmarshal record: %v", errUnmarshal)
	}
	if payload.ID != want {
		t.Fatalf("record id = %d, want %d", payload.ID, want)
	}
}

func TestEnrichSnapshotWithCostsUsesCompleteAggregateTokens(t *testing.T) {
	snapshot := usage.StatisticsSnapshot{
		APIs: map[string]usage.APISnapshot{
			"test-key": {
				Models: map[string]usage.ModelSnapshot{
					"gpt-5.6-sol": {
						TotalRequests:      250,
						TotalTokens:        30000,
						Tokens:             usage.TokenStats{InputTokens: 25000, OutputTokens: 5000, CachedTokens: 10000, TotalTokens: 30000},
						TokenStatsComplete: true,
						Details: []usage.RequestDetail{{
							Tokens: usage.TokenStats{InputTokens: 100, OutputTokens: 20, CachedTokens: 40, TotalTokens: 120},
						}},
					},
				},
			},
		},
	}
	prices := map[string]config.ModelPrice{
		"gpt-5.6-sol": {Prompt: 5, Completion: 30, Cache: 0.5},
	}

	enrichSnapshotWithCosts(&snapshot, prices)

	model := snapshot.APIs["test-key"].Models["gpt-5.6-sol"]
	want := float64(15000)/1_000_000*5 + float64(10000)/1_000_000*0.5 + float64(5000)/1_000_000*30
	if math.Abs(model.TotalCost-want) > 1e-12 {
		t.Fatalf("model TotalCost = %.12f, want %.12f", model.TotalCost, want)
	}
	if math.Abs(snapshot.TotalCost-want) > 1e-12 {
		t.Fatalf("snapshot TotalCost = %.12f, want %.12f", snapshot.TotalCost, want)
	}
	if model.Details[0].Cost == 0 {
		t.Fatal("retained detail cost was not populated")
	}
}

func TestEnrichSnapshotWithCostsUsesKnownPartialAggregateTokens(t *testing.T) {
	snapshot := usage.StatisticsSnapshot{
		APIs: map[string]usage.APISnapshot{
			"test-key": {
				Models: map[string]usage.ModelSnapshot{
					"gpt-5.5": {
						TotalRequests: 3,
						TotalTokens:   360,
						Tokens:        usage.TokenStats{InputTokens: 200, OutputTokens: 40, CachedTokens: 80, TotalTokens: 240},
						Details: []usage.RequestDetail{{
							Tokens: usage.TokenStats{InputTokens: 100, OutputTokens: 20, CachedTokens: 40, TotalTokens: 120},
						}},
					},
				},
			},
		},
	}
	prices := map[string]config.ModelPrice{
		"gpt-5.5": {Prompt: 5, Completion: 30, Cache: 0.5},
	}

	enrichSnapshotWithCosts(&snapshot, prices)

	model := snapshot.APIs["test-key"].Models["gpt-5.5"]
	want := tokenCost("gpt-5.5", model.Tokens, prices["gpt-5.5"])
	if math.Abs(model.TotalCost-want) > 1e-12 {
		t.Fatalf("model TotalCost = %.12f, want known aggregate %.12f", model.TotalCost, want)
	}
	if model.TotalCost <= model.Details[0].Cost {
		t.Fatalf("model TotalCost = %.12f, want more than retained detail %.12f", model.TotalCost, model.Details[0].Cost)
	}
}

func TestTokenCostTreatsClaudeInputAsUncached(t *testing.T) {
	tokens := usage.TokenStats{
		InputTokens:  10,
		OutputTokens: 20,
		CachedTokens: 100,
	}
	price := config.ModelPrice{Prompt: 3, Completion: 15, Cache: 0.3}

	want := float64(10)/1_000_000*3 + float64(100)/1_000_000*0.3 + float64(20)/1_000_000*15
	if got := tokenCost("claude-sonnet-4-6", tokens, price); math.Abs(got-want) > 1e-12 {
		t.Fatalf("tokenCost() = %.12f, want %.12f", got, want)
	}
}

func TestSetConfigKeepsDatabasePricesForUsage(t *testing.T) {
	file := &config.Config{ModelPrices: map[string]config.ModelPrice{"model": {Prompt: 9}}}
	h := &Handler{cfg: &config.Config{ModelPrices: map[string]config.ModelPrice{"model": {Prompt: 2}}}}
	h.SetModelPriceStore(&usage.PGStore{})
	h.SetConfig(file)
	if got := h.snapshotModelPrices()["model"].Prompt; got != 2 {
		t.Fatalf("price after watcher reload = %v, want database price 2", got)
	}
	h.configFilePath = filepath.Join(t.TempDir(), "config.yaml")
	router := gin.New()
	router.PUT("/v0/management/config.yaml", h.PutConfigYAML)
	router.PUT("/v8/management/config.yaml", h.ConfigV8)
	for _, path := range []string{"/v0/management/config.yaml", "/v8/management/config.yaml"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, path, strings.NewReader("model-prices: {model: {prompt: 9}}\n")))
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT %s: %d %s", path, rec.Code, rec.Body.String())
		}
		if got := h.snapshotModelPrices()["model"].Prompt; got != 2 {
			t.Fatalf("price after PUT %s = %v, want database price 2", path, got)
		}
	}
	h.SetModelPriceStore(nil)
	h.SetConfig(file)
	if got := h.snapshotModelPrices()["model"].Prompt; got != 9 {
		t.Fatalf("price without database = %v, want file price 9", got)
	}
}

func TestSnapshotModelPricesReturnsIndependentCopy(t *testing.T) {
	h := &Handler{cfg: &config.Config{
		ModelPrices: map[string]config.ModelPrice{
			"gpt-5.5": {Prompt: 1, Completion: 2, Cache: 0.1},
		},
	}}
	got := h.snapshotModelPrices()
	got["gpt-5.5"] = config.ModelPrice{Prompt: 9}
	delete(got, "gpt-5.5")
	if _, ok := h.cfg.ModelPrices["gpt-5.5"]; !ok {
		t.Fatal("mutating snapshot deleted live config map")
	}
	if h.cfg.ModelPrices["gpt-5.5"].Prompt != 1 {
		t.Fatalf("live price prompt = %v, want 1", h.cfg.ModelPrices["gpt-5.5"].Prompt)
	}
}
