package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/session"
)

func (m *screen) steeringLen() int {
	if m.pending == nil {
		return 0
	}
	return m.pending.count("steering")
}

func (m *screen) queueInput(followUp bool) {
	value := m.editor.Value()
	draft := session.Draft{Text: strings.TrimSpace(value), Images: m.images}
	if draft.Empty() || m.canceling || m.readingClipboard {
		return
	}
	if len(value) > inputLimit || m.steeringLen()+len(m.followUps) >= 16 {
		m.copyStatus = "Queue full or input too large"
		return
	}
	if (strings.HasPrefix(draft.Text, "/") && !startsWithImagePath(draft.Text)) || strings.HasPrefix(draft.Text, "!") {
		m.copyStatus = "Queue a message, or run the command when idle"
		return
	}
	// Steering delivers text directly to the active run. Drafts with file
	// references or images need the normal prompt attachment pipeline.
	hasAttachments := m.draftHasAttachments(draft)
	if followUp || hasAttachments {
		m.followUps = append(m.followUps, draft)
	} else if _, err := m.pending.add("steering", draft.Text); err != nil {
		m.copyStatus = err.Error()
		return
	}
	m.resetEditor()
	if !followUp && hasAttachments {
		m.copyStatus = "Message with attachments queued as a follow-up"
	}
}

func (m *screen) draftHasAttachments(draft session.Draft) bool {
	if len(draft.Images) != 0 {
		return true
	}
	for _, ref := range promptFileReferences(draft.Text) {
		if !ref.optional() {
			return true
		}
		// Bare mentions only become attachments when the workspace has a matching entry.
		if _, err := os.Lstat(filepath.Join(m.run.workspace.CWD, ref.name)); err == nil {
			return true
		}
	}
	return false
}

func (m *screen) collectUndeliveredSteering() {
	if m.pending == nil {
		return
	}
	items := m.pending.take("steering", true)
	if len(items) == 0 {
		return
	}
	drafts := make([]session.Draft, 0, len(items)+len(m.followUps))
	for _, item := range items {
		drafts = append(drafts, session.Draft{Text: item.Text})
	}
	m.followUps = append(drafts, m.followUps...)
}

func (m *screen) takeFollowUp() session.Draft {
	draft := m.followUps[0]
	count := 1
	if m.run.settings.FollowUpMode == "all" && !m.draftHasAttachments(draft) {
		// Attachment limits apply to each submitted message. Keep drafts
		// with attachments separate even in "all" mode.
		for _, next := range m.followUps[1:] {
			if m.draftHasAttachments(next) {
				break
			}
			combined, ok := mergeDrafts(draft, next)
			if !ok {
				break
			}
			draft = combined
			count++
		}
	}
	m.followUps = slices.Delete(m.followUps, 0, count)
	return draft
}

func mergeDrafts(first, second session.Draft) (session.Draft, bool) {
	separator := ""
	if first.Text != "" && second.Text != "" {
		separator = "\n\n"
	}
	if len(first.Text)+len(separator)+len(second.Text) > inputLimit ||
		len(first.Images)+len(second.Images) > maxAttachmentImages {
		return session.Draft{}, false
	}
	return session.Draft{
		Text:   first.Text + separator + second.Text,
		Images: slices.Concat(first.Images, second.Images),
	}, true
}

func (m *screen) restoreQueuedInput() {
	if m.readingClipboard {
		return
	}
	m.collectUndeliveredSteering()
	draft := session.Draft{Text: m.editor.Value(), Images: m.images}
	var prefix session.Draft
	combined := draft
	count := 0
	for _, next := range m.followUps {
		restored, ok := mergeDrafts(prefix, next)
		if !ok {
			break
		}
		merged, ok := mergeDrafts(restored, draft)
		if !ok {
			break
		}
		prefix, combined = restored, merged
		count++
	}
	if count > 0 {
		m.useQueuedDraft(combined)
	}
	if count < len(m.followUps) {
		m.copyStatus = "Some queued messages did not fit · Ctrl+Q to retrieve"
	}
	m.followUps = slices.Delete(m.followUps, 0, count)
}

func (m *screen) useQueuedDraft(draft session.Draft) {
	m.resetEditor()
	m.editor.SetValue(draft.Text)
	m.images = draft.Images
	m.updateCompletion()
	m.copyStatus = "Queued messages moved to the draft"
	if len(m.images) != 0 {
		m.copyStatus = fmt.Sprintf("Queued draft restored · %d image(s) attached", len(m.images))
	}
}

func queuedDraftLabel(draft session.Draft) string {
	if len(draft.Images) == 0 {
		return draft.Text
	}
	return strings.TrimSpace(draft.Text + fmt.Sprintf("\n[%d screenshot(s) attached]", len(draft.Images)))
}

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
	for i, draft := range m.followUps {
		label := fmt.Sprintf("Follow-up %d · %s", i+1, shortSessionPrompt(queuedDraftLabel(draft)))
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
	p := m.preferences
	if p.command != "/queue" {
		return nil, false
	}
	edit := msg.String() == "enter"
	remove := msg.String() == "delete" || (msg.String() == "backspace" && p.input.Value() == "")
	if !edit && !remove {
		return nil, false
	}
	items := p.matches()
	if len(items) == 0 {
		return nil, true
	}
	id := p.values[items[p.selected]]
	var queued session.Draft
	var consume func() bool
	if suffix, ok := strings.CutPrefix(id, "follow/"); ok {
		index, err := strconv.Atoi(suffix)
		if err == nil && index >= 0 && index < len(m.followUps) {
			queued = m.followUps[index]
			consume = func() bool {
				m.followUps = slices.Delete(m.followUps, index, index+1)
				return true
			}
		}
	} else if m.pending != nil {
		for _, item := range m.pending.snapshot() {
			if item.ID == id {
				queued.Text = item.Text
				consume = func() bool {
					_, err := m.pending.change(id, "", true)
					return err == nil
				}
				break
			}
		}
	}
	m.preferences = nil
	if consume == nil {
		m.copyStatus = "Message already delivered"
		return nil, true
	}
	if edit {
		draft, ok := mergeDrafts(queued, session.Draft{Text: m.editor.Value(), Images: m.images})
		if !ok || m.readingClipboard {
			m.copyStatus = "Clear or shorten the draft to retrieve the queued message"
			return nil, true
		}
		if consume() {
			m.useQueuedDraft(draft)
			return nil, true
		}
	} else if consume() {
		return m.openQueue(), true
	}
	m.copyStatus = "Message already delivered"
	return nil, true
}
