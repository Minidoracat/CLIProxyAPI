package management

import (
	"math"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usage"
)

func TestUsageChartsJSON(t *testing.T) {
	end := time.Date(2026, 3, 14, 16, 24, 0, 0, time.UTC)
	c := newUsageCharts("7h", end.Add(-7*time.Hour), end, time.FixedZone("UTC+8", 8*3600), nil)
	c.add("m", end, false, usage.TokenStats{TotalTokens: 42})
	c.finish()
	response := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(response)
	ctx.JSON(200, c)
	body := response.Body.String()
	if ojson.Get(body, "daily.1.date").String() != "2026-03-15" || ojson.Get(body, "daily.1.start").Exists() ||
		ojson.Get(body, "hourly.7.start").String() != "2026-03-14T16:00:00Z" || ojson.Get(body, "hourly.7.date").Exists() ||
		ojson.Get(body, "hourly.7.models.m.tokens").Int() != 42 || ojson.Get(body, "minutes.59.tokens.total_tokens").Int() != 42 {
		t.Fatal("chart data cannot be read using the panel's calendar, instant and model keys")
	}
}

func TestUsageChartsCompleteWindow(t *testing.T) {
	const model = "gpt-6.2-sol"
	end := time.Date(2026, 3, 14, 16, 24, 0, 0, time.UTC)
	start := end.Add(-7 * 24 * time.Hour)
	prices := map[string]config.ModelPrice{model: {Prompt: 2, Completion: 10, Cache: 0.1}}
	c := newUsageCharts("7d", start, end, time.FixedZone("UTC+8", 8*3600), prices)
	short := usage.TokenStats{InputTokens: 150000, TotalTokens: 150000}
	long := usage.TokenStats{InputTokens: 300000, OutputTokens: 1000, CachedTokens: 200000, ReasoningTokens: 50, TotalTokens: 301000}
	c.add(model, end, false, long)
	c.add(model, start, true, short)
	c.add(model, start.Add(time.Minute), false, short)
	c.add("free", end.Add(-time.Hour), false, short)
	c.add("free", end.Add(-time.Minute), true, short)
	c.finish()
	if len(c.Hourly) != 169 || len(c.Daily) != 8 || c.Daily[0].Date != "2026-03-08" || c.Daily[7].Date != "2026-03-15" || c.Daily[1].Requests != 0 {
		t.Fatalf("missing partial hours or local calendar days: %d hours, %d days", len(c.Hourly), len(c.Daily))
	}
	for _, series := range [][]chartBucket{c.Hourly, c.Daily} {
		var requests, failed, tokens, cached, reasoning int64
		var cost float64
		for _, b := range series {
			requests += b.Requests
			failed += b.Failed
			tokens += b.Tokens.TotalTokens
			cached += b.Tokens.CachedTokens
			reasoning += b.Tokens.ReasoningTokens
			cost += b.Cost
		}
		if requests != 5 || failed != 2 || tokens != 901000 || cached != 200000 || reasoning != 50 || math.Abs(cost-1.055) > 1e-10 {
			t.Fatalf("requests=%d failures=%d tokens=%d cache=%d reasoning=%d cost=%v", requests, failed, tokens, cached, reasoning, cost)
		}
		if m := series[0].Models[model]; m.Requests != 2 || m.Tokens != 300000 {
			t.Fatalf("per-model data: %+v", m)
		}
	}
	if len(c.Minutes) != 60 || c.Minutes[0].Requests != 1 || c.Minutes[59].Requests != 2 || math.Abs(c.Minutes[59].Cost-.455) > 1e-10 {
		t.Fatal("minute buckets did not include both interval endpoints")
	}
	if len(c.Health) != 672 || c.Health[0].Rate != .5 || c.Health[1].Rate != -1 || c.Health[671].Rate != .5 || c.Health[668].Success != 1 {
		t.Fatal("health counts at start, interior boundary or end are incorrect")
	}
}

func TestUsageChartsTimeZones(t *testing.T) {
	for _, tc := range []struct {
		zone, instant, date string
		minute              int
	}{
		{"Asia/Kolkata", "2026-04-17T19:25:00Z", "2026-04-18", 30},
		{"Asia/Kathmandu", "2026-04-17T19:25:00Z", "2026-04-18", 15},
		{"America/Havana", "2026-03-08T05:25:00Z", "2026-03-08", 0},
		{"America/New_York", "2026-03-08T08:25:00Z", "2026-03-08", 0},
		{"America/New_York", "2026-11-01T07:25:00Z", "2026-11-01", 0},
		{"Australia/Lord_Howe", "2026-10-03T15:45:00Z", "2026-10-04", 30},
	} {
		t.Run(tc.zone+tc.instant, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			end, err := time.Parse(time.RFC3339, tc.instant)
			if err != nil {
				t.Fatal(err)
			}
			start := end.Add(-7 * time.Hour)
			c := newUsageCharts("7h", start, end, loc, nil)
			for ts := start; !ts.After(end); ts = ts.Add(time.Minute) {
				c.add("m", ts, false, usage.TokenStats{})
			}
			c.finish()
			last := c.Hourly[len(c.Hourly)-1]
			if last.Start.Minute() != tc.minute || c.Daily[len(c.Daily)-1].Date != tc.date || len(c.Health) != 0 {
				t.Fatalf("last hour %s, last day %s", last.Start, c.Daily[len(c.Daily)-1].Date)
			}
			var count int64
			for i, b := range c.Hourly {
				if b.Requests < 1 || b.Requests > 60 || i > 0 && !b.Start.After(c.Hourly[i-1].Start) {
					t.Fatalf("missing or merged hour %s: %d requests", b.Start, b.Requests)
				}
				count += b.Requests
			}
			if count != 421 {
				t.Fatalf("lost requests: %d", count)
			}
		})
	}
}

func TestUsageChartsAllTimeHistory(t *testing.T) {
	end := time.Date(2026, 4, 1, 12, 30, 0, 0, time.UTC)
	c := newUsageCharts("all", time.Unix(0, 0), end, time.UTC, nil)
	c.add("m", end.Add(-24*time.Hour-time.Microsecond), true, usage.TokenStats{})
	c.add("m", end.Add(-10*24*time.Hour), false, usage.TokenStats{})
	c.finish()
	if len(c.Daily) != 11 || c.Daily[0].Requests != 1 || c.Daily[9].Requests != 1 || len(c.Hourly) != 25 || c.Hourly[0].Requests != 0 {
		t.Fatal("history and most recent 24 hours must have separate cutoffs")
	}
	empty := newUsageCharts("all", time.Unix(0, 0), end, time.UTC, nil)
	empty.finish()
	if empty.Daily == nil || len(empty.Daily) != 0 || empty.Health[0].Rate != -1 {
		t.Fatal("no retained history must produce an empty daily series and idle health")
	}
}
