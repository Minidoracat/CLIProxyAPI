package usage

import "strings"

// The smallest inclusive prompt length used by the rules below, also used to prefilter PG rows.
const minLongPrompt = 100_001

// LongContextRule applies to the entire request. Cached and uncached input share a multiplier.
type LongContextRule struct {
	minPrompt        int64
	input, output    float64
	independentCache bool
}

// LongContextRuleFor selects API rates by exact model ID, not by context window size.
func LongContextRuleFor(model string) LongContextRule {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "gpt-5.4", "gpt-5.4-pro", "gpt-5.5", "gpt-5.5-pro",
		"gpt-5.6", "gpt-5.6-sol", "gpt-5.6-sol-fast", "gpt-5.6-terra", "gpt-5.6-luna",
		"gpt-6-astra", "gpt-6-sol", "gpt-6-luna", "gpt-6.1-sol", "gpt-6.1-terra",
		"gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.3-astra",
		"gpt-6-astra-fast", "gpt-6-sol-fast", "gpt-6-luna-fast", "gpt-6.1-sol-fast":
		return LongContextRule{minPrompt: 272_001, input: 2, output: 1.5}
	case "gemini-2.5-pro", "gemini-3-pro", "gemini-3-pro-preview", "gemini-3-pro-high", "gemini-3-pro-low",
		"gemini-3.1-pro", "gemini-3.1-pro-preview", "gemini-3.1-pro-high", "gemini-3.1-pro-low":
		return LongContextRule{minPrompt: 200_001, input: 2, output: 1.5}
	case "grok-4.7", "grok-4.7-build-fast", "grok-4.6", "grok-4.5", "grok-4.3", "grok-4.20-0309-reasoning",
		"grok-4.20-0309-non-reasoning", "grok-4.20-multi-agent-0309":
		return LongContextRule{minPrompt: 200_000, input: 2, output: 2}
	case "muse-ember-1.0":
		return LongContextRule{minPrompt: 200_001, input: 3, output: 3}
	case "claude-haiku-5-5", "claude-haiku-5.5":
		return LongContextRule{minPrompt: minLongPrompt, input: 5, output: 5, independentCache: true}
	}
	return LongContextRule{}
}

func (r LongContextRule) Applies(t TokenStats) bool {
	if r.minPrompt == 0 {
		return false
	}
	prompt := t.InputTokens
	if r.independentCache {
		// Claude reports uncached input separately. Its total also includes cache writes.
		prompt = max(prompt+t.CachedTokens, t.TotalTokens-t.OutputTokens)
	}
	return prompt >= r.minPrompt
}

// Surcharge returns only the premium, so historical base rates remain editable.
func (r LongContextRule) Surcharge(inputCost, outputCost float64) float64 {
	if r.minPrompt == 0 {
		return 0
	}
	return inputCost*(r.input-1) + outputCost*(r.output-1)
}

func longContextTokens(model string, details []RequestDetail) TokenStats {
	rule := LongContextRuleFor(model)
	var total TokenStats
	for i := range details {
		if rule.Applies(details[i].Tokens) {
			total = addTokenStats(total, details[i].Tokens)
		}
	}
	return total
}
