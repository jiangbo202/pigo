package cli

import (
	"crypto/rand"
	"errors"
	"strings"
	"sync"
)

type queuedMessage struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}
type messageQueue struct {
	mu    sync.Mutex
	items []queuedMessage
}

func (q *messageQueue) add(kind, text string) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if kind != "steering" && kind != "follow-up" {
		return "", errors.New("kind must be steering or follow-up")
	}
	if strings.TrimSpace(text) == "" || len(text) > inputLimit {
		return "", errors.New("provide non-empty text of at most 1 MiB")
	}
	if len(q.items) >= 16 {
		return "", errors.New("queue is full")
	}
	id := rand.Text()
	q.items = append(q.items, queuedMessage{ID: id, Kind: kind, Text: text})
	return id, nil
}
func (q *messageQueue) snapshot() []queuedMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]queuedMessage{}, q.items...)
}
func (q *messageQueue) change(id, text string, remove bool) (queuedMessage, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !remove && (strings.TrimSpace(text) == "" || len(text) > inputLimit) {
		return queuedMessage{}, errors.New("provide non-empty text of at most 1 MiB")
	}
	for i, item := range q.items {
		if item.ID == id {
			if remove {
				q.items = append(q.items[:i], q.items[i+1:]...)
			} else {
				q.items[i].Text = text
			}
			return item, nil
		}
	}
	return queuedMessage{}, errors.New("message was already delivered or removed")
}
func (q *messageQueue) count(kind string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, item := range q.items {
		if item.Kind == kind {
			n++
		}
	}
	return n
}
func (q *messageQueue) take(kind string, all bool) []queuedMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	var taken, remaining []queuedMessage
	for _, item := range q.items {
		if item.Kind == kind && (all || len(taken) == 0) {
			taken = append(taken, item)
		} else {
			remaining = append(remaining, item)
		}
	}
	q.items = remaining
	return taken
}
func queueText(items []queuedMessage) string {
	var texts []string
	for _, item := range items {
		texts = append(texts, item.Text)
	}
	return strings.Join(texts, "\n\n")
}

func (m *screen) steeringLen() int {
	if m.pending != nil {
		return m.pending.count("steering")
	}
	return len(m.steering)
}

func (r invocation) pollSteering() func() []string {
	if r.pending == nil {
		return nil
	}
	return func() []string {
		items := r.pending.take("steering", r.settings.SteeringMode != "one-at-a-time")
		var texts []string
		for _, item := range items {
			texts = append(texts, item.Text)
		}
		return texts
	}
}
func (r invocation) pendingSteering() func() bool {
	if r.pending == nil {
		return nil
	}
	return func() bool { return r.pending.count("steering") > 0 }
}
