package chatcompletions

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/streamhttp"
)

type chunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Content   string      `json:"content"`
			Reasoning string      `json:"reasoning_content"`
			Refusal   string      `json:"refusal"`
			Calls     []callDelta `json:"tool_calls"`
		} `json:"delta"`
		Finish model.StopReason `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		Input            int  `json:"prompt_tokens"`
		Output           int  `json:"completion_tokens"`
		Total            int  `json:"total_tokens"`
		DeepSeekCacheHit *int `json:"prompt_cache_hit_tokens"`
		PromptDetails    struct {
			Cached *int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

type callDelta struct {
	Index    *int         `json:"index"`
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function callFunction `json:"function"`
}

type partialCall struct {
	id   strings.Builder
	name strings.Builder
	args strings.Builder
}

func decodeStream(r io.Reader, onText, onReasoning func(string) error) (model.Result, error) {
	reader := streamhttp.NewReader(r)
	var text, reasoning strings.Builder
	var blocks []model.Block
	var callSlots []int
	calls := make(map[int]*partialCall)
	textBytes := 0
	flushText := func() {
		if text.Len() != 0 {
			blocks = append(blocks, model.Block{Value: text.String()})
			text.Reset()
		}
	}
	var stop model.StopReason
	var usage *model.Usage
	for {
		data, err := reader.Next()
		if err != nil {
			return model.Result{}, err
		}
		if string(data) == "[DONE]" {
			break
		}
		var event chunk
		if err := json.Unmarshal(data, &event); err != nil {
			return model.Result{}, fmt.Errorf("%w: malformed JSON event", model.ErrProtocol)
		}
		if len(event.Error) != 0 && string(event.Error) != "null" {
			if err := streamhttp.ClassifyStreamError(event.Error); err != nil {
				return model.Result{}, err
			}
			return model.Result{}, fmt.Errorf("%w: stream reported an error", model.ErrRemote)
		}
		if event.Usage != nil {
			stats := event.Usage
			if usage != nil || stats.Input < 0 || stats.Output < 0 || stats.Total < 0 {
				return model.Result{}, fmt.Errorf("%w: invalid token usage", model.ErrProtocol)
			}
			usage = &model.Usage{InputTokens: stats.Input, OutputTokens: stats.Output, TotalTokens: stats.Total}
			cached := stats.PromptDetails.Cached
			if stats.DeepSeekCacheHit != nil {
				cached = stats.DeepSeekCacheHit
			}
			if cached != nil && *cached >= 0 && *cached <= stats.Input {
				usage.CacheReported = true
				usage.CacheReadTokens = *cached
			}
			if len(event.Choices) == 0 && stop != "" {
				continue
			}
		}
		if len(event.Choices) != 1 || event.Choices[0].Index != 0 || stop != "" {
			return model.Result{}, fmt.Errorf("%w: unexpected completion chunk", model.ErrProtocol)
		}

		choice := event.Choices[0]
		switch choice.Finish {
		case "", model.StopCompleted, model.StopLength, model.StopFiltered, model.StopTools:
			stop = choice.Finish
		case "model_context_window_exceeded":
			return model.Result{}, model.ErrContextOverflow
		case "insufficient_system_resource":
			return model.Result{}, fmt.Errorf("%w: provider reported insufficient system resources (%w)", model.ErrRemote, model.ErrTransient)
		case "aborted":
			return model.Result{}, fmt.Errorf("%w: provider aborted generation", model.ErrInterrupted)
		default:
			return model.Result{}, fmt.Errorf("%w: unsupported finish reason", model.ErrProtocol)
		}
		if event.Usage != nil && stop == "" {
			return model.Result{}, fmt.Errorf("%w: token usage arrived before completion", model.ErrProtocol)
		}
		value := choice.Delta.Content + choice.Delta.Refusal
		textBytes += len(value) + len(choice.Delta.Reasoning)
		if textBytes > maxOutputBytes {
			return model.Result{}, model.ErrOutputLimit
		}
		text.WriteString(value)
		reasoning.WriteString(choice.Delta.Reasoning)
		if onReasoning != nil && choice.Delta.Reasoning != "" {
			if err := onReasoning(choice.Delta.Reasoning); err != nil {
				return model.Result{}, fmt.Errorf("write streaming reasoning: %w", err)
			}
		}
		if value != "" && onText != nil {
			if err := onText(value); err != nil {
				return model.Result{}, fmt.Errorf("write streaming output: %w", err)
			}
		}
		for _, delta := range choice.Delta.Calls {
			if delta.Index == nil || *delta.Index < 0 || *delta.Index >= 32 ||
				(delta.Type != "" && delta.Type != "function") {
				return model.Result{}, fmt.Errorf("%w: invalid tool call delta", model.ErrProtocol)
			}
			index := *delta.Index
			current := calls[index]
			if current == nil {
				current = &partialCall{}
				calls[index] = current
				flushText()
				callSlots = append(callSlots, len(blocks))
				blocks = append(blocks, model.Block{})
			}
			if current.id.Len()+len(delta.ID) > 256 || current.name.Len()+len(delta.Function.Name) > 128 ||
				current.args.Len()+len(delta.Function.Arguments) > model.MaxArgumentsBytes {
				return model.Result{}, fmt.Errorf("%w: tool call exceeds size limits", model.ErrProtocol)
			}
			current.id.WriteString(delta.ID)
			current.name.WriteString(delta.Function.Name)
			current.args.WriteString(delta.Function.Arguments)
		}
	}

	flushText()
	result := model.Result{
		Message: model.Message{Role: model.Assistant, Blocks: blocks, Reasoning: reasoning.String()},
		Stop:    stop, Usage: usage,
	}
	switch stop {
	case model.StopLength:
		return result, model.ErrOutputLimit
	case model.StopFiltered:
		return result, model.ErrFiltered
	case model.StopCompleted:
		if len(calls) != 0 {
			return model.Result{}, fmt.Errorf("%w: stop with unfinished tool calls", model.ErrProtocol)
		}
		if len(blocks) == 0 || strings.TrimSpace(blocks[0].Value) == "" {
			return result, model.ErrEmptyResponse
		}
		return result, nil
	case model.StopTools:
		if len(calls) == 0 {
			return model.Result{}, fmt.Errorf("%w: tool finish without calls", model.ErrProtocol)
		}
		seen := make(map[string]bool, len(calls))
		for index, slot := range callSlots {
			current := calls[index]
			if current == nil {
				return model.Result{}, fmt.Errorf("%w: missing tool call index", model.ErrProtocol)
			}
			id, name, arguments := current.id.String(), current.name.String(), json.RawMessage(current.args.String())
			if strings.TrimSpace(id) == "" || strings.TrimSpace(name) == "" || seen[id] || !json.Valid(arguments) {
				return model.Result{}, fmt.Errorf("%w: incomplete or repeated tool call", model.ErrProtocol)
			}
			seen[id] = true
			blocks[slot].Call = &model.ToolCall{ID: id, Name: name, Arguments: arguments}
		}
		return result, nil
	default:
		return model.Result{}, fmt.Errorf("%w: missing finish reason", model.ErrProtocol)
	}
}
