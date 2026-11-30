package messages

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/streamhttp"
)

type usage struct {
	Input      *int `json:"input_tokens"`
	CacheRead  *int `json:"cache_read_input_tokens"`
	CacheWrite *int `json:"cache_creation_input_tokens"`
	Output     *int `json:"output_tokens"`
}

type event struct {
	Type    string `json:"type"`
	Index   *int   `json:"index"`
	Message *struct {
		Role  model.Role `json:"role"`
		Usage *usage     `json:"usage"`
	} `json:"message"`
	Content *block `json:"content_block"`
	Delta   *struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Partial string `json:"partial_json"`
		Stop    string `json:"stop_reason"`
	} `json:"delta"`
	Usage *usage          `json:"usage"`
	Error json.RawMessage `json:"error"`
}

type streamState struct {
	started                      bool
	active                       *block
	index                        int
	blocks                       []model.Block
	ids                          map[string]bool
	stop                         string
	activeText                   strings.Builder
	args                         strings.Builder
	totalBytes                   int
	textPresent                  bool
	usage                        model.Usage
	usageSeen                    bool
	input, cacheRead, cacheWrite int
}

func decode(r io.Reader, onText func(string) error) (model.Result, error) {
	reader := streamhttp.NewReader(r)
	state := streamState{ids: make(map[string]bool)}
	for {
		frame, err := reader.Next()
		if err != nil {
			return model.Result{}, err
		}
		var e event
		if err := json.Unmarshal(frame, &e); err != nil || e.Type == "" {
			return model.Result{}, protocol("malformed Messages event")
		}
		switch e.Type {
		case "ping":
			continue
		case "error":
			if streamhttp.ContextOverflowError(e.Error) {
				return model.Result{}, model.ErrContextOverflow
			}
			return model.Result{}, fmt.Errorf("%w: Messages stream reported an error", model.ErrRemote)
		case "message_start":
			if state.started || e.Message == nil || e.Message.Role != model.Assistant {
				return model.Result{}, protocol("invalid Messages start")
			}
			state.started = true
			state.recordUsage(e.Message.Usage)
		case "content_block_start", "content_block_delta", "content_block_stop":
			if err := state.content(e, onText); err != nil {
				return model.Result{}, err
			}
		case "message_delta":
			if !state.started || state.active != nil || e.Delta == nil || (state.stop != "" && e.Delta.Stop != "" && state.stop != e.Delta.Stop) {
				return model.Result{}, protocol("invalid Messages trailer")
			}
			if e.Delta.Stop != "" {
				state.stop = e.Delta.Stop
			}
			state.recordUsage(e.Usage)
		case "message_stop":
			return state.finish()
		}
	}
}

func (s *streamState) content(e event, onText func(string) error) error {
	if !s.started || s.stop != "" || e.Index == nil || *e.Index != s.index || s.index >= 128 {
		return protocol("invalid Messages content index")
	}
	switch e.Type {
	case "content_block_start":
		if s.active != nil || e.Content == nil {
			return protocol("invalid Messages content start")
		}
		s.active = e.Content
		switch e.Content.Type {
		case "text":
			return s.text(e.Content.Text, onText)
		case "tool_use":
			if e.Content.ID == "" || e.Content.Name == "" || s.ids[e.Content.ID] {
				return protocol("invalid Messages tool identity")
			}
			s.ids[e.Content.ID] = true
		default:
			return protocol("unsupported Messages block type")
		}
	case "content_block_delta":
		if s.active == nil || e.Delta == nil {
			return protocol("unexpected Messages content delta")
		}
		switch {
		case s.active.Type == "text" && e.Delta.Type == "text_delta":
			return s.text(e.Delta.Text, onText)
		case s.active.Type == "tool_use" && e.Delta.Type == "input_json_delta":
			if s.args.Len()+len(e.Delta.Partial) > model.MaxArgumentsBytes {
				return protocol("Messages arguments exceed size limit")
			}
			s.args.WriteString(e.Delta.Partial)
		default:
			return protocol("unsupported Messages content delta")
		}
	case "content_block_stop":
		if s.active == nil {
			return protocol("unexpected Messages content stop")
		}
		if s.active.Type == "text" {
			s.blocks = append(s.blocks, model.Block{Value: s.activeText.String()})
		} else {
			raw := s.active.Input
			if s.args.Len() != 0 {
				raw = json.RawMessage(s.args.String())
			}
			if len(raw) > model.MaxArgumentsBytes || !isObject(raw) {
				return protocol("invalid Messages tool arguments")
			}
			s.blocks = append(s.blocks, model.Block{Call: &model.ToolCall{ID: s.active.ID, Name: s.active.Name, Arguments: raw}})
		}
		s.activeText.Reset()
		s.args.Reset()
		s.active = nil
		s.index++
	}
	return nil
}

func (s *streamState) text(value string, onText func(string) error) error {
	s.totalBytes += len(value)
	if s.totalBytes > 1<<20 {
		return model.ErrOutputLimit
	}
	s.activeText.WriteString(value)
	s.textPresent = s.textPresent || strings.TrimSpace(value) != ""
	if value != "" && onText != nil {
		return onText(value)
	}
	return nil
}

func (s *streamState) recordUsage(u *usage) {
	if u == nil {
		return
	}
	s.usageSeen = true
	if u.Input != nil {
		s.input = *u.Input
	}
	if u.CacheRead != nil {
		s.cacheRead = *u.CacheRead
		s.usage.CacheReported = true
	}
	if u.CacheWrite != nil {
		s.cacheWrite = *u.CacheWrite
		s.usage.CacheReported = true
	}
	if u.Output != nil {
		s.usage.OutputTokens = *u.Output
	}
}

func (s *streamState) finish() (model.Result, error) {
	if !s.started || s.active != nil || s.stop == "" {
		return model.Result{}, protocol("incomplete Messages trailer")
	}
	result := model.Result{Message: model.Message{Role: model.Assistant, Blocks: s.blocks}}
	if s.usageSeen {
		if s.input < 0 || s.cacheRead < 0 || s.cacheWrite < 0 || s.usage.OutputTokens < 0 {
			return model.Result{}, protocol("invalid Messages usage")
		}
		s.usage.CacheReadTokens, s.usage.CacheWriteTokens = s.cacheRead, s.cacheWrite
		s.usage.InputTokens = s.input + s.cacheRead + s.cacheWrite
		s.usage.TotalTokens = s.usage.InputTokens + s.usage.OutputTokens
		result.Usage = &s.usage
	}
	switch s.stop {
	case "end_turn", "stop_sequence":
		if len(s.ids) != 0 {
			return model.Result{}, protocol("Messages ended with unexpected tool calls")
		}
		if !s.textPresent {
			return model.Result{}, model.ErrEmptyResponse
		}
		result.Stop = model.StopCompleted
	case "tool_use":
		if len(s.ids) == 0 {
			return model.Result{}, protocol("Messages ended without tool calls")
		}
		result.Stop = model.StopTools
	case "max_tokens":
		return model.Result{}, model.ErrOutputLimit
	case "model_context_window_exceeded":
		return model.Result{}, model.ErrContextOverflow
	case "refusal", "content_filter":
		return model.Result{}, model.ErrFiltered
	default:
		return model.Result{}, protocol("unsupported Messages stop reason")
	}
	return result, nil
}

func protocol(msg string) error { return fmt.Errorf("%w: %s", model.ErrProtocol, msg) }
