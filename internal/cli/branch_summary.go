package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/jiangbo202/pigo/internal/session"
)

func (r *invocation) branchWithSummary(ctx context.Context, active **session.Journal, target string) (session.Draft, error) {
	source := *active
	if source == nil {
		return session.Draft{}, errors.New("no active conversation")
	}
	if err := ctx.Err(); err != nil {
		return session.Draft{}, err
	}
	messages, err := source.BranchSummaryMessages(target)
	if err != nil {
		return session.Draft{}, err
	}
	if len(messages) == 0 {
		return r.navigateTree(ctx, active, target, false)
	}
	modelName := r.effectiveModel(source)
	selection, err := r.Models.Lookup(modelName)
	if err != nil {
		return session.Draft{}, err
	}
	key, secrets, authErr := r.modelCredentials(ctx, modelName, selection)
	if authErr != nil {
		return session.Draft{}, errors.New(authErr.Message)
	}
	workspace, err := r.projectContextWorkspace()
	if err != nil {
		return session.Draft{}, err
	}
	references, err := r.addResources(ctx, nil, workspace, false)
	if err != nil {
		return session.Draft{}, err
	}
	output := min(4096, selection.Model.MaxOutputTokens)
	if r.settings.OutputTokens > 0 {
		output = min(output, r.settings.OutputTokens)
	}
	summarizer := session.Context{
		Selection: selection, Key: key, Window: selection.Model.ContextTokens,
		ProjectReference: redact(references.project, secrets),
		Service:          session.Service{Secrets: secrets, Pricing: selection.Model.Pricing},
	}
	summary, usage, err := summarizer.SummarizeBranch(ctx, messages, output)
	if err != nil {
		return session.Draft{}, fmt.Errorf("branch summary failed: %s", terminalText(redact(err.Error(), secrets)))
	}
	if err := ctx.Err(); err != nil {
		return session.Draft{}, err
	}
	draft, err := source.NavigateWithSummary(target, summary, usage)
	if err != nil {
		return session.Draft{}, err
	}
	r.switchSession(active, source)
	fmt.Fprintln(r.Diagnostics, "Branch selected with summary:", target)
	return draft, nil
}
