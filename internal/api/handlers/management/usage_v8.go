package management

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usage"
	log "github.com/sirupsen/logrus"
)

// GetUsageStatisticsV8 serves live all-time totals or a persisted rolling window.
func (h *Handler) GetUsageStatisticsV8(c *gin.Context) {
	window := c.Query("range")
	tz, withCharts := c.GetQuery("tz")
	var duration time.Duration
	switch window {
	case "", "all":
		if !withCharts {
			h.GetUsageStatistics(c)
			return
		}
		window = "all"
	case "7h":
		duration = 7 * time.Hour
	case "24h":
		duration = 24 * time.Hour
	case "7d":
		duration = 7 * 24 * time.Hour
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "range must be all, 7h, 24h or 7d"})
		return
	}
	var loc *time.Location
	if withCharts {
		var err error
		loc, err = time.LoadLocation(tz)
		if tz == "" || tz == "Local" || err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "tz must be an IANA time zone"})
			return
		}
	}
	if h.modelPriceStore == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "usage persistence unavailable"})
		return
	}
	h.mu.Lock()
	var days int
	if h.cfg != nil {
		days = h.cfg.UsageStatisticsPersistence.RetentionDays
	}
	h.mu.Unlock()
	end := time.Now().UTC().Truncate(time.Microsecond)
	start := end.Add(-duration)
	if window == "all" {
		start = time.Unix(0, 0).UTC()
		if days > 0 {
			start = end.AddDate(0, 0, -days)
		}
	}
	prices := h.snapshotModelPrices()
	var charts *usageCharts
	var visit func(string, time.Time, bool, usage.TokenStats)
	if withCharts {
		charts = newUsageCharts(window, start, end, loc, prices)
		visit = charts.add
	}
	const maxDetails = 20_000
	ctx := c.Request.Context()
	var snapshot usage.StatisticsSnapshot
	var truncated bool
	var err error
	if window == "all" {
		err = h.modelPriceStore.VisitChartHistory(ctx, start, end, visit)
		snapshot = h.usageStats.Snapshot()
	} else {
		snapshot, truncated, err = h.modelPriceStore.LoadWindowSnapshot(ctx, start, end, maxDetails, visit)
	}
	if err != nil {
		if ctx.Err() == nil {
			log.WithError(err).Warn("usage: window query failed")
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "usage persistence unavailable"})
		return
	}
	enrichSnapshotWithCosts(&snapshot, prices)
	result := gin.H{
		"range":             window,
		"window":            gin.H{"start": start, "end": end},
		"usage":             snapshot,
		"failed_requests":   snapshot.FailureCount,
		"details_truncated": truncated,
		"retention_limited": days > 0 && (window == "all" || time.Duration(days)*24*time.Hour < duration),
	}
	if withCharts {
		charts.finish()
		result["charts"] = charts
	}
	c.JSON(http.StatusOK, result)
}
