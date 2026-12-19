package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStreamingMarkdownReusesUnchangedParagraphs(t *testing.T) {
	log := transcriptLog{workspace: t.TempDir()}
	prefix := strings.Repeat("这是一段 **加粗**、*斜体* 和 `代码` 的中文回复。\n\n", 80)
	log.append(screenOutput{markdown: true, text: prefix + "旧尾部"})
	log.render(74, true, false, false, false)
	first := log.renderer.stream.paragraphs[0].FirstChild()
	log.append(screenOutput{markdown: true, text: "增加一些内容"})
	log.render(74, true, false, false, false)
	if log.renderer.stream.paragraphs[0].FirstChild() != first {
		t.Fatal("stream reparsed an unchanged paragraph")
	}
}

func TestStreamingMarkdownMatchesFullRender(t *testing.T) {
	stream := newMarkdownRenderer(46, true, t.TempDir())
	fresh := newMarkdownRenderer(46, true, stream.cwd)
	if err := os.WriteFile(filepath.Join(stream.cwd, "中文 路径.md"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	prefix := strings.Repeat("! **重点**、_强调_ 和 `中文`。\n继续阅读。\n\n", 90)
	for _, chunk := range []string{
		"See issue\n#", "12959 for details.\n\n",
		"[ref] and <a>text</a>.\n\n", "[文件](<中文 路径.md:12>)\n\n", "Title\n", "====\n\n",
		"| 甲 | 乙 |\n", "|---|---|\n| 一 | 二 |\n\n",
		"> 引用\n\n", "- [ ] 第一项\n", "- 第二项\n\n",
		"```go\npackage main\n", "```\n\n", "[ref]: https://example.com\n",
	} {
		prefix += chunk
		actual, err := stream.render(prefix, true)
		if err != nil {
			t.Fatal(err)
		}
		expected, err := fresh.Render(prefix)
		if err != nil {
			t.Fatal(err)
		}
		if actual != expected {
			t.Fatalf("stream output differs from full render after appending %q", chunk)
		}
	}
}
