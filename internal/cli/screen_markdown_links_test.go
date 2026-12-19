package cli

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestLocalMarkdownURL(t *testing.T) {
	cwd := t.TempDir()
	for _, name := range []string{"notes.md", "notes.md:999", "文档 说明.md"} {
		if err := os.WriteFile(filepath.Join(cwd, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	uri := func(name string) string {
		return (&url.URL{Scheme: "file", Path: filepath.Join(cwd, name)}).String()
	}
	for _, tc := range []struct{ target, want string }{
		{"notes.md", uri("notes.md")},
		{"./notes.md:12:3", uri("notes.md")},
		{"notes.md#L12-L15", uri("notes.md")},
		{"notes.md:999", uri("notes.md:999")},
		{"文档 说明.md:18", uri("文档 说明.md")},
		{"文档%20说明.md#L18", uri("文档 说明.md")},
		{filepath.Join(cwd, "文档 说明.md") + ":18", uri("文档 说明.md")},
		{uri("文档 说明.md") + "#L18", uri("文档 说明.md")},
		{"missing.md", ""},
		{"https://example.com/notes.md", ""},
		{"file://example.com/some/path", ""},
		{"vscode://file/some/path", ""},
		{"notes.md%00", ""},
		{"#L12", ""},
	} {
		if got := localMarkdownURL(cwd, tc.target); got != tc.want {
			t.Errorf("target %q produced %q, want %q", tc.target, got, tc.want)
		}
	}
}

func TestMarkdownFileLinkVisibleLabelAndWrap(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "中文 文档.md")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	target := (&url.URL{Scheme: "file", Path: path}).String()
	open, close := ansi.SetHyperlink(target), ansi.ResetHyperlink()
	fixture := "[中文 文档 与其他词一起换行](<中文 文档.md:12:3>)\n\n" +
		"[缺失](missing.md) 与 [网页](https://example.com)\n"
	for _, color := range []bool{true, false} {
		log := transcriptLog{workspace: cwd}
		log.append(screenOutput{text: fixture, markdown: true})
		rendered := log.render(14, color, false, false, true)
		if !strings.Contains(rendered, open) || !strings.Contains(ansi.Strip(rendered), "missing.md") ||
			strings.Contains(ansi.Strip(rendered), target) {
			t.Fatalf("wrong file link rendering (color=%t): %q", color, rendered)
		}
		linkedRows := 0
		for _, row := range strings.Split(rendered, "\n") {
			if strings.Contains(row, open) {
				linkedRows++
				if !strings.Contains(row, close) {
					t.Fatalf("file link escapes its wrapped row: %q", row)
				}
			}
		}
		if linkedRows < 2 {
			t.Fatalf("expected independent link segments on wrapped rows: %q", rendered)
		}
		// A viewport can start inside a multi-row link.
		pager := transcriptViewport{Width: 14, Height: 1}
		pager.setFrame(log.renderFrame(14, color, false, false, nil))
		pager.SetYOffset(1)
		if visible := pager.View(); !strings.Contains(visible, open) || !strings.Contains(visible, close) {
			t.Fatalf("wrapped link lost its target or closing sequence in the viewport: %q", visible)
		}
		if source := log.render(80, color, true, false, true); strings.Contains(source, open) || !strings.Contains(source, "(<中文 文档.md:12:3>)") {
			t.Fatalf("source mode should display the original Markdown: %q", source)
		}
	}
}

func TestMarkdownFileLinkRejectsReplyControlSequences(t *testing.T) {
	cwd := t.TempDir()
	renderer := newMarkdownRenderer(80, true, cwd)
	in := "text " + ansi.SetHyperlink("file:///tmp/untrusted") + "fake" + ansi.ResetHyperlink()
	out, err := renderer.Render(in)
	if err != nil || strings.Contains(out, "\x1b]8;") {
		t.Fatalf("reply introduced a hyperlink: %q, %v", out, err)
	}
}
