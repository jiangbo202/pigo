package model

import (
	"math"
	"time"
)

// TokenRates are USD per million tokens.
type TokenRates struct {
	Input      float64  `json:"input"`
	Output     float64  `json:"output"`
	CacheRead  *float64 `json:"cacheRead,omitempty"`
	CacheWrite *float64 `json:"cacheWrite,omitempty"`
}

type TokenPricing struct {
	Standard           TokenRates  `json:"standard"`
	LongInputThreshold int         `json:"longInputThreshold,omitempty"`
	Long               *TokenRates `json:"long,omitempty"`
	ValidUntil         time.Time   `json:"validUntil,omitzero"`
}

func (p *TokenPricing) Estimate(usage *Usage, now time.Time) *float64 {
	if p == nil || usage == nil || (usage.InputTokens == 0 && usage.OutputTokens == 0) ||
		(!p.ValidUntil.IsZero() && !now.Before(p.ValidUntil)) {
		return nil
	}
	rate := p.Standard
	if p.Long != nil && usage.InputTokens > p.LongInputThreshold {
		rate = *p.Long
	}
	read := min(max(0, usage.CacheReadTokens), usage.InputTokens)
	written := min(max(0, usage.CacheWriteTokens), usage.InputTokens-read)
	cachedRate, writeRate := rate.Input, rate.Input
	if rate.CacheRead != nil {
		cachedRate = *rate.CacheRead
	}
	if rate.CacheWrite != nil {
		writeRate = *rate.CacheWrite
	}
	dollars := (float64(usage.InputTokens-read-written)*rate.Input + float64(read)*cachedRate +
		float64(written)*writeRate + float64(usage.OutputTokens)*rate.Output) / 1_000_000
	if dollars < 0 || math.IsNaN(dollars) || math.IsInf(dollars, 0) {
		return nil
	}
	return &dollars
}

func Rates(input, output, read, write float64) TokenRates {
	return TokenRates{Input: input, Output: output, CacheRead: &read, CacheWrite: &write}
}

// DeepSeek's published peak rates give a conservative token-cost estimate.
func DeepSeekPricing(id string) *TokenPricing {
	switch id {
	case "deepseek-flash":
		return &TokenPricing{Standard: Rates(.30, 1.20, .006, .30)}
	case "deepseek-v4-pro":
		return &TokenPricing{Standard: Rates(1.32, 3.96, .044, 1.32)}
	default:
		return nil
	}
}
