package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/resources"
)

func TestFileMatchesKeepsTopCandidatesInRankOrder(t *testing.T) {
	paths := []string{"nested/说明/", "z说明/", "说明.txt", "nested/说明.txt"}
	for i := 30; i >= 1; i-- {
		paths = append(paths, fmt.Sprintf("说明%02d.txt", i))
	}
	paths = append(paths, "说明/")
	matches := fileMatches(paths, "说明")
	if len(matches) != 20 || matches[0].description != "说明/" ||
		matches[1].description != "nested/说明/" || matches[2].description != "说明.txt" ||
		matches[19].description != "说明17.txt" {
		t.Fatalf("unexpected ranked paths: %+v", matches)
	}
}

func TestFileCompletionIgnoresCanceledScan(t *testing.T) {
	m := newScreen(t.Context(), invocation{
		App:       App{Env: func(string) string { return "1" }},
		workspace: config.Workspace{CWD: t.TempDir()},
	}, nil, resources.Theme{})
	m.editor.Focus()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("@old")})
	stale := m.fileScan
	if stale == nil {
		t.Fatal("expected background scan")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("@new")})
	current := m.fileScan
	m.Update(workspaceFileResult{scan: stale, paths: []string{"nested/new-stale.txt"}})
	if m.fileScan != current || len(m.completion.matches) != 0 {
		t.Fatal("stale scan replaced the current search")
	}
	m.Update(workspaceFileResult{scan: current, paths: []string{"nested/new-current.txt"}})
	if len(m.completion.matches) != 1 || m.completion.matches[0].description != "nested/new-current.txt" {
		t.Fatal("current scan did not update the file candidates")
	}
}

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
	if len(m.completion.matches) != 0 {
		t.Fatal("cross-directory lookup should wait for the background scan")
	}
	m.Update(workspaceFileResult{scan: m.fileScan, paths: workspacePaths(t.Context(), cwd)})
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
