package cli

import (
	"context"
	"fmt"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/extensions"
	"github.com/jiangbo202/pigo/internal/session"
)

type extensionMessage struct {
	id       string
	text     string
	delivery string
}

const extensionMessageBatchSize = 8

type extensionInbox struct {
	mu        sync.Mutex
	sessionID string
	items     []agent.ExtensionInput
	seen      map[string]bool
}

func (q *extensionInbox) bind(sessionID string, seen map[string]bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sessionID, q.items, q.seen = sessionID, nil, seen
}

func (q *extensionInbox) offer(sessionID string, message extensionMessage) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.sessionID == sessionID && !q.seen[message.id] && len(q.items) < extensionMessageBatchSize {
		q.seen[message.id] = true
		q.items = append(q.items, agent.ExtensionInput{ID: message.id, Text: message.text})
	}
}

func (q *extensionInbox) take() []agent.ExtensionInput {
	q.mu.Lock()
	defer q.mu.Unlock()
	items := q.items
	q.items = nil
	return items
}

func (q *extensionInbox) pending() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items) != 0
}

func (m *screen) extensionMayDeliver(messageID string, trusted map[string]bool) bool {
	id, _, _ := strings.Cut(messageID, "/")
	if allowed, checked := trusted[id]; checked {
		return allowed
	}
	allowed := false
	item, err := m.run.resources.Find("extensions", id)
	if err == nil && item.AutoStart {
		extension, err := extensions.Load(item)
		allowed = err == nil && extension.TaskMessages && item.VerifyCode() == nil
	}
	trusted[id] = allowed
	return allowed
}

func (r *invocation) deliverExtensionMessages(service session.Service, messages []extensionMessage, trigger bool) (bool, error) {
	started := false
	for i, message := range messages {
		wake := trigger && i == len(messages)-1
		added, err := service.DeliverExtension(message.id, message.text, r.workspace.CWD, wake)
		if err != nil {
			return false, err
		}
		if added {
			fmt.Fprintln(r.Output, terminalText(message.text))
		}
		started = started || (added && wake)
	}
	return started, nil
}

func (m *screen) dispatchExtensionMessages(items []extensionMessage) tea.Cmd {
	if len(items) == 0 {
		return nil
	}
	trusted := map[string]bool{}
	if m.cancel != nil {
		if m.extensionRunSession != "" && !m.suppressExtensionWake && m.extensionInbox != nil {
			for _, message := range items {
				if message.delivery == "steer" && m.extensionMayDeliver(message.id, trusted) {
					m.extensionInbox.offer(m.extensionRunSession, message)
				}
			}
		}
		return nil
	}
	if m.active == nil || m.preferences != nil ||
		len(m.followUps) != 0 || m.editor.Value() != "" || m.readingClipboard || len(m.images) != 0 {
		return nil
	}
	var messages []extensionMessage
	lastWake := -1
	for _, message := range items {
		if m.extensionTaskNotice.attempted[message.id] || m.active.HasExtensionMessage(message.id) {
			continue
		}
		if !m.extensionMayDeliver(message.id, trusted) {
			continue
		}
		if message.delivery == "steer" || message.delivery == "follow_up" {
			lastWake = len(messages)
		}
		messages = append(messages, message)
		m.extensionTaskNotice.attempted[message.id] = true
		if len(messages) == extensionMessageBatchSize {
			break
		}
	}
	if len(messages) == 0 {
		return nil
	}
	wake := lastWake >= 0 && !m.suppressExtensionWake
	if wake {
		messages[lastWake], messages[len(messages)-1] = messages[len(messages)-1], messages[lastWake]
	}
	return m.start(func(r *invocation, active **session.Journal) (task, bool) {
		return func(ctx context.Context, approve approval) {
			if wake {
				if err := r.executePromptInput(ctx, active, "", false, approve, nil, messages); err != nil {
					fmt.Fprintln(r.Diagnostics, err.Message)
					if !(*active).HasExtensionMessage(messages[len(messages)-1].id) {
						if _, err := r.deliverExtensionMessages(session.Service{Journal: *active}, messages, false); err != nil {
							fmt.Fprintln(r.Diagnostics, err)
						}
					}
				}
				return
			}
			if _, err := r.deliverExtensionMessages(session.Service{Journal: *active}, messages, false); err != nil {
				fmt.Fprintln(r.Diagnostics, err)
			}
		}, false
	}, false)
}
