package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/extensions"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/session"
)

func TestExtensionStatusIsScopedAndValidated(t *testing.T) {
	dir := t.TempDir()
	path := extensions.StatusPath(dir, "sample", "session-1")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"queued":1,"running":2,"finished":3}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := readExtensionStatus(dir, "session-1", []string{"sample"}); got != "sample: 1 queued, 2 running, 3 finished" {
		t.Fatalf("status=%q", got)
	}
	for _, session := range []string{"other-session", "../session-1"} {
		if got := readExtensionStatus(dir, session, []string{"sample"}); got != "" {
			t.Fatalf("session %q read status %q", session, got)
		}
	}
	if got := readExtensionStatus(dir, "session-1", nil); got != "" {
		t.Fatalf("unregistered status=%q", got)
	}
}

func TestExtensionTaskPanelSessionAndRefresh(t *testing.T) {
	dir := t.TempDir()
	active := session.NewMemory(dir)
	path := extensions.TaskPath(dir, "sample", active.Header.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`[{"id":"TASK1","label":"中文 任务","state":"running"}]`)
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "" }}, agentDir: dir}, active, resources.Theme{})
	m.extensionStatusIDs = []string{"sample"}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m.editor.SetValue(extensionPanelCommand)
	m.submit()
	if view := m.View(); !strings.Contains(view, "Extension tasks") || !strings.Contains(view, "running · 中文 任务 · TASK1") {
		t.Fatalf("panel did not show task: %s", view)
	}
	write(fmt.Sprintf(`[{"id":"TASK1","label":"中文 任务","state":"succeeded","completed_at_ms":%d}]`, time.Now().UnixMilli()))
	m.Update(extensionStatusTick{})
	if view := m.View(); !strings.Contains(view, "succeeded · 中文 任务 · TASK1") {
		t.Fatalf("panel did not refresh: %s", view)
	}
	expires := m.extensionTaskNotice.expires
	if !strings.Contains(m.extensionTaskNotice.text, "completed: 1") || expires.IsZero() {
		t.Fatal("completion notice missing")
	}
	m.Update(extensionStatusTick{})
	if !m.extensionTaskNotice.expires.Equal(expires) {
		t.Fatal("completion notice replayed the same snapshot")
	}
	m.active = session.NewMemory(dir)
	m.Update(extensionStatusTick{})
	if view := m.View(); strings.Contains(view, "TASK1") {
		t.Fatalf("panel exposed another session: %s", view)
	}
	if m.extensionTaskNotice.text != "" {
		t.Fatal("completion notice survived session switch")
	}
}
