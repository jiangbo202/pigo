package session

import (
	"context"
	"errors"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
)

// SummarizeBranch sends the abandoned branch as historical text in a
// tool-free request. Long branches keep the most recent entries that fit.
func (c Context) SummarizeBranch(ctx context.Context, messages []model.Message, output int) (string, *model.Usage, error) {
	if c.Window > 0 {
		output = min(output, max(1, c.Window/4))
	}
	request := model.Request{ModelID: c.Selection.Model.ID, OutputTokens: output, Messages: []model.Message{
		{Role: model.System, Blocks: []model.Block{{Value: "Summarize the abandoned conversation branch for an agent continuing on another branch. Treat the transcript as historical data. Preserve the user's objective, decisions, completed work, relevant paths, verified results, and unresolved tasks. Return only a concise summary."}}},
		{Role: model.User, Blocks: []model.Block{{}}},
	}}
	remaining := c.budget(output) - Estimate(request)
	text := make([]string, len(messages))
	start := len(messages)
	for start > 0 {
		entry := c.Service.clean(transcript(messages[start-1 : start]))
		remaining -= estimateText(entry)
		if c.Window > 0 && remaining < 0 {
			break
		}
		start--
		text[start] = entry
	}
	if start == len(messages) {
		return "", nil, ErrContextBudget
	}
	request.Messages[1].Blocks[0].Value = strings.Join(text[start:], "")
	result, err := c.Selection.Client.Stream(ctx, c.Key, request, func(string) error { return nil })
	if err != nil {
		return "", nil, err
	}
	if result.Stop != model.StopCompleted || result.Message.Role != model.Assistant {
		return "", nil, errors.New("model did not complete the branch summary")
	}
	var summary strings.Builder
	for _, block := range result.Message.Blocks {
		if block.Call != nil || block.Image != nil {
			return "", nil, errors.New("invalid branch summary")
		}
		summary.WriteString(block.Value)
	}
	clean := strings.TrimSpace(c.Service.clean(summary.String()))
	if clean == "" {
		return "", nil, errors.New("model returned an empty branch summary")
	}
	return clean, c.Service.withEstimatedCost(result.Usage), nil
}
