package cli

import (
	"bytes"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	glamouransi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var (
	fileLineSuffix = regexp.MustCompile(`(:[0-9]+(:[0-9]+)?|#[Ll][0-9]+(-[Ll]?[0-9]+)?)$`)
	fileLineAnchor = regexp.MustCompile(`^[Ll][0-9]+(-[Ll]?[0-9]+)?$`)
	fileLinkEscape = regexp.MustCompile("\\x1b\\]8;;(file://[^\\x00-\\x20\\x7f]*|)\\x07")
	markdownEscape = regexp.MustCompile("\\x1b\\[(?:990;([0-9]+)|[0-9;:]*)m")
)

func localMarkdownURL(cwd, destination string) string {
	if destination == "" || strings.HasPrefix(destination, "#") || strings.HasPrefix(destination, "//") ||
		strings.ContainsFunc(destination, unicode.IsControl) {
		return ""
	}
	path := destination
	isFileURL := strings.HasPrefix(strings.ToLower(path), "file:")
	if isFileURL {
		u, err := url.Parse(path)
		if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" ||
			(u.Host != "" && !strings.EqualFold(u.Host, "localhost")) || !filepath.IsAbs(u.Path) {
			return ""
		}
		if u.Fragment != "" && !fileLineAnchor.MatchString(u.Fragment) {
			return ""
		}
		path = u.Path
	} else if strings.Contains(path, "://") {
		return ""
	}
	lookup := func(name string) string {
		if name == "" || strings.ContainsFunc(name, unicode.IsControl) {
			return ""
		}
		if !filepath.IsAbs(name) {
			if !filepath.IsAbs(cwd) {
				return ""
			}
			name = filepath.Join(cwd, name)
		}
		name = filepath.Clean(name)
		info, err := os.Stat(name)
		if err != nil || !info.Mode().IsRegular() {
			return ""
		}
		return (&url.URL{Scheme: "file", Path: filepath.ToSlash(name)}).String()
	}
	// An exact filename wins even when it contains a literal :12 or #L12.
	if resolved := lookup(path); resolved != "" {
		return resolved
	}
	if !isFileURL && strings.Contains(path, "%") {
		if decoded, err := url.PathUnescape(path); err == nil && decoded != path {
			if resolved := lookup(decoded); resolved != "" {
				return resolved
			}
			path = decoded
		}
	}
	if withoutLine := fileLineSuffix.ReplaceAllString(path, ""); withoutLine != path {
		return lookup(withoutLine)
	}
	return ""
}

type terminalMarkdown struct {
	parser   parser.Parser
	renderer renderer.Renderer
	stream   streamingMarkdown
	cwd      string
	color    bool
}

func markdownWithFileLinks(options glamouransi.Options, cwd string, color bool) *terminalMarkdown {
	return &terminalMarkdown{
		parser:   newTerminalMarkdownParser(),
		renderer: renderer.NewRenderer(renderer.WithNodeRenderers(util.Prioritized(glamouransi.NewRenderer(options), 1000))),
		cwd:      cwd,
		color:    color,
	}
}

func (m *terminalMarkdown) Render(value string) (string, error) {
	return m.render(value, false)
}

func (m *terminalMarkdown) render(value string, streaming bool) (string, error) {
	value = terminalText(value)
	source := []byte(value)
	reader := text.NewReader(source)
	var doc ast.Node
	if streaming && len(source) >= minStreamingMarkdownBytes {
		doc = m.stream.parse(value, reader)
	} else {
		doc = m.parser.Parse(reader)
	}
	var nodes []*ast.Link
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if link, ok := node.(*ast.Link); ok && entering {
			nodes = append(nodes, link)
		}
		return ast.WalkContinue, nil
	})

	// Use private SGR markers because Glamour's layout keeps SGR zero-width.
	// Only indices into the validated targets below become terminal links.
	var targets []string
	insert := func(link *ast.Link, value string) {
		start := len(source)
		source = append(source, value...)
		parent := link.Parent()
		parent.InsertBefore(parent, link, ast.NewTextSegment(text.NewSegment(start, len(source))))
	}
	for _, link := range nodes {
		destination := html.UnescapeString(string(util.UnescapePunctuations(link.Destination)))
		target := localMarkdownURL(m.cwd, destination)
		if target == "" || link.FirstChild() == nil {
			continue
		}
		targets = append(targets, target)
		insert(link, fmt.Sprintf("\x1b[990;%dm", len(targets)))
		parent := link.Parent()
		for link.FirstChild() != nil {
			child := link.FirstChild()
			link.RemoveChild(link, child)
			parent.InsertBefore(parent, link, child)
		}
		insert(link, "\x1b[990;0m")
		parent.RemoveChild(parent, link)
	}
	var output bytes.Buffer
	if err := m.renderer.Render(&output, source, doc); err != nil {
		return "", err
	}
	return safeMarkdownOutput(strings.Trim(output.String(), "\n"), m.color, targets), nil
}

// Keep renderer styling and convert link markers to OSC 8. Other terminal
// controls, including OSC sequences supplied in the reply, remain neutralized.
func safeMarkdownOutput(value string, color bool, targets []string) string {
	var result strings.Builder
	start, styled := 0, false
	for _, span := range markdownEscape.FindAllStringSubmatchIndex(value, -1) {
		result.WriteString(terminalText(value[start:span[0]]))
		switch {
		case span[2] < 0:
			if color {
				result.WriteString(value[span[0]:span[1]])
				styled = true
			}
		default:
			id, err := strconv.Atoi(value[span[2]:span[3]])
			if err == nil && id >= 0 && id <= len(targets) {
				if id == 0 {
					result.WriteString(ansi.ResetHyperlink())
				} else {
					result.WriteString(ansi.SetHyperlink(targets[id-1]))
				}
			}
		}
		start = span[1]
	}
	result.WriteString(terminalText(value[start:]))
	if styled {
		result.WriteString("\x1b[0m")
	}
	return result.String()
}

// Each row is independently drawable. Close links before a newline and reopen
// them on the next row so viewport clipping cannot leave a link active.
func isolateFileLinkRows(value string) string {
	if !strings.Contains(value, "\x1b]8;;file://") {
		return value
	}
	var result strings.Builder
	var active string
	first := true
	for line := range strings.SplitSeq(value, "\n") {
		if !first {
			result.WriteByte('\n')
		}
		first = false
		result.WriteString(active)
		result.WriteString(line)
		for _, span := range fileLinkEscape.FindAllStringSubmatchIndex(line, -1) {
			active = ""
			if span[2] != span[3] {
				active = line[span[0]:span[1]]
			}
		}
		if active != "" {
			result.WriteString(ansi.ResetHyperlink())
		}
	}
	return result.String()
}
