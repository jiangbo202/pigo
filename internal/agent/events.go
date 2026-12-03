package agent

import (
	"context"
	"crypto/rand"
	"errors"
)

type eventStreamKey struct{}
type eventTurnKey struct{}

// WithEventStream creates a single ordered stream for a run or standalone operation.
func WithEventStream(ctx context.Context, sessionID string, observe Observer) (context.Context, string) {
	if sessionID == "" {
		sessionID = rand.Text()
	}
	runID := rand.Text()
	seq := 0
	emit := Observer(func(ctx context.Context, event Event) error {
		seq++
		event.Seq, event.SessionID, event.RunID = seq, sessionID, runID
		if event.TurnID == "" {
			event.TurnID, _ = ctx.Value(eventTurnKey{}).(string)
		}
		if observe != nil {
			return observe(ctx, event)
		}
		return nil
	})
	return context.WithValue(ctx, eventStreamKey{}, emit), runID
}

func EmitEvent(ctx context.Context, event Event) error {
	if emit, ok := ctx.Value(eventStreamKey{}).(Observer); ok {
		return emit(ctx, event)
	}
	return nil
}

func StatusForError(err error) RunStatus {
	switch {
	case errors.Is(err, context.Canceled):
		return Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return TimedOut
	case err != nil:
		return Failed
	default:
		return Succeeded
	}
}
