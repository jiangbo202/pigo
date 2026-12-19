package session

import (
	"fmt"

	"github.com/jiangbo202/pigo/internal/model"
)

type UsageSummary struct {
	Total, Latest          model.Usage
	Recorded               bool
	CostUSD                float64
	CostPartial, CostKnown bool
}

// UsageSummary accumulates recorded usage across all branches.
// Latest is the active branch's last assistant turn.
func (j *Journal) UsageSummary() UsageSummary {
	var summary UsageSummary
	for _, rec := range j.entries {
		switch rec.Kind {
		case Assistant, Summary, BranchSummary, CacheWarm, UsageEntry:
		case ToolResult:
			// Most tools do not make model requests or have usage to report.
			if rec.Usage == nil {
				continue
			}
		default:
			continue
		}
		if rec.Usage == nil {
			summary.CostPartial = true
			continue
		}
		usage := rec.Usage
		summary.Recorded = true
		summary.Total.InputTokens += usage.InputTokens
		summary.Total.OutputTokens += usage.OutputTokens
		if usage.TotalTokens == 0 {
			summary.Total.TotalTokens += usage.InputTokens + usage.OutputTokens
		} else {
			summary.Total.TotalTokens += usage.TotalTokens
		}
		summary.Total.CacheReadTokens += usage.CacheReadTokens
		summary.Total.CacheWriteTokens += usage.CacheWriteTokens
		summary.Total.CacheReported = summary.Total.CacheReported || usage.CacheReported ||
			usage.CacheReadTokens > 0 || usage.CacheWriteTokens > 0
		if usage.EstimatedCostUSD == nil {
			summary.CostPartial = true
		} else {
			summary.CostUSD += *usage.EstimatedCostUSD
			summary.CostKnown = true
		}
	}
	for id := j.head; id != rootID; {
		rec := j.nodes[id]
		if rec.Kind == Assistant {
			if rec.Usage != nil {
				summary.Latest = *rec.Usage
			}
			break
		}
		id = rec.Parent
	}
	return summary
}

// Usage reports the session's cumulative token usage and latest active turn.
func (j *Journal) Usage() (total, latest model.Usage, recorded bool) {
	summary := j.UsageSummary()
	return summary.Total, summary.Latest, summary.Recorded
}

func (j *Journal) EstimatedCost() (total float64, partial, known bool) {
	summary := j.UsageSummary()
	return summary.CostUSD, summary.CostPartial, summary.CostKnown
}

func (s UsageSummary) CostLabel() string {
	if !s.CostKnown {
		return "unavailable"
	}
	return FormatEstimatedCost(s.CostUSD, s.CostPartial)
}

func FormatEstimatedCost(cost float64, partial bool) string {
	label := fmt.Sprintf("~$%.4f", cost)
	if cost > 0 && cost < .0001 {
		label = "<$0.0001"
	}
	if partial {
		label += " (partial)"
	}
	return label
}
