package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/resources"
)

func TestScreenCompletesWorkspaceDirectoriesAndFiles(t *testing.T) {
	cwd := t.TempDir()
	dir := filepath.Join(cwd, "项目 文件")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "说明.txt"), []byte("example content"), 0600); err != nil {
		t.Fatal(err)
	}

	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "" }}, workspace: config.Workspace{CWD: cwd}, agentDir: t.TempDir()}, nil, resources.Theme{})
	m.editor.Focus()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("检查 @")})
	if !strings.Contains(m.View(), "项目 文件/") {
		t.Fatalf("typing @ did not show folders: %+v", m.completion.matches)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := m.editor.Value(); got != `检查 @项目\ 文件/` || !strings.Contains(m.View(), "说明.txt") {
		t.Fatalf("selecting a folder did not show its children: %q", got)
	}
	blocks, err := promptAttachments(cwd, m.editor.Value(), false, nil)
	if err != nil || len(blocks) != 1 {
		t.Fatalf("a directory reference should send only the prompt: %v, %v", blocks, err)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if got := m.editor.Value(); got != `检查 @项目\ 文件/说明.txt ` {
		t.Fatalf("file completion = %q", got)
	}
	blocks, err = promptAttachments(cwd, m.editor.Value(), false, nil)
	if err != nil || len(blocks) != 2 || !strings.Contains(blocks[1].Value, "example content") {
		t.Fatalf("completed file did not become an attachment: %v, %v", blocks, err)
	}

	m.editor.SetValue("看 @说明 保留这行\n下一行")
	m.editor.CursorUp()
	m.editor.SetCursor(len([]rune("看 @说明")))
	m.updateCompletion()
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if got := m.editor.Value(); got != "看 @项目\\ 文件/说明.txt 保留这行\n下一行" {
		t.Fatalf("completion changed text outside the reference: %q", got)
	}
	m.editor.SetValue("!echo @")
	m.updateCompletion()
	if len(m.completion.matches) != 0 {
		t.Fatal("the file menu intercepted a shell command")
	}
}
