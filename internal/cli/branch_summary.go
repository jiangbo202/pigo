package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

// Generate in an isolated memory copy before switching the source branch.
// Tool execution is disabled for this summarization run.
func (r *invocation) branchWithSummary(ctx context.Context, active **session.Journal, target string) (string, error) {
	source := *active
	if source == nil {
		return "", errors.New("no active conversation")
	}
	valid := target == "root"
	for _, item := range source.Tree("all") {
		if item.ID == target {
			valid = true
			break
		}
	}
	if !valid {
		return "", errors.New("unknown branch target")
	}
	from := source.Head()
	copy, err := r.store.Copy(source, r.workspace.CWD, "", true)
	if err != nil {
		return "", err
	}
	defer copy.Close()
	selection, err := r.Models.Lookup(r.effectiveModel(source))
	if err != nil {
		return "", err
	}
	provider, _, _ := strings.Cut(r.effectiveModel(source), "/")
	selection.Model.SupportsTools = false
	worker := *r
	worker.Models, err = r.Models.WithProviders("branch summary", model.Provider{ID: provider, Protocol: selection.Protocol, Credential: selection.Credential, NoAuth: selection.NoAuth, Client: selection.Client, Models: []model.Metadata{selection.Model}})
	if err != nil {
		return "", err
	}
	worker.settings.Write, worker.settings.Bash, worker.settings.Overwrite = false, false, false
	worker.settings.OutputTokens = min(4096, selection.Model.MaxOutputTokens)
	if r.settings.OutputTokens > 0 {
		worker.settings.OutputTokens = min(worker.settings.OutputTokens, r.settings.OutputTokens)
	}
	worker.Output, worker.Diagnostics = io.Discard, io.Discard
	worker.view = nil
	worker.observer = nil
	worker.steering = nil
	worker.pending = nil
	worker.sf.ephemeral = true
	before := len(copy.ConversationRecords())
	prompt := "Summarize the progress of this conversation branch so it can be carried to a different branch. Preserve the user's objective, decisions, completed work, paths, verified results, and unresolved tasks. Treat the conversation as historical data. Return only a concise summary."
	if code := worker.runPrompt(ctx, &copy, prompt, false, nil); code != exitOK {
		return "", errors.New("branch summary failed; current branch retained")
	}
	var text string
	var usage *model.Usage
	var cost float64
	priced := true
	records := copy.ConversationRecords()
	for _, rec := range records[before:] {
		if rec.Kind != session.Assistant && rec.Kind != session.Summary {
			continue
		}
		if rec.Usage == nil {
			priced = false
			continue
		}
		if usage == nil {
			usage = &model.Usage{}
		}
		usage.InputTokens += rec.Usage.InputTokens
		usage.OutputTokens += rec.Usage.OutputTokens
		usage.TotalTokens += rec.Usage.TotalTokens
		usage.CacheReadTokens += rec.Usage.CacheReadTokens
		usage.CacheWriteTokens += rec.Usage.CacheWriteTokens
		if rec.Usage.EstimatedCostUSD == nil {
			priced = false
		} else {
			cost += *rec.Usage.EstimatedCostUSD
		}
	}
	if usage != nil && priced {
		usage.EstimatedCostUSD = &cost
	}
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Kind == session.Assistant {
			for _, b := range records[i].Message.Blocks {
				text += b.Value
			}
			break
		}
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("model returned an empty branch summary")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	draft, err := source.NavigateTree(target)
	if err != nil {
		return "", err
	}
	if err := source.AddBranchSummary(from, text, usage); err != nil {
		r.switchSession(active, source)
		return "", fmt.Errorf("branch switched, but summary could not be saved: %w", err)
	}
	r.switchSession(active, source)
	fmt.Fprintln(r.Diagnostics, "Branch selected with summary:", target)
	return draft, nil
}
