package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

// streamRedactor retains only a suffix that might become a credential in the
// next chunk. No prefix of a possible match is emitted before it is resolved.
type streamRedactor struct {
	secrets []string
	pending string
}

func (r *streamRedactor) push(text string, final bool) string {
	text = r.pending + text
	r.pending = ""
	var out strings.Builder
	for i := 0; i < len(text); {
		match := 0
		partial := false
		for _, secret := range r.secrets {
			if secret == "" {
				continue
			}
			if strings.HasPrefix(text[i:], secret) {
				match = max(match, len(secret))
			}
			if !final && len(text)-i < len(secret) && strings.HasPrefix(secret, text[i:]) {
				partial = true
			}
		}
		if partial {
			r.pending = text[i:]
			break
		}
		if match > 0 {
			out.WriteString("[redacted]")
			i += match
		} else {
			out.WriteByte(text[i])
			i++
		}
	}
	return out.String()
}

// Redact at the model stream boundary so print, TUI, JSON, RPC and SDK observers
// all receive safe chunks, including credentials split across provider events.
// Keep the raw result for the agent's protocol validation and tool execution.
type redactingClient struct {
	model.Client
	secrets []string
}

func (c redactingClient) Stream(ctx context.Context, key string, request model.Request, onText func(string) error) (model.Result, error) {
	text := streamRedactor{secrets: c.secrets}
	reasoning := streamRedactor{secrets: c.secrets}
	emit := func(value string) error {
		if value != "" && onText != nil {
			return onText(value)
		}
		return nil
	}
	onReasoning := request.OnReasoning
	if onReasoning != nil {
		request.OnReasoning = func(value string) error {
			value = reasoning.push(value, false)
			if value != "" {
				return onReasoning(value)
			}
			return nil
		}
	}
	result, err := c.Client.Stream(ctx, key, request, func(value string) error { return emit(text.push(value, false)) })
	if onReasoning != nil {
		if value := reasoning.push("", true); value != "" {
			if flushErr := onReasoning(value); flushErr != nil {
				err = errors.Join(err, flushErr)
			}
		}
	}
	if flushErr := emit(text.push("", true)); flushErr != nil {
		err = errors.Join(err, flushErr)
	}
	return result, err
}

// Clone before redacting to leave tool arguments and provider replay state used
// by the running agent untouched.
func redactEvent(event agent.Event, secrets []string) agent.Event {
	event = cloneEvent(event)
	event.Text = redact(event.Text, secrets)
	event.Detail = redact(event.Detail, secrets)
	event.ToolName = redact(event.ToolName, secrets)
	event.ToolCallID = redact(event.ToolCallID, secrets)
	if event.Message != nil {
		message := (session.Service{Secrets: secrets}).RedactMessage(*event.Message)
		// Provider replay data is opaque and is not needed by UI/SDK event consumers.
		message.Replay = nil
		message.ReplayKey = [32]byte{}
		event.Message = &message
	}
	redactOutcome := func(outcome *model.Outcome) {
		*outcome = (session.Service{Secrets: secrets}).RedactOutcome(*outcome)
	}
	if event.Outcome != nil {
		redactOutcome(event.Outcome)
	}
	for i := range event.ToolResults {
		redactOutcome(&event.ToolResults[i])
	}
	if event.Err != nil && redact(event.Err.Error(), secrets) != event.Err.Error() {
		event.Err = safeEventError{message: redact(event.Err.Error(), secrets), original: event.Err}
	}
	return event
}

type safeEventError struct {
	message  string
	original error
}

func (e safeEventError) Error() string { return e.message }

// Preserve classification without exposing the original error through Unwrap.
func (e safeEventError) Is(target error) bool { return errors.Is(e.original, target) }
