package cli

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (m *screen) openQueue() tea.Cmd {
	var items []string
	values := map[string]string{}
	if m.pending != nil {
		for _, item := range m.pending.snapshot() {
			label := "Steering · " + shortSessionPrompt(item.Text) + " · " + item.ID
			items = append(items, label)
			values[label] = item.ID
		}
	}
	for i, text := range m.followUps {
		label := fmt.Sprintf("Follow-up %d · %s", i+1, shortSessionPrompt(text))
		items = append(items, label)
		values[label] = "follow/" + strconv.Itoa(i)
	}
	if len(items) == 0 {
		m.copyStatus = "No pending messages"
		return nil
	}
	cmd := m.openPicker("/queue", items, "")
	m.preferences.values = values
	return cmd
}

func (m *screen) queueKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	if m.preferences.command != "/queue" {
		return nil, false
	}
	p := m.preferences
	if msg.String() != "enter" && msg.String() != "delete" && msg.String() != "backspace" {
		return nil, false
	}
	items := p.matches()
	if len(items) == 0 {
		return nil, true
	}
	id := p.values[items[p.selected]]
	var text string
	if suffix, ok := strings.CutPrefix(id, "follow/"); ok {
		index, _ := strconv.Atoi(suffix)
		if index >= len(m.followUps) {
			m.copyStatus = "Message already delivered"
			return nil, true
		}
		text = m.followUps[index]
		m.followUps = append(m.followUps[:index], m.followUps[index+1:]...)
	} else if m.pending != nil {
		item, err := m.pending.change(id, "", true)
		if err != nil {
			m.copyStatus = err.Error()
			return nil, true
		}
		text = item.Text
	}
	if msg.String() == "enter" {
		if draft := m.editor.Value(); strings.TrimSpace(draft) != "" {
			text += "\n\n" + draft
		}
		m.editor.SetValue(text)
		m.preferences = nil
		m.copyStatus = "Queued message moved to the draft"
		return nil, true
	}
	m.preferences = nil
	return m.openQueue(), true
}
