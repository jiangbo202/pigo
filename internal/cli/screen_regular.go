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
	var lines []string
	if len(m.log.chunks) > 0 {
		// Stream a small live tail above the prompt. On completion this becomes
		// append-only terminal scrollback, including one complete native image.
		text := m.log.render(max(1, m.width-1), m.color, m.sourceMode, m.hideThinking, true)
		text = ansi.Strip(text)
		tail := strings.Split(strings.Trim(text, "\n"), "\n")
		count := min(max(1, m.height-m.rows-3), 10)
		if len(tail) > count {
			tail = tail[len(tail)-count:]
		}
		for _, line := range tail {
			lines = append(lines, ansi.Truncate(line, max(1, m.width-1), "…"))
		}
	}
	lines = append(lines, m.editor.View())
	status := "Enter send · Ctrl+G editor · /settings"
	if m.cancel != nil {
		status = m.workingStatus(max(1, m.width-1))
	}
	if m.copyStatus != "" {
		status = m.copyStatus
	}
	lines = append(lines, ansi.Truncate(status, max(1, m.width-1), "…"))
	return strings.Join(lines, "\n")
}
