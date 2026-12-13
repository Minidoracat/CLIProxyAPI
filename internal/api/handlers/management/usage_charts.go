package management

import (
	"slices"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usage"
)

type chartModel struct {
	Requests int64 `json:"requests"`
	Tokens   int64 `json:"tokens"`
}

type chartBucket struct {
	Start    time.Time             `json:"start,omitzero"`
	Date     string                `json:"date,omitempty"`
	Requests int64                 `json:"requests"`
	Failed   int64                 `json:"failed"`
	Tokens   usage.TokenStats      `json:"tokens"`
	Cost     float64               `json:"cost"`
	Models   map[string]chartModel `json:"models,omitempty"`
}

func (b *chartBucket) add(model string, failed bool, t usage.TokenStats, cost float64) {
	b.Requests++
	if failed {
		b.Failed++
	}
	b.Tokens.InputTokens += t.InputTokens
	b.Tokens.OutputTokens += t.OutputTokens
	b.Tokens.CachedTokens += t.CachedTokens
	b.Tokens.ReasoningTokens += t.ReasoningTokens
	b.Tokens.TotalTokens += t.TotalTokens
	b.Cost += cost
	if model != "" {
		if b.Models == nil {
			b.Models = make(map[string]chartModel)
		}
		m := b.Models[model]
		m.Requests++
		m.Tokens += t.TotalTokens
		b.Models[model] = m
	}
}

type healthBucket struct {
	Start   time.Time `json:"start"`
	Success int64     `json:"success"`
	Failure int64     `json:"failure"`
	Rate    float64   `json:"rate"`
}

type usageCharts struct {
	Timezone string         `json:"timezone"`
	Hourly   []chartBucket  `json:"hourly"`
	Daily    []chartBucket  `json:"daily"`
	Minutes  []chartBucket  `json:"minutes"`
	Health   []healthBucket `json:"health,omitempty"`

	loc       *time.Location
	prices    map[string]config.ModelPrice
	end       time.Time
	hourStart time.Time
	hours     map[int64]int
	firstDay  time.Time
	days      map[time.Time]*chartBucket
}

// Keep the offset of the actual instant when the same local hour occurs twice.
// A non-hour clock change can also split a bucket at the zone transition.
func localHour(t time.Time) time.Time {
	start := t.Add(-time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
	if transition, _ := t.ZoneBounds(); transition.After(start) {
		return transition
	}
	return start
}

// Use a civil date as a key, not a local midnight (which may not exist).
func chartDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func newUsageCharts(window string, start, end time.Time, loc *time.Location, prices map[string]config.ModelPrice) *usageCharts {
	c := &usageCharts{
		Timezone: loc.String(), loc: loc, prices: prices, end: end, hourStart: start,
		hours: make(map[int64]int), days: make(map[time.Time]*chartBucket),
		Minutes: make([]chartBucket, 60),
	}
	if window == "all" {
		c.hourStart = end.Add(-24 * time.Hour)
	} else {
		c.firstDay = chartDay(start.In(loc))
	}
	for t := end.In(loc); !t.Before(c.hourStart); {
		hour := localHour(t)
		c.Hourly = append(c.Hourly, chartBucket{Start: hour.UTC()})
		t = hour.Add(-time.Nanosecond)
	}
	slices.Reverse(c.Hourly)
	for i, b := range c.Hourly {
		c.hours[b.Start.Unix()] = i
	}
	for i := range c.Minutes {
		c.Minutes[i].Start = end.Add(time.Duration(i-60) * time.Minute)
	}
	if window == "7d" || window == "all" {
		c.Health = make([]healthBucket, 7*24*4)
		for i := range c.Health {
			c.Health[i].Start = end.Add(time.Duration(i-len(c.Health)) * 15 * time.Minute)
		}
	}
	return c
}

func (c *usageCharts) add(model string, ts time.Time, failed bool, t usage.TokenStats) {
	cost := tokenCost(model, t, c.prices[model])
	local := ts.In(c.loc)
	day := chartDay(local)
	d := c.days[day]
	if d == nil {
		d = &chartBucket{}
		c.days[day] = d
		if c.firstDay.IsZero() || day.Before(c.firstDay) {
			c.firstDay = day
		}
	}
	d.add(model, failed, t, cost)
	if !ts.Before(c.hourStart) {
		i := c.hours[localHour(local).Unix()]
		c.Hourly[i].add(model, failed, t, cost)
	}
	if delta := ts.Sub(c.Minutes[0].Start); delta >= 0 {
		i := min(int(delta/time.Minute), len(c.Minutes)-1)
		c.Minutes[i].add("", failed, t, cost)
	}
	if len(c.Health) != 0 && !ts.Before(c.Health[0].Start) {
		i := min(int(ts.Sub(c.Health[0].Start)/(15*time.Minute)), len(c.Health)-1)
		if failed {
			c.Health[i].Failure++
		} else {
			c.Health[i].Success++
		}
	}
}

func (c *usageCharts) finish() {
	last := chartDay(c.end.In(c.loc))
	c.Daily = []chartBucket{}
	for day := c.firstDay; !day.IsZero() && !day.After(last); day = day.AddDate(0, 0, 1) {
		var bucket chartBucket
		if data := c.days[day]; data != nil {
			bucket = *data
		}
		bucket.Date = day.Format(time.DateOnly)
		c.Daily = append(c.Daily, bucket)
	}
	for i := range c.Health {
		b := &c.Health[i]
		b.Rate = -1
		if total := b.Success + b.Failure; total > 0 {
			b.Rate = float64(b.Success) / float64(total)
		}
	}
}
