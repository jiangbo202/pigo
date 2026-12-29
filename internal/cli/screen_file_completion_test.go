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
	m.Update(workspaceFileResult{scan: current, paths: []string{"nested/new-current.txt"}, done: true})
	if len(m.completion.matches) != 1 || m.completion.matches[0].description != "nested/new-current.txt" {
		t.Fatal("current scan did not update the file candidates")
	}
}

func TestWorkspaceFileScanPublishesFuzzyMatchesBeforeCompletion(t *testing.T) {
	cwd := t.TempDir()
	for _, dir := range []string{"项目 资料", "node_modules"} {
		if err := os.Mkdir(filepath.Join(cwd, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for i := range workspaceFileBatch * 3 {
		name := fmt.Sprintf("项目 资料/说-%03d-明 文档.md", i)
		if err := os.WriteFile(filepath.Join(cwd, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cwd, "node_modules", "说明"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	m := newScreen(t.Context(), invocation{
		App:       App{Env: func(string) string { return "1" }},
		workspace: config.Workspace{CWD: cwd},
	}, nil, resources.Theme{})
	m.editor.SetValue("请看 @说明")
	m.updateCompletion()
	var early bool
	for cmd := m.scanWorkspaceFiles(); cmd != nil; {
		_, cmd = m.Update(cmd())
		if m.fileScan != nil && len(m.completion.matches) > 0 {
			early = true
		}
	}
	if !early || len(m.filePaths) != 1+workspaceFileBatch*3 || len(m.completion.matches) != fileMatchLimit {
		t.Fatalf("early results = %t, scanned %d paths, candidates = %+v", early, len(m.filePaths), m.completion.matches)
	}
	for _, match := range m.completion.matches {
		if !strings.HasPrefix(match.description, "项目 资料/说-") {
			t.Fatalf("unexpected fuzzy candidate: %+v", match)
		}
	}
}

func TestFileCompletionKeepsManualSelectionAcrossBatches(t *testing.T) {
	m := newScreen(t.Context(), invocation{
		App:       App{Env: func(string) string { return "1" }},
		workspace: config.Workspace{CWD: t.TempDir()},
	}, nil, resources.Theme{})
	m.editor.SetValue("使用 @cfg")
	m.updateCompletion()
	m.scanWorkspaceFiles()
	scan := m.fileScan
	m.Update(workspaceFileResult{scan: scan, paths: []string{"src/config.go", "src/cache_fetch_graph.go"}})
	if len(m.completion.matches) != 2 || m.completion.matches[0].description != "src/cache_fetch_graph.go" {
		t.Fatalf("expected word boundaries to rank first: %+v", m.completion.matches)
	}
	m.completeSlashKey(tea.KeyMsg{Type: tea.KeyDown})
	stronger := []string{"docs/cfg"}
	for i := range fileMatchLimit {
		stronger = append(stronger, fmt.Sprintf("docs/cfg-%d.md", i))
	}
	m.Update(workspaceFileResult{scan: scan, paths: stronger, done: true})
	if m.completion.matches[0].description != "docs/cfg" || m.completion.matches[m.completion.selected].description != "src/config.go" {
		t.Fatalf("updated candidates or pinned selection lost: %+v", m.completion)
	}
	m.completeSlashKey(tea.KeyMsg{Type: tea.KeyTab})
	if m.editor.Value() != "使用 @src/config.go " || m.fileScan != nil || m.filePaths != nil {
		t.Fatalf("incorrect completion or scan not cleared: %q", m.editor.Value())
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
	for cmd := m.scanWorkspaceFiles(); cmd != nil; {
		_, cmd = m.Update(cmd())
	}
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

func TestFileCompletionPreservesLiteralAtAndUnicodePaths(t *testing.T) {
	for _, tt := range []struct {
		name, prefix, dir, siblingDir, file, siblingFile, query string
	}{
		{
			name: "literal at", prefix: "查看，@@ty", dir: "@types", siblingDir: "types",
			file: "global.d.ts", siblingFile: "global.d.ts", query: "glob",
		},
		{
			name: "fullwidth spaces", prefix: "查看\u3000@项目\u3000", dir: "项目\u3000资料", siblingDir: "项目 资料",
			file: "说明\u3000文件.md", siblingFile: "说明 文件.md", query: "说明\u3000文",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cwd := t.TempDir()
			write := func(dir, name, contents string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(cwd, dir), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(cwd, dir, name), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(tt.dir, tt.file, "补全时的内容")
			write(tt.siblingDir, tt.siblingFile, "相似目录中的文件")
			if tt.file != tt.siblingFile {
				write(tt.dir, tt.siblingFile, "半角空格文件")
			}

			m := newScreen(t.Context(), invocation{
				App:       App{Env: func(string) string { return "" }},
				workspace: config.Workspace{CWD: cwd},
			}, nil, resources.Theme{})
			m.editor.Focus()
			typeText := func(text string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)}) }

			typeText(tt.prefix)
			if matches := m.completion.matches; len(matches) != 1 || matches[0].description != tt.dir+"/" {
				t.Fatalf("wrong directory candidates: %+v", matches)
			}
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if text := m.editor.Value(); !strings.HasSuffix(text, "@"+tt.dir+"/") {
				t.Fatalf("wrong completed directory: %q", text)
			}
			blocks, err := promptAttachments(cwd, m.editor.Value(), false, nil)
			if err != nil || len(blocks) != 1 {
				t.Fatalf("directory should send just the prompt: %+v, %v", blocks, err)
			}

			typeText(tt.query)
			path := tt.dir + "/" + tt.file
			if matches := m.completion.matches; len(matches) != 1 || matches[0].description != path {
				t.Fatalf("wrong file candidates: %+v", matches)
			}
			m.Update(tea.KeyMsg{Type: tea.KeyTab})
			if text := m.editor.Value(); !strings.HasSuffix(text, "@"+path+" ") {
				t.Fatalf("wrong completed file: %q", text)
			}

			write(tt.dir, tt.file, "发送时的新内容")
			blocks, err = promptAttachments(cwd, strings.TrimSpace(m.editor.Value()), false, nil)
			if err != nil || len(blocks) != 2 || blocks[1].Attachment != path ||
				!strings.HasSuffix(blocks[1].Value, "发送时的新内容") {
				t.Fatalf("wrong file snapshot: %+v, %v", blocks, err)
			}
		})
	}
}

func TestFileCompletionQuotesTrailingFullwidthSpace(t *testing.T) {
	cwd := t.TempDir()
	const file = "尾部\"空格\u3000"
	if err := os.WriteFile(filepath.Join(cwd, file), []byte("带全角空格的文件"), 0600); err != nil {
		t.Fatal(err)
	}
	m := newScreen(t.Context(), invocation{
		App:       App{Env: func(string) string { return "" }},
		workspace: config.Workspace{CWD: cwd},
	}, nil, resources.Theme{})
	m.editor.Focus()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("查看：@尾部")})
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	draft := strings.TrimSpace(m.editor.Value())
	if draft != "查看：@\"尾部\\\"空格\u3000\"" {
		t.Fatalf("trailing space was not quoted: %q", draft)
	}
	blocks, err := promptAttachments(cwd, draft, false, nil)
	if err != nil || len(blocks) != 2 || blocks[1].Attachment != file {
		t.Fatalf("wrong trailing-space snapshot: %+v, %v", blocks, err)
	}
}

func TestPromptFileReferencesAfterChinesePunctuation(t *testing.T) {
	for _, tt := range []struct{ prompt, name string }{
		{"查看，@文档，@备份/说明.md", "文档，@备份/说明.md"},
		{"查看：@文档/图片.png", "文档/图片.png"},
		{"打开 ./文档，@备份/图片.png", "./文档，@备份/图片.png"},
		{"查看：@\"项目\u3000资料/说明.md\" 后文", "项目\u3000资料/说明.md"},
		{"请联系 user@example.com", ""},
	} {
		got := promptFileReferences(tt.prompt)
		if tt.name == "" && len(got) == 0 {
			continue
		}
		if len(got) != 1 || got[0].name != tt.name {
			t.Errorf("%q references %+v, want %q", tt.prompt, got, tt.name)
		}
	}
}

func TestQuotedFileCompletionKeepsDirectoryCursorAndSuffix(t *testing.T) {
	cwd := t.TempDir()
	const dir = "项目\u3000资料"
	if err := os.Mkdir(filepath.Join(cwd, dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, dir, "说明.md"), []byte("quoted snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	m := newScreen(t.Context(), invocation{
		App:       App{Env: func(string) string { return "" }},
		workspace: config.Workspace{CWD: cwd},
	}, nil, resources.Theme{})
	m.editor.Focus()
	const prefix = "查看：@\"项目\u3000资"
	m.editor.SetValue(prefix + "\"后文\n下一行")
	m.editor.CursorUp()
	m.editor.SetCursor(len([]rune(prefix)))
	m.updateCompletion()
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if text := m.editor.Value(); text != "查看：@\"项目\u3000资料/\"后文\n下一行" {
		t.Fatalf("wrong quoted directory: %q", text)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("说")})
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if text := m.editor.Value(); text != "查看：@\"项目\u3000资料/说明.md\" 后文\n下一行" {
		t.Fatalf("quoted completion changed text outside the path: %q", text)
	}
}
