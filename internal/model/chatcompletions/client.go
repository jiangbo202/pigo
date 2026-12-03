package chatcompletions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/streamhttp"
)

const (
	maxOutputBytes = 1 << 20
)

type Client struct {
	http     *http.Client
	endpoint string
	deepSeek bool
	compat   Compatibility
}

func (c *Client) ValidateCapabilities(controls model.Capabilities) error {
	if c.deepSeek {
		for _, level := range controls.ThinkingLevels {
			switch level {
			case model.ThinkingOff, model.ThinkingLow, model.ThinkingHigh, model.ThinkingMax:
			default:
				return fmt.Errorf("invalid DeepSeek thinking level %q", level)
			}
		}
	}
	return nil
}

type chatMessage struct {
	ImageContent *[]map[string]any `json:"-"`
	Role         model.Role        `json:"role"`
	Content      string            `json:"content,omitempty"`
	ToolCalls    *[]chatCall       `json:"tool_calls,omitempty"`
	Reasoning    *string           `json:"reasoning_content,omitempty"`
	ToolCallID   string            `json:"tool_call_id,omitempty"`
}

func (m chatMessage) MarshalJSON() ([]byte, error) {
	type wire chatMessage
	if m.ImageContent == nil {
		return json.Marshal(wire(m))
	}
	return json.Marshal(struct {
		wire
		Content []map[string]any `json:"content"`
	}{wire(m), *m.ImageContent})
}

type chatCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function callFunction `json:"function"`
}

type callFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type thinkingMode struct {
	Type string `json:"type"`
}

type chatRequest struct {
	Model               string         `json:"model"`
	Messages            []chatMessage  `json:"messages"`
	Tools               []chatTool     `json:"tools,omitempty"`
	MaxCompletionTokens int            `json:"max_completion_tokens,omitempty"`
	MaxTokens           int            `json:"max_tokens,omitempty"`
	ServiceTier         string         `json:"service_tier,omitempty"`
	ReasoningEffort     model.Thinking `json:"reasoning_effort,omitempty"`
	Thinking            *thinkingMode  `json:"thinking,omitempty"`
	Stream              bool           `json:"stream"`
	StreamOptions       *streamOptions `json:"stream_options,omitempty"`
}

func (c *Client) Stream(ctx context.Context, key string, request model.Request, onText func(string) error) (model.Result, error) {
	if request.Thinking != "" && !request.Thinking.Valid() {
		return model.Result{}, fmt.Errorf("%w: invalid thinking level", model.ErrProtocol)
	}
	payload := chatRequest{
		Model:  request.ModelID,
		Stream: true,
	}
	if !c.compat.OmitStreamUsage {
		payload.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	if c.deepSeek {
		payload.MaxTokens = request.OutputTokens
		payload.Thinking = &thinkingMode{Type: "disabled"}
		if request.Thinking.Enabled() {
			payload.Thinking.Type = "enabled"
			payload.ReasoningEffort = request.Thinking
		}
	} else {
		if c.compat.LegacyMaxTokens {
			payload.MaxTokens = request.OutputTokens
		} else {
			payload.MaxCompletionTokens = request.OutputTokens
		}
		payload.ReasoningEffort = request.Thinking
		if request.Thinking == model.ThinkingOff {
			payload.ReasoningEffort = "none"
		}
	}
	if request.Fast != nil {
		payload.ServiceTier = "default"
		if *request.Fast {
			payload.ServiceTier = "priority"
		}
	}
	var toolImages []map[string]any
	flushToolImages := func() {
		if len(toolImages) != 0 {
			parts := toolImages
			payload.Messages = append(payload.Messages, chatMessage{Role: model.User, ImageContent: &parts})
			toolImages = nil
		}
	}
	for _, message := range request.Messages {
		if message.Role == model.ToolResult {
			if message.Outcome == nil || message.Outcome.ID == "" {
				return model.Result{}, fmt.Errorf("%w: incomplete tool result", model.ErrProtocol)
			}
			outcome := message.Outcome
			content, err := outcome.WireText()
			if err != nil {
				return model.Result{}, fmt.Errorf("encode tool result: %w", err)
			}
			payload.Messages = append(payload.Messages, chatMessage{
				Role: "tool", ToolCallID: outcome.ID, Content: content,
			})
			if len(outcome.Images) != 0 {
				toolImages = append(toolImages, map[string]any{"type": "text", "text": "Images from tool result " + outcome.Name + " (" + outcome.ID + ")"})
				for _, image := range outcome.Images {
					if !image.Valid() {
						return model.Result{}, model.ErrProtocol
					}
					toolImages = append(toolImages, map[string]any{"type": "image_url", "image_url": map[string]string{"url": image.DataURL()}})
				}
			}
			continue
		}
		flushToolImages()
		var content strings.Builder
		var calls []chatCall
		var parts []map[string]any
		hasImage := false
		for _, block := range message.Blocks {
			if block.Call != nil {
				call := block.Call
				calls = append(calls, chatCall{
					ID: call.ID, Type: "function", Function: callFunction{Name: call.Name, Arguments: string(call.Arguments)},
				})
				continue
			}
			if block.Image != nil {
				if !block.Image.Valid() || message.Role != model.User {
					return model.Result{}, fmt.Errorf("%w: invalid image input", model.ErrProtocol)
				}
				hasImage = true
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": block.Image.DataURL()}})
			} else if block.Value != "" && message.Role == model.User {
				parts = append(parts, map[string]any{"type": "text", "text": block.Value})
			}
			content.WriteString(block.Value)
		}
		encoded := chatMessage{Role: message.Role, Content: content.String()}
		if hasImage {
			encoded.ImageContent = &parts
		}
		if c.deepSeek && request.Thinking.Enabled() && len(request.Tools) != 0 && message.Role == model.Assistant {
			encoded.Reasoning = &message.Reasoning
		}
		if len(calls) != 0 {
			encoded.ToolCalls = &calls
		}
		payload.Messages = append(payload.Messages, encoded)
	}
	flushToolImages()
	for _, tool := range request.Tools {
		encoded := chatTool{Type: "function"}
		encoded.Function.Name = tool.Name
		encoded.Function.Description = tool.Description
		encoded.Function.Parameters = tool.Parameters
		payload.Tools = append(payload.Tools, encoded)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return model.Result{}, fmt.Errorf("encode model request: %w", err)
	}
	headers := make(http.Header)
	if key != "" {
		headers.Set("Authorization", "Bearer "+key)
	}
	resp, err := streamhttp.Send(ctx, c.http, c.endpoint, headers, body)
	if err != nil {
		return model.Result{}, err
	}
	defer resp.Body.Close()
	var onReasoning func(string) error
	if c.deepSeek && request.Thinking.Enabled() {
		onReasoning = request.OnReasoning
	}
	result, err := decodeStream(resp.Body, onText, onReasoning)
	if !c.deepSeek || !request.Thinking.Enabled() {
		result.Message.Reasoning = ""
	}
	if ctx.Err() != nil {
		return model.Result{}, ctx.Err()
	}
	return result, err
}
