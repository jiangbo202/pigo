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
	m.log.prefix = transcriptPrefix{}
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
		if m.regularTail == nil {
			// Editor updates reuse the transcript rows until refresh invalidates them.
			text := m.log.render(width, m.color, m.sourceMode, m.hideThinking, true)
			tail := strings.Split(strings.Trim(ansi.Strip(text), "\n"), "\n")
			tail = tail[max(0, len(tail)-10):]
			m.regularTail = make([]string, len(tail))
			for i, line := range tail {
				m.regularTail[i] = strings.Clone(ansi.Truncate(line, width, "…"))
			}
		}
		lines = append(lines, m.regularTail[max(0, len(m.regularTail)-count):]...)
	}
	lines = append(lines, menu...)
	lines = append(lines, m.editor.View(), status)
	return strings.Join(lines, "\n")
}
