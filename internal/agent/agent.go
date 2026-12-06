package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/tools"
)

type EventType string

const (
	RunStarted         EventType = "run_started"
	TurnStarted        EventType = "turn_started"
	TextDelta          EventType = "text_delta"
	TurnFinished       EventType = "turn_finished"
	TurnCompleted      EventType = "turn_completed"
	Steered            EventType = "steered"
	ExtensionReceived  EventType = "extension_received"
	ToolStarted        EventType = "tool_started"
	ToolProgress       EventType = "tool_progress"
	ToolFinished       EventType = "tool_finished"
	CompactionStarted  EventType = "compaction_started"
	CompactionFinished EventType = "compaction_finished"
	RetryScheduled     EventType = "retry_scheduled"
	RunFinished        EventType = "run_finished"
)

type RunStatus string

const (
	Succeeded RunStatus = "succeeded"
	Failed    RunStatus = "failed"
	Canceled  RunStatus = "canceled"
	TimedOut  RunStatus = "timed_out"
)

type Event struct {
	Type               EventType
	SessionID          string
	RunID              string
	TurnID             string
	ToolCallID         string
	ToolName           string
	Seq                int
	Text               string
	Status             RunStatus
	Usage              *model.Usage
	Message            *model.Message
	Outcome            *model.Outcome
	ToolResults        []model.Outcome
	Retry              *RetryInfo
	Compaction         *CompactionInfo
	Err                error
	Detail             string
	ExtensionMessageID string
}

type ExtensionInput struct {
	ID   string
	Text string
}

type RetryInfo struct {
	Attempt, MaxRetries int
	Delay               time.Duration
	Reason              string
}

type CompactionInfo struct {
	Reason               string `json:"reason"`
	EstimatedInputTokens int    `json:"estimated_input_tokens"`
	ContextWindow        int    `json:"context_window"`
}

// Observer receives events in order with synchronous backpressure. It should
// return promptly on cancellation. Tool outcomes and the terminal event are
// delivered even after cancellation so committed work can be reported.
type Observer func(context.Context, Event) error

type Limits struct {
	Turns       int // Zero means no model turn limit.
	Calls       int
	OutputBytes int
	Duration    time.Duration
}

type Runner struct {
	Model                  model.Client
	Key                    string
	Tools                  *tools.Registry
	Limits                 Limits
	Observe                Observer
	PrepareTurn            func(context.Context, model.Request) (model.Request, error)
	BeforeRequest          func(model.Request) error
	BeforeFileChange       func(runID, callID string, change tools.FileChange) error
	RecoverOverflow        func(context.Context, model.Request, model.Request) (model.Request, error)
	Steering               <-chan string
	SteeringOneAtATime     bool
	PollSteering           func() []string
	PendingSteering        func() bool
	PollExtensionInputs    func() []ExtensionInput
	PendingExtensionInputs func() bool
	Approve                func(context.Context, model.ToolCall, string) (bool, error)
}

var ErrBudget = errors.New("run budget exhausted")

func WithRunTimeout(parent context.Context, duration time.Duration) (context.Context, context.CancelFunc) {
	if duration > 0 {
		return context.WithTimeout(parent, duration)
	}
	return context.WithCancel(parent)
}

func (r Runner) Run(parent context.Context, sessionID string, request model.Request) (final model.Result, err error) {
	ctx, cancel := WithRunTimeout(parent, r.Limits.Duration)
	defer cancel()
	ctx, runID := WithEventStream(ctx, sessionID, r.Observe)
	emit := EmitEvent
	defer func() {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == context.DeadlineExceeded && parent.Err() == nil {
			err = fmt.Errorf("task exceeded its time limit (%s): %w", r.Limits.Duration, err)
		}
		endErr := emit(context.WithoutCancel(ctx), Event{Type: RunFinished, Status: StatusForError(err), Err: err})
		if endErr != nil {
			err = errors.Join(err, endErr)
		}
	}()
	if err := emit(ctx, Event{Type: RunStarted}); err != nil {
		return model.Result{}, err
	}

	request.Messages = append([]model.Message(nil), request.Messages...)
	seen := make(map[string]bool)
	retriedOverflow := false
	remaining := r.Limits.OutputBytes
	consume := func(size int) error {
		if size > remaining {
			return fmt.Errorf("%w: output bytes", ErrBudget)
		}
		remaining -= size
		return nil
	}
	for turn := 1; ; turn++ {
		if err := ctx.Err(); err != nil {
			return model.Result{}, err
		}
		turnID := fmt.Sprintf("%s/%d", runID, turn)
		turnCtx := context.WithValue(ctx, eventTurnKey{}, turnID)
		var steering []string
		if r.PollSteering != nil {
			steering = r.PollSteering()
		} else {
			count := len(r.Steering)
			if r.SteeringOneAtATime {
				count = min(1, count)
			}
		drain:
			for range count {
				select {
				case text := <-r.Steering:
					steering = append(steering, text)
				default:
					break drain
				}
			}
		}
		for _, text := range steering {
			message := model.Message{Role: model.User, Blocks: []model.Block{{Value: text}}}
			if err := emit(ctx, Event{Type: Steered, TurnID: turnID, Message: &message}); err != nil {
				return model.Result{}, err
			}
			request.Messages = append(request.Messages, message)
		}
		if r.PollExtensionInputs != nil {
			for _, input := range r.PollExtensionInputs() {
				message := model.Message{Role: model.User, Blocks: []model.Block{{Value: input.Text}}}
				if err := emit(turnCtx, Event{Type: ExtensionReceived, ExtensionMessageID: input.ID, Message: &message}); err != nil {
					return model.Result{}, err
				}
				request.Messages = append(request.Messages, message)
			}
		}
		if err := emit(ctx, Event{Type: TurnStarted, TurnID: turnID}); err != nil {
			return model.Result{}, err
		}

		input := request
		if r.PrepareTurn != nil {
			var err error
			input, err = r.PrepareTurn(turnCtx, request)
			if err != nil {
				return model.Result{}, err
			}
		}
		streamed := 0
		forward := func(text string, send func(string) error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := consume(len(text)); err != nil {
				return err
			}
			streamed += len(text)
			return send(text)
		}
		stream := func(input model.Request) (model.Result, error) {
			if err := turnCtx.Err(); err != nil {
				return model.Result{}, err
			}
			if r.BeforeRequest != nil {
				if err := r.BeforeRequest(input); err != nil {
					return model.Result{}, err
				}
			}
			if onReasoning := input.OnReasoning; onReasoning != nil {
				input.OnReasoning = func(value string) error { return forward(value, onReasoning) }
			}
			return r.Model.Stream(turnCtx, r.Key, input, func(text string) error {
				return forward(text, func(value string) error {
					return emit(ctx, Event{Type: TextDelta, TurnID: turnID, Text: value})
				})
			})
		}
		response, err := stream(input)
		if ctx.Err() == nil && streamed == 0 && !retriedOverflow && r.RecoverOverflow != nil && errors.Is(err, model.ErrContextOverflow) {
			retriedOverflow = true
			retry, recoveryErr := r.RecoverOverflow(turnCtx, request, input)
			if recoveryErr != nil {
				return model.Result{}, errors.Join(err, recoveryErr)
			}
			if publishErr := emit(turnCtx, Event{Type: RetryScheduled, Retry: &RetryInfo{
				Attempt: 1, MaxRetries: 1, Reason: "context_overflow",
			}, Err: err}); publishErr != nil {
				return model.Result{}, publishErr
			}
			response, err = stream(retry)
		}
		if ctx.Err() != nil {
			return model.Result{}, ctx.Err()
		}
		if err != nil {
			return model.Result{}, err
		}

		calls, size, err := inspect(response, seen)
		if err != nil {
			return model.Result{}, err
		}
		if err := consume(max(0, size-streamed)); err != nil {
			return model.Result{}, err
		}
		if err := emit(ctx, Event{Type: TurnFinished, TurnID: turnID, Usage: response.Usage, Message: &response.Message}); err != nil {
			return model.Result{}, err
		}
		turnLimitReached := turn == r.Limits.Turns
		if len(calls) == 0 {
			if err := emit(turnCtx, Event{Type: TurnCompleted}); err != nil {
				return model.Result{}, err
			}
			if !turnLimitReached && (r.hasSteering() || (r.PendingExtensionInputs != nil && r.PendingExtensionInputs())) {
				request.Messages = append(request.Messages, response.Message)
				continue
			}
			return response, nil
		}
		if turnLimitReached {
			return model.Result{}, fmt.Errorf("%w: model turns", ErrBudget)
		}
		if len(seen)+len(calls) > r.Limits.Calls {
			return model.Result{}, fmt.Errorf("%w: tool calls", ErrBudget)
		}
		if r.Tools == nil || len(request.Tools) == 0 {
			return model.Result{}, fmt.Errorf("%w: tool calls without an enabled tool set", model.ErrProtocol)
		}
		request.Messages = append(request.Messages, response.Message)
		results := make([]model.Outcome, 0, len(calls))
		for _, call := range calls {
			if err := ctx.Err(); err != nil {
				return model.Result{}, err
			}
			seen[call.ID] = true
			var action tools.Action
			var result model.Outcome
			if r.hasSteering() {
				result = model.Outcome{Status: model.ToolInterrupted, Output: "Skipped because a steering message is pending."}
			} else {
				action, result = r.Tools.Prepare(ctx, call)
			}
			if action.Apply != nil && r.Approve != nil && action.Preview != "" {
				approved, err := r.Approve(ctx, call, action.Preview)
				if err != nil {
					return model.Result{}, err
				}
				if !approved {
					action.Apply = nil
					result = model.Outcome{Status: model.ToolDenied, Output: "tool operation was not approved"}
				}
			}
			if action.Apply != nil {
				if err := emit(ctx, Event{Type: ToolStarted, TurnID: turnID, ToolCallID: call.ID, ToolName: call.Name, Text: action.Preview, Detail: action.Detail}); err != nil {
					return model.Result{}, err
				}
				if err := ctx.Err(); err != nil {
					result.Status, result.Output = model.ToolInterrupted, err.Error()
				} else {
					if action.Change != nil && r.BeforeFileChange != nil {
						if err := r.BeforeFileChange(runID, call.ID, *action.Change); err != nil {
							return model.Result{}, fmt.Errorf("file tool was not started: %w", err)
						}
					}
					result = action.Apply(tools.WithProgress(ctx, func(ctx context.Context, text string) error {
						return emit(ctx, Event{Type: ToolProgress, TurnID: turnID, ToolCallID: call.ID, ToolName: call.Name, Text: text})
					}))
				}
			}
			if !result.ValidPayload() {
				result.Status = model.ToolFailed
				result.Output += "\nTool returned invalid or oversized images or details."
				result.Images, result.Details = nil, nil
			}
			result.ID, result.Name = call.ID, call.Name
			snapshot := result
			if err := emit(context.WithoutCancel(ctx), Event{
				Type: ToolFinished, TurnID: turnID, ToolCallID: call.ID, Outcome: &snapshot,
			}); err != nil {
				return model.Result{}, err
			}
			if err := ctx.Err(); err != nil {
				return model.Result{}, err
			}
			if err := consume(len(result.Output)); err != nil {
				return model.Result{}, err
			}
			request.Messages = append(request.Messages, model.Message{Role: model.ToolResult, Outcome: &result})
			results = append(results, result)
		}
		if err := emit(turnCtx, Event{Type: TurnCompleted, ToolResults: results}); err != nil {
			return model.Result{}, err
		}
	}
}

func inspect(result model.Result, seen map[string]bool) ([]model.ToolCall, int, error) {
	var calls []model.ToolCall
	var text strings.Builder
	size := len(result.Message.Reasoning)
	for _, item := range result.Message.Replay {
		size += len(item)
	}
	ids := make(map[string]bool)
	if result.Message.Role != model.Assistant || result.Message.Outcome != nil {
		return nil, 0, fmt.Errorf("%w: expected an assistant message", model.ErrProtocol)
	}
	for _, block := range result.Message.Blocks {
		if block.Call == nil {
			if !utf8.ValidString(block.Value) {
				return nil, 0, fmt.Errorf("%w: message text is not UTF-8", model.ErrProtocol)
			}
			text.WriteString(block.Value)
			size += len(block.Value)
			continue
		}
		call := *block.Call
		if block.Value != "" || strings.TrimSpace(call.ID) == "" || len(call.ID) > 256 ||
			ids[call.ID] || seen[call.ID] || strings.TrimSpace(call.Name) == "" || len(call.Name) > 128 || len(call.Arguments) > model.MaxArgumentsBytes ||
			!utf8.Valid(call.Arguments) || !json.Valid(call.Arguments) {
			return nil, 0, fmt.Errorf("%w: malformed or repeated tool call", model.ErrProtocol)
		}
		ids[call.ID] = true
		calls = append(calls, call)
		size += len(call.ID) + len(call.Name) + len(call.Arguments)
	}
	if len(calls) > 0 && result.Stop == model.StopTools {
		return calls, size, nil
	}
	if len(calls) == 0 && result.Stop == model.StopCompleted {
		if strings.TrimSpace(text.String()) == "" {
			return nil, 0, model.ErrEmptyResponse
		}
		return nil, size, nil
	}
	return nil, 0, fmt.Errorf("%w: finish reason does not match the assistant message", model.ErrProtocol)
}

func (r Runner) hasSteering() bool {
	if r.PendingSteering != nil {
		return r.PendingSteering()
	}
	return len(r.Steering) > 0
}
