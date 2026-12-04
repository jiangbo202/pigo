package cli

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func (m *screen) regularTranscript() string {
	original := m.log.imageMode
	m.log.imageMode = terminalHistoryPreviewMode(m.run.Env)
	if m.run.settings.ImagePreview == "color" {
		m.log.imageMode = colorImagePreview
	}
	for i := range m.log.chunks {
		if m.log.chunks[i].image != nil {
			m.log.chunks[i].rendered = ""
		}
	}
	text := m.log.render(max(1, m.width-1), m.color, m.sourceMode, m.hideThinking, false)
	m.log.imageMode = original
	m.log.chunks = nil
	m.log.size = 0
	m.refresh(true)
	return strings.Trim(text, "\n")
}

func (m *screen) regularView() string {
	width := max(1, m.width-1)
	status := ansi.Truncate(m.editorStatus(width), width, "…")
	if m.height <= 1 {
		return status
	}
	available := max(0, m.height-m.rows-1)
	menu := m.completionRows(width, available)
	var lines []string
	if count := min(available-len(menu), 10); count > 0 && len(m.log.chunks) > 0 {
		// Stream a small live tail above the prompt. On completion this becomes
		// append-only terminal scrollback, including one complete native image.
		text := m.log.render(width, m.color, m.sourceMode, m.hideThinking, true)
		text = ansi.Strip(text)
		tail := strings.Split(strings.Trim(text, "\n"), "\n")
		if len(tail) > count {
			tail = tail[len(tail)-count:]
		}
		for _, line := range tail {
			lines = append(lines, ansi.Truncate(line, width, "…"))
		}
	}
	lines = append(lines, menu...)
	lines = append(lines, m.editor.View(), status)
	return strings.Join(lines, "\n")
}
