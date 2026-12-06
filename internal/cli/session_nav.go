package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

func (r invocation) editContext(journal *session.Journal, id string, text *string) error {
	if journal == nil {
		return errors.New("no active conversation")
	}
	var replacement *model.Message
	if text != nil {
		replacement = &model.Message{Blocks: []model.Block{{Value: redact(*text, r.secrets("", ""))}}}
	}
	return journal.EditContext(id, replacement)
}

func shortSessionPrompt(prompt string) string {
	prompt = strings.Join(strings.Fields(terminalText(prompt)), " ")
	runes := []rune(prompt)
	if len(runes) > 64 {
		return string(runes[:64]) + "…"
	}
	return prompt
}

func (m *screen) openSessionPicker(command string) tea.Cmd {
	var labels []string
	var sessions []session.Item
	values := map[string]string{}
	current := ""
	if command == "/resume" {
		if m.run.sf.ephemeral {
			m.preferenceNotice("--no-session cannot resume a session")
			return nil
		}
		items, _, err := m.run.store.List(m.run.workspace.CWD)
		if err != nil {
			m.preferenceNotice(err.Error())
			return nil
		}
		sessions = items
		for _, item := range items {
			preview := shortSessionPrompt(item.Preview)
			if item.Name != "" {
				preview = shortSessionPrompt(item.Name)
			} else if preview == "" {
				preview = "Empty conversation"
			}
			label := fmt.Sprintf("%s · %s · %s", item.Updated.Local().Format("01-02 15:04"), preview, item.Header.ID)
			labels = append(labels, label)
			values[label] = item.Header.ID
			if m.active != nil && m.active.Header.ID == item.Header.ID {
				current = label
			}
		}
	} else if m.active != nil {
		if m.treeFilter == "" {
			m.treeFilter = "no-tools"
		}
		filter := m.treeFilter
		if command == "/fork" {
			filter = "user"
		}
		if command == "/tree" {
			labels = append(labels, "root · Start of conversation")
			values[labels[0]] = "root"
			if m.active.Head() == "root" {
				current = labels[0]
			}
		}
		for _, item := range m.active.Tree(filter) {
			marker := "  "
			if item.Current {
				marker = "● "
			}
			label := strings.Repeat("  ", min(4, max(0, item.Depth-1))) + marker + string(item.Kind) + " · " + shortSessionPrompt(item.Text)
			if item.Label != "" {
				label += " [" + item.Label + "]"
			}
			label += " · " + item.ID
			labels = append(labels, label)
			values[label] = item.ID
			if item.Current {
				current = label
			}
		}
	}

	if len(labels) == 0 {
		m.preferenceNotice("No saved sessions or checkpoints available")
		return nil
	}
	cmd := m.openPicker(command, labels, current)
	m.preferences.values = values
	if command == "/resume" {
		m.preferences.resume = &resumeSearch{sessions: sessions}
		m.preferences.input.Prompt = "Search › "
		m.preferences.input.Placeholder = "Names and message text"
	}
	return cmd
}

func (r *invocation) sessionCommand(ctx context.Context, active **session.Journal, command, arg string) {
	if err := r.changeSessionContext(ctx, active, command, arg); err != nil {
		r.fail(exitRun, err)
	}
}

func (r *invocation) changeSessionContext(ctx context.Context, active **session.Journal, command, arg string) error {
	arg = strings.TrimSpace(arg)
	journal := *active
	if command == "/resume" {
		if r.sf.ephemeral {
			return errors.New("--no-session cannot resume a session")
		}
		if arg == "" {
			var err error
			arg, err = r.latestSessionID(r.store, r.workspace.CWD)
			if err != nil {
				return err
			}
		}
		if journal != nil && arg == journal.Header.ID {
			return nil
		}
		next, err := r.openSession(sessionFlags{resume: arg, otherWorkspace: r.sf.otherWorkspace}, r.workspace.CWD, r.store)
		if err != nil {
			return err
		}
		r.switchSession(active, next)
		fmt.Fprintln(r.Diagnostics, "pigo: resumed", next.Header.ID)
		return nil
	}
	if journal == nil {
		return errors.New("no active conversation")
	}
	cmd := strings.TrimPrefix(command, "/")
	if cmd == "tree" {
		if arg == "" {
			return journal.History(r.Output)
		}
		parts := strings.Fields(arg)
		if len(parts) > 2 || (len(parts) == 2 && parts[1] != "--summary") {
			return errors.New("usage: /tree MESSAGE_ID [--summary]")
		}
		draft, err := r.navigateTree(ctx, active, parts[0], len(parts) == 2)
		if err != nil {
			return err
		}
		if !draft.Empty() && r.restoreDraft != nil {
			r.restoreDraft(draft, true)
		}
		return nil
	}

	draft, err := r.copySession(active, cmd, arg)
	if err == nil && !draft.Empty() && r.restoreDraft != nil {
		r.restoreDraft(draft, false)
	}
	return err
}

func (r *invocation) copySession(active **session.Journal, cmd, arg string) (session.Draft, error) {
	var through string
	var draft session.Draft
	if cmd == "fork" {
		var err error
		through, draft, err = forkDraft(*active, arg)
		if err != nil {
			return session.Draft{}, err
		}
	} else if arg != "" {
		return session.Draft{}, errors.New("usage: /clone")
	}
	next, err := r.store.Copy(*active, r.workspace.CWD, through, r.sf.ephemeral)
	if err != nil {
		return session.Draft{}, err
	}
	r.switchSession(active, next)
	fmt.Fprintln(r.Diagnostics, "pigo:", cmd+" created session", next.Header.ID)
	return draft, nil
}

func forkDraft(j *session.Journal, id string) (string, session.Draft, error) {
	items, _ := j.Checkpoints()
	for _, item := range items {
		if item.ID == id && item.UserID != "" {
			return j.ForkPoint(item.UserID)
		}
	}
	return j.ForkPoint(id)
}

func (r *invocation) navigateTree(ctx context.Context, active **session.Journal, target string, summarize bool) (session.Draft, error) {
	target = strings.TrimSpace(target)
	journal := *active
	if journal.Head() == target {
		return session.Draft{}, nil
	}
	if summarize {
		return r.branchWithSummary(ctx, active, target)
	}
	draft, err := journal.NavigateTree(target)
	if err != nil {
		return session.Draft{}, err
	}
	r.switchSession(active, journal)
	fmt.Fprintln(r.Diagnostics, "pigo: selected checkpoint", target)
	return draft, nil
}

func (r *invocation) switchSession(active **session.Journal, next *session.Journal) {
	if *active != nil && *active != next {
		_ = (*active).Close()
	}
	*active = next
	r.modelOverride, r.thinkingOverride, r.fastOverride = "", "", nil
	if r.restoreHistory != nil {
		r.restoreHistory(next)
	}
}
