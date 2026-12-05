package cli

import (
	"strings"
	"unicode/utf8"

	"github.com/jiangbo202/pigo/internal/agent"
)

// Keep recovery state separate from the bounded replay of complete events.
const rpcRunTextLimit = 4 << 20

type rpcRunText struct {
	turns []*rpcTurnText
	bytes int
}

type rpcTurnText struct {
	id        string
	text      strings.Builder
	completed bool
	truncated bool
}

type rpcTurnSnapshot struct {
	TurnID    string `json:"turn_id"`
	Text      string `json:"text"`
	Completed bool   `json:"completed"`
	Truncated bool   `json:"truncated"`
}

func (r *rpcRunText) observe(event jsonEvent) {
	if event.TurnID == "" || (event.Type != agent.TextDelta && event.Type != agent.TurnFinished) {
		return
	}
	if len(r.turns) == 0 || r.turns[len(r.turns)-1].id != event.TurnID {
		r.turns = append(r.turns, &rpcTurnText{id: event.TurnID})
	}
	turn := r.turns[len(r.turns)-1]
	if event.Type == agent.TurnFinished {
		r.bytes -= turn.text.Len()
		turn.text.Reset()
		turn.completed, turn.truncated = true, false
	}
	if turn.truncated {
		return
	}
	text := event.Text
	if n := rpcRunTextLimit - r.bytes; len(text) > n {
		for n > 0 && !utf8.RuneStart(text[n]) {
			n--
		}
		text = text[:n]
		turn.truncated = true
	}
	turn.text.WriteString(text)
	r.bytes += len(text)
}

func (r *rpcRunText) snapshot() []rpcTurnSnapshot {
	turns := make([]rpcTurnSnapshot, 0, len(r.turns))
	for _, turn := range r.turns {
		turns = append(turns, rpcTurnSnapshot{TurnID: turn.id, Text: turn.text.String(), Completed: turn.completed, Truncated: turn.truncated})
	}
	return turns
}
