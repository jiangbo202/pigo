package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/session"
)

const resumeSearchLimit = 100

type resumeSearch struct {
	sessions []session.Item
	request  context.Context
	cancel   context.CancelFunc
	labels   []string
	hits     map[string]session.SearchHit
	status   string
}

type resumeSearchResult struct {
	request context.Context
	hits    []session.SearchHit
	skipped int
}

func (m *screen) searchResume(p *preferencePicker) tea.Cmd {
	state := p.resume
	if state.cancel != nil {
		state.cancel()
	}
	state.request, state.cancel = nil, nil
	state.labels, state.hits, state.status = nil, nil, ""
	query := strings.TrimSpace(p.input.Value())
	if query == "" {
		return nil
	}
	state.status = "Searching history…"
	request, cancel := context.WithCancel(m.ctx)
	state.request, state.cancel = request, cancel
	items := state.sessions
	return func() tea.Msg {
		// Wait for a pause in typing before reading session files.
		timer := time.NewTimer(150 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-request.Done():
			return nil
		case <-timer.C:
		}
		hits, skipped := session.Search(request, items, query, resumeSearchLimit)
		return resumeSearchResult{request, hits, skipped}
	}
}

func (m *screen) showResumeResults(result resumeSearchResult) {
	p := m.preferences
	if p == nil || p.resume == nil || p.resume.request != result.request {
		return
	}
	state := p.resume
	state.cancel()
	state.request, state.cancel = nil, nil
	state.status = ""
	if len(result.hits) == resumeSearchLimit {
		state.status = fmt.Sprintf("Showing first %d message matches", resumeSearchLimit)
	}
	if result.skipped > 0 {
		if state.status != "" {
			state.status += " · "
		}
		state.status += fmt.Sprintf("%d session(s) could not be searched", result.skipped)
	}
	state.hits = make(map[string]session.SearchHit, len(result.hits))
	for _, hit := range result.hits {
		label := fmt.Sprintf("%s · %s · %s/%s", hit.Kind, terminalText(hit.Excerpt), hit.SessionID, hit.MessageID)
		state.labels = append(state.labels, label)
		state.hits[label] = hit
	}
	p.selected = 0
}

func (m *screen) resumeSelection(p *preferencePicker, selected string) tea.Cmd {
	if p.resume.cancel != nil {
		p.resume.cancel()
	}
	m.preferences = nil
	id := p.values[selected]
	var focus *session.SearchHit
	if hit, ok := p.resume.hits[selected]; ok {
		id, focus = hit.SessionID, &hit
	}
	return m.startWithHistoryFocus(func(r *invocation, active **session.Journal) (task, bool) {
		return func(ctx context.Context, _ approval) {
			if focus != nil && *active != nil && (*active).Header.ID == id {
				r.restoreHistory(*active)
				return
			}
			r.sessionCommand(ctx, active, "/resume", id)
		}, false
	}, false, focus)
}
