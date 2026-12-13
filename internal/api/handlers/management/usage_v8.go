package management

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

// GetUsageStatisticsV8 serves live all-time totals or a persisted rolling window.
func (h *Handler) GetUsageStatisticsV8(c *gin.Context) {
	window := c.Query("range")
	var duration time.Duration
	switch window {
	case "", "all":
		h.GetUsageStatistics(c)
		return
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
	if h.modelPriceStore == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "usage persistence unavailable"})
		return
	}
	const maxDetails = 20_000
	end := time.Now().UTC().Truncate(time.Microsecond)
	start := end.Add(-duration)
	ctx := c.Request.Context()
	snapshot, truncated, err := h.modelPriceStore.LoadWindowSnapshot(ctx, start, end, maxDetails)
	if err != nil {
		if ctx.Err() == nil {
			log.WithError(err).Warn("usage: window query failed")
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "usage persistence unavailable"})
		return
	}
	h.mu.Lock()
	var days int
	if h.cfg != nil {
		days = h.cfg.UsageStatisticsPersistence.RetentionDays
	}
	h.mu.Unlock()
	enrichSnapshotWithCosts(&snapshot, h.snapshotModelPrices())
	c.JSON(http.StatusOK, gin.H{
		"range":             window,
		"window":            gin.H{"start": start, "end": end},
		"usage":             snapshot,
		"failed_requests":   snapshot.FailureCount,
		"details_truncated": truncated,
		"retention_limited": days > 0 && time.Duration(days)*24*time.Hour < duration,
	})
}
