package cli

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	glamouransi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/x/ansi"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/muesli/termenv"
)

type transcriptChunk struct {
	screenOutput
	rendered   string
	imageWidth int
}

const maxTranscriptPrefixBytes = 1 << 20

type transcriptRenderOptions struct {
	width        int
	color        bool
	source       bool
	hideThinking bool
	imageMode    imagePreviewMode
	previewWidth int
	previewOff   bool
}

type transcriptPrefix struct {
	options transcriptRenderOptions
	chunks  int
	rows    []string
	bytes   int
}

type transcriptLog struct {
	chunks       []transcriptChunk
	latestReply  string
	size         int
	width        int
	color        bool
	renderer     *glamour.TermRenderer
	prefix       transcriptPrefix
	imageMode    imagePreviewMode
	previewWidth int
	previewOff   bool
	matchLine    int
}

func (l *transcriptLog) append(chunk screenOutput) {
	if chunk.text == "" {
		return
	}
	if chunk.markdown {
		if n := len(l.chunks); n > 0 && l.chunks[n-1].markdown {
			l.latestReply += chunk.text
		} else {
			l.latestReply = chunk.text
		}
	}
	if n := len(l.chunks); n > 0 && l.chunks[n-1].markdown == chunk.markdown && l.chunks[n-1].thinking == chunk.thinking &&
		l.chunks[n-1].panel == chunk.panel && l.chunks[n-1].private == chunk.private &&
		!chunk.help && !l.chunks[n-1].help && !chunk.historyMatch && !l.chunks[n-1].historyMatch && chunk.image == nil && l.chunks[n-1].image == nil {
		last := &l.chunks[n-1]
		last.text += chunk.text
		last.rendered = ""
	} else {
		l.chunks = append(l.chunks, transcriptChunk{screenOutput: chunk})
	}
	l.size += len(chunk.text)
	if l.size > screenScrollback {
		l.prefix = transcriptPrefix{}
	}
	for l.size > screenScrollback {
		excess := l.size - screenScrollback
		first := &l.chunks[0]
		if len(first.text) <= excess || first.help || first.image != nil {
			l.size -= len(first.text)
			*first = transcriptChunk{}
			l.chunks = l.chunks[1:]
			continue
		}
		if n := strings.IndexByte(first.text[excess:min(len(first.text), excess+1024)], '\n'); n >= 0 {
			excess += n + 1
		}
		for excess < len(first.text) && !utf8.RuneStart(first.text[excess]) {
			excess++
		}
		first.text = first.text[excess:]
		first.rendered = ""
		l.size -= excess
	}
	if chunk.image != nil {
		live := 0
		for i := len(l.chunks) - 1; i >= 0; i-- {
			part := &l.chunks[i]
			if part.image != nil {
				live++
				if live > 8 {
					part.image, part.rendered = nil, ""
					l.prefix = transcriptPrefix{}
					break
				}
			}
		}
	}

}

func imageOutput(block model.Block) screenOutput {
	label := strings.Join(strings.Fields(terminalText(block.Attachment)), " ")
	return screenOutput{text: "[Image: " + label + "] · /image opens latest\n", image: block.Image}
}

func (l *transcriptLog) render(width int, color, source, hideThinking, includePrivate bool) string {
	return l.renderLayout(width, color, source, hideThinking, includePrivate, nil)
}

func (l *transcriptLog) renderLayout(width int, color, source, hideThinking, includePrivate bool, layout *transcriptLayout) string {
	prefix, tail := l.renderParts(width, color, source, hideThinking, includePrivate, layout)
	if len(prefix) == 0 {
		return tail
	}
	return strings.Join(prefix, "\n") + "\n" + tail
}

func (l *transcriptLog) renderFrame(width int, color, source, hideThinking bool, layout *transcriptLayout) transcriptFrame {
	prefix, tail := l.renderParts(width, color, source, hideThinking, true, layout)
	return transcriptFrame{prefix: prefix, tail: strings.Split(tail, "\n")}
}

func (l *transcriptLog) renderParts(width int, color, source, hideThinking, includePrivate bool, layout *transcriptLayout) ([]string, string) {
	if !source && (l.renderer == nil || l.width != width || l.color != color) {
		l.width, l.color = width, color
		l.renderer = newMarkdownRenderer(width, color)
		for i := range l.chunks {
			if l.chunks[i].markdown {
				l.chunks[i].rendered = ""
			}
		}
	}
	start, cacheThrough := 0, -1
	var prefix transcriptPrefix
	options := transcriptRenderOptions{
		width: width, color: color, source: source, hideThinking: hideThinking,
		imageMode: l.imageMode, previewWidth: l.previewWidth, previewOff: l.previewOff,
	}
	if includePrivate && layout == nil {
		if l.prefix.options == options {
			prefix = l.prefix
			start = prefix.chunks
		}
		// A panel, help block or image flushes the preceding wrapped text.
		// Keep the final chunk outside the cache because streaming can extend it.
		for i := len(l.chunks) - 2; i >= start; i-- {
			part := &l.chunks[i]
			if part.panel != noPanel || part.help || part.image != nil {
				cacheThrough = i
				break
			}
		}
	}
	var output, text strings.Builder
	textChunk := 0
	flushText := func() {
		if text.Len() == 0 {
			return
		}
		if layout != nil {
			layout.start(textChunk, noPanel, output.String())
		}
		output.WriteString(ansi.Wrap(strings.ReplaceAll(text.String(), "\t", "    "), width, ""))
		text.Reset()
	}
	for i := start; i < len(l.chunks); i++ {
		if i == cacheThrough+1 && cacheThrough >= 0 && prefix.bytes+output.Len() <= maxTranscriptPrefixBytes {
			// A cache boundary must end at a complete terminal row.
			if rows, complete := strings.CutSuffix(output.String(), "\n"); complete {
				prefix = transcriptPrefix{options: options, chunks: i, rows: append(prefix.rows, strings.Split(rows, "\n")...), bytes: prefix.bytes + output.Len()}
				l.prefix = prefix
				output.Reset()
			}
		}
		part := &l.chunks[i]
		if part.private && !includePrivate {
			continue
		}
		if part.historyMatch {
			flushText()
			l.matchLine = len(prefix.rows) + strings.Count(output.String(), "\n")
		}
		if layout != nil && (part.image != nil || part.help || part.panel != noPanel) {
			flushText()
			panel := part.panel
			if width <= 2 {
				panel = noPanel
			}
			layout.start(i, panel, output.String())
		}
		if part.image != nil {
			flushText()
			output.WriteString(ansi.Wrap(part.text, width, ""))
			if l.previewOff {
				continue
			}
			if l.imageMode == itermViewportPreview {
				_, rows := viewportImageSize(part.image, width, l.previewWidth)
				for row := range rows {
					fmt.Fprintf(&output, "\x1b]777;pigo-image=%d,%d\a\n", i, row)
				}
				continue
			}
			if color || l.imageMode != colorImagePreview {
				if part.rendered == "" || part.imageWidth != width {
					part.rendered = terminalImagePreview(part.image, previewAvailable(width, l.previewWidth), l.imageMode)
					part.imageWidth = width
				}
				output.WriteString(part.rendered)
			}
			continue
		}
		if part.help {
			flushText()
			output.WriteString(renderHelp(part.text, width, color))
			continue
		}
		if part.panel != noPanel {
			flushText()
			renderPanel(&output, part.text, width, color, part.panel)
			continue
		}
		if text.Len() == 0 {
			textChunk = i
		}
		if part.thinking {
			value := strings.TrimRight(part.text, "\n")
			if hideThinking {
				value = "Thinking..."
			}
			for _, line := range strings.Split(ansi.Wrap(strings.ReplaceAll(value, "\t", "    "), max(1, width-2), ""), "\n") {
				if width > 2 {
					line = "  " + line
				}
				if color {
					line = "\x1b[3;38;5;245m" + line + "\x1b[0m"
				}
				text.WriteString(line)
				text.WriteByte('\n')
			}
			continue
		}
		if source || !part.markdown || l.renderer == nil {
			text.WriteString(part.text)
			continue
		}
		if part.rendered == "" {
			rendered, err := l.renderer.Render(part.text)
			if err != nil || strings.TrimSpace(ansi.Strip(rendered)) == "" {
				part.rendered = part.text
			} else {
				part.rendered = strings.Trim(rendered, "\n")
				if strings.HasSuffix(part.text, "\n") {
					part.rendered += "\n"
				}
				if color {
					part.rendered = safeMarkdownOutput(part.rendered)
				} else {
					part.rendered = terminalText(ansi.Strip(part.rendered))
				}
			}
		}
		text.WriteString(part.rendered)
	}
	flushText()
	if layout != nil {
		layout.start(-1, noPanel, output.String())
	}
	return prefix.rows, output.String()
}

func renderPanel(output *strings.Builder, value string, width int, color bool, panel transcriptPanel) {
	prefix, background := "│ ", "5;237"
	switch panel {
	case userPanel:
		prefix, background = "› ", "5;24"
	case commandOKPanel:
		background = "2;27;48;38"
	case commandErrorPanel:
		background = "5;52"
	}
	if width <= 2 {
		prefix = ""
	}
	value = strings.TrimSuffix(strings.ReplaceAll(value, "\t", "    "), "\n")
	contentWidth := max(1, width-ansi.StringWidth(prefix))
	for _, line := range strings.Split(ansi.Wrap(value, contentWidth, ""), "\n") {
		if color {
			output.WriteString("\x1b[38;5;255;48;" + background + "m")
		}
		output.WriteString(prefix + line)
		if color {
			output.WriteString(strings.Repeat(" ", max(0, contentWidth-ansi.StringWidth(line))))
			output.WriteString("\x1b[0m")
		}
		output.WriteByte('\n')
	}
}

func newMarkdownRenderer(width int, color bool) *glamour.TermRenderer {
	enabled := true
	teal, orange, muted := "44", "215", "245"
	quote := "│ "
	margin := uint(1)
	styles := glamouransi.StyleConfig{
		Heading:               glamouransi.StyleBlock{StylePrimitive: glamouransi.StylePrimitive{Color: &teal, Bold: &enabled}},
		Strong:                glamouransi.StylePrimitive{Bold: &enabled},
		Emph:                  glamouransi.StylePrimitive{Italic: &enabled},
		Strikethrough:         glamouransi.StylePrimitive{CrossedOut: &enabled},
		Item:                  glamouransi.StylePrimitive{BlockPrefix: "• "},
		Enumeration:           glamouransi.StylePrimitive{BlockPrefix: ". "},
		List:                  glamouransi.StyleList{LevelIndent: 2},
		Task:                  glamouransi.StyleTask{Ticked: "[✓] ", Unticked: "[ ] "},
		BlockQuote:            glamouransi.StyleBlock{Indent: &margin, IndentToken: &quote},
		Code:                  glamouransi.StyleBlock{StylePrimitive: glamouransi.StylePrimitive{Color: &orange}},
		CodeBlock:             glamouransi.StyleCodeBlock{StyleBlock: glamouransi.StyleBlock{Margin: &margin}, Theme: "dracula"},
		Link:                  glamouransi.StylePrimitive{Color: &muted},
		LinkText:              glamouransi.StylePrimitive{Color: &teal, Underline: &enabled},
		ImageText:             glamouransi.StylePrimitive{Format: "{{.text}}"},
		HorizontalRule:        glamouransi.StylePrimitive{Format: "\n────────\n", Color: &muted},
		DefinitionDescription: glamouransi.StylePrimitive{BlockPrefix: "  "},
	}
	profile := termenv.Ascii
	if color {
		profile = termenv.ANSI256
	} else {
		styles.CodeBlock.Theme = ""
	}
	renderer, _ := glamour.NewTermRenderer(glamour.WithStyles(styles), glamour.WithColorProfile(profile),
		glamour.WithWordWrap(max(8, width)), glamour.WithPreservedNewLines())
	return renderer
}

var markdownSGR = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// Keep the renderer's text styling and neutralize other terminal controls.
func safeMarkdownOutput(value string) string {
	var result strings.Builder
	start := 0
	for _, span := range markdownSGR.FindAllStringIndex(value, -1) {
		result.WriteString(terminalText(value[start:span[0]]))
		result.WriteString(value[span[0]:span[1]])
		start = span[1]
	}
	result.WriteString(terminalText(value[start:]))
	if start > 0 {
		result.WriteString("\x1b[0m")
	}
	return result.String()
}

type copyReplyResult string

func (m *screen) toggleSource() {
	m.sourceMode = !m.sourceMode
	m.copyStatus = ""
	m.refresh(m.followingLatest())
}

func (m *screen) sourceButton(width int) string {
	label := "[ Source · F2 ]"
	if m.sourceMode {
		label = "[ Preview · F2 ]"
	}
	if width < ansi.StringWidth(label)+9 {
		return ""
	}
	return m.style(label, m.theme.Prompt)
}

func (m *screen) copyReply() tea.Cmd {
	reply := m.log.latestReply
	if reply == "" {
		m.copyStatus = "No reply to copy"
		return nil
	}
	return func() tea.Msg {
		if err := clipboard.WriteAll(reply); err != nil {
			return copyReplyResult("Clipboard unavailable · F2 to select Markdown source")
		}
		return copyReplyResult("Copied latest reply as Markdown")
	}
}
