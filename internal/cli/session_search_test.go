package cli

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/session"
)

func TestResumeSearchJumpsToOldMessageWithoutChangingHead(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "中文 项目")
	store := session.Store{Dir: t.TempDir()}
	j, err := store.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	s := session.Service{Journal: j}
	for _, prompt := range []string{"first prompt", "旧报错 路径.go", strings.Repeat("filler ", screenScrollback/7+10), "latest prompt"} {
		if err := s.Begin(prompt, workspace); err != nil {
			t.Fatal(err)
		}
		if err := s.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Canceled}); err != nil {
			t.Fatal(err)
		}
	}
	id, head := j.Header.ID, j.Head()
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	run := invocation{App: App{Env: func(string) string { return "" }}, store: store, workspace: config.Workspace{CWD: workspace}}
	m := newScreen(t.Context(), run, nil, resources.Theme{})
	m.openSessionPicker("/resume")
	m.preferences.input.SetValue("旧报错 路径.go")
	m.Update(m.searchResume(m.preferences)())
	if view := m.View(); !strings.Contains(view, "旧报错 路径.go") || strings.Contains(view, "No matches") {
		t.Fatalf("search result missing from picker: %s", view)
	}
	_, next := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	for m.cancel != nil {
		_, next = m.Update(next())
	}
	if m.active == nil || m.active.Header.ID != id || m.active.Head() != head {
		t.Fatal("search did not restore the original session and head")
	}
	defer m.active.Close()
	if view := m.View(); !strings.Contains(view, "Search match · 旧报错 路径.go") {
		t.Fatalf("viewport did not land on the search match: %s", view)
	}
	m.pager.GotoBottom()
	if !strings.Contains(m.View(), "latest prompt") {
		t.Fatal("latest prompt is missing after returning to the end")
	}
}
