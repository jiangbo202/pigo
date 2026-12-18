package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/resources"
)

func TestEditorKeepsWideSpaceAndCaretAcrossWrappedRows(t *testing.T) {
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "1" }}}, nil, resources.Theme{})
	m.editor.Focus()
	m.editor.SetWidth(12) // Ten input cells after the prompt.
	const draft = "@甲乙\u3000丙丁戊/文件\n下一行"
	m.editor.SetValue(draft)
	m.editor.SetPosition(0, 5)
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
	check := func(line, row, column, cell int) {
		t.Helper()
		info := m.editor.LineInfo()
		if m.editor.Line() != line || info.RowOffset != row || info.StartColumn+info.ColumnOffset != column || info.CharOffset != cell {
			t.Fatalf("caret on line %d with layout %+v, want line %d row %d column %d cell %d",
				m.editor.Line(), info, line, row, column, cell)
		}
	}

	want := "@甲乙\u3000"
	rows := strings.Split(ansi.Strip(m.editor.View()), "\n")
	if !strings.Contains(rows[0], want) || ansi.StringWidth(want) != 7 {
		t.Fatalf("editor did not draw the full-width space on its wrapped row: %q", rows)
	}
	check(0, 1, 5, 2)
	press(tea.KeyUp)
	check(0, 0, 1, 1)
	press(tea.KeyDown)
	check(0, 1, 5, 2)

	m.editor.SetPosition(1, 1)
	press(tea.KeyUp)
	check(0, 2, 10, 2)
	press(tea.KeyDown)
	check(1, 0, 1, 2)
	if got := m.editor.Value(); got != draft {
		t.Fatalf("cursor motion changed the draft: %q", got)
	}
}

func TestFileCompletionAndSnapshotAtWrappedEditorCursor(t *testing.T) {
	cwd := t.TempDir()
	const dir = "项目\u3000资料"
	const name = "说明\u3000文件.md"
	if err := os.Mkdir(filepath.Join(cwd, dir), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cwd, dir, name)
	if err := os.WriteFile(path, []byte("补全时"), 0600); err != nil {
		t.Fatal(err)
	}
	m := newScreen(t.Context(), invocation{
		App:       App{Env: func(string) string { return "1" }},
		workspace: config.Workspace{CWD: cwd},
	}, nil, resources.Theme{})
	m.editor.Focus()
	m.resize(18, 24)

	const prefix = "查看：@\"项目\u3000资料/说明\u3000文"
	m.editor.SetValue(prefix + "\"后文\n下一行")
	m.editor.SetPosition(0, len([]rune(prefix)))
	if info := m.editor.LineInfo(); info.RowOffset == 0 || info.StartColumn+info.ColumnOffset != len([]rune(prefix)) {
		t.Fatalf("expected the caret inside a path on a wrapped row: %+v", info)
	}
	m.updateCompletion()
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("补充")})
	want := "查看：@\"项目\u3000资料/说明\u3000文件.md\" 补充后文\n下一行"
	if got := m.editor.Value(); got != want {
		t.Fatalf("completion or typing replaced text at the wrong position: %q", got)
	}
	if err := os.WriteFile(path, []byte("发送时的快照"), 0600); err != nil {
		t.Fatal(err)
	}
	blocks, err := promptAttachments(cwd, m.editor.Value(), false, nil)
	if err != nil || len(blocks) != 2 || blocks[1].Attachment != dir+"/"+name ||
		!strings.HasSuffix(blocks[1].Value, "发送时的快照") {
		t.Fatalf("wrong send-time attachment: %+v, %v", blocks, err)
	}
}
