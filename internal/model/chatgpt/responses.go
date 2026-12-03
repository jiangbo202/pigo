package chatgpt

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/streamhttp"
)

const Provider = "chatgpt"
const Protocol = "chatgpt-responses"
const toolNamespace = "pigo"

type Model struct {
	Slug            string         `json:"slug"`
	DisplayName     string         `json:"display_name"`
	Visibility      string         `json:"visibility"`
	InputModalities []string       `json:"input_modalities,omitempty"`
	Context         int            `json:"context_window"`
	Output          int            `json:"max_output_tokens"`
	DefaultEffort   model.Thinking `json:"default_reasoning_level"`
	Efforts         []struct {
		Effort model.Thinking `json:"effort"`
	} `json:"supported_reasoning_levels,omitempty"`
}

func (c *Client) Models(ctx context.Context, access string) ([]Model, error) {
	var catalog struct {
		Models []Model `json:"models"`
	}
	if err := c.request(ctx, c.apiURL+"/models", access, nil, &catalog); err != nil {
		return nil, fmt.Errorf("ChatGPT model catalog: %w", err)
	}
	seen := make(map[string]bool)
	return slices.DeleteFunc(catalog.Models, func(m Model) bool {
		if m.Visibility != "list" || !validIdentifier(m.Slug) || seen[m.Slug] {
			return true
		}
		seen[m.Slug] = true
		return false
	}), nil
}

func (m Model) Metadata() model.Metadata {
	window, output := m.Context, m.Output
	if window <= 0 {
		window = 128_000
	}
	if output <= 0 || output > window {
		output = min(16_384, window)
	}
	var controls model.Capabilities
	for _, level := range m.Efforts {
		if level.Effort.Valid() && !slices.Contains(controls.ThinkingLevels, level.Effort) {
			controls.ThinkingLevels = append(controls.ThinkingLevels, level.Effort)
		}
	}
	if slices.Contains(controls.ThinkingLevels, m.DefaultEffort) {
		controls.DefaultThinking = m.DefaultEffort
	}
	return model.Metadata{ID: m.Slug, ContextTokens: window, MaxOutputTokens: output, SupportsTools: true, SupportsImages: slices.Contains(m.InputModalities, "image"), Capabilities: &controls}
}

func (c *Client) Stream(ctx context.Context, token string, request model.Request, onText func(string) error) (model.Result, error) {
	replayKey := sha256.Sum256([]byte(token + "\x00" + request.ModelID))
	body, err := encodeRequest(request, replayKey)
	if err != nil {
		return model.Result{}, err
	}
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer "+token)
	response, err := streamhttp.Send(ctx, c.http, c.apiURL+"/responses", headers, body)
	if err != nil {
		return model.Result{}, err
	}
	defer response.Body.Close()
	// A completed Responses event repeats the full output in one SSE frame.
	result, err := decodeResponse(ctx, streamhttp.NewReaderWithLimit(response.Body, 2<<20), onText, request.OnReasoning)
	result.Message.ReplayKey = replayKey
	return result, err
}

type inputItem struct {
	Type      string     `json:"type"`
	Role      model.Role `json:"role,omitempty"`
	Content   string     `json:"content,omitempty"`
	Namespace string     `json:"namespace,omitempty"`
	CallID    string     `json:"call_id,omitempty"`
	Name      string     `json:"name,omitempty"`
	Arguments string     `json:"arguments,omitempty"`
	Output    any        `json:"output,omitempty"`
}

func encodeRequest(request model.Request, replayKey [32]byte) ([]byte, error) {
	input := make([]any, 0, len(request.Messages))
	tools := make([]map[string]any, 0, len(request.Tools))
	for _, tool := range request.Tools {
		tools = append(tools, map[string]any{"type": "function", "name": tool.Name,
			"description": tool.Description, "parameters": tool.Parameters, "strict": false})
	}
	for _, message := range request.Messages {
		if message.Role == model.ToolResult {
			if message.Outcome == nil || message.Outcome.ID == "" {
				return nil, model.ErrProtocol
			}
			outcome := message.Outcome
			text, err := outcome.WireText()
			if err != nil {
				return nil, err
			}
			var output any = text
			if len(outcome.Images) != 0 {
				parts := []map[string]string{{"type": "input_text", "text": text}}
				for _, image := range outcome.Images {
					if !image.Valid() {
						return nil, model.ErrProtocol
					}
					parts = append(parts, map[string]string{"type": "input_image", "image_url": image.DataURL(), "detail": "auto"})
				}
				output = parts
			}
			input = append(input, inputItem{Type: "function_call_output", CallID: outcome.ID, Output: output})
			continue
		}
		if message.Role == model.Assistant && message.ReplayKey == replayKey {
			for _, item := range message.Replay {
				input = append(input, item)
			}
		}
		role := message.Role
		if role == model.System {
			role = "developer"
		}
		if role == model.User {
			var parts []map[string]string
			hasImage := false
			for _, block := range message.Blocks {
				if block.Image != nil {
					if !block.Image.Valid() {
						return nil, model.ErrProtocol
					}
					hasImage = true
					parts = append(parts, map[string]string{"type": "input_image", "image_url": block.Image.DataURL(), "detail": "auto"})
				} else if block.Value != "" {
					parts = append(parts, map[string]string{"type": "input_text", "text": block.Value})
				}
			}
			if hasImage {
				input = append(input, map[string]any{"type": "message", "role": role, "content": parts})
				continue
			}
		}
		for _, block := range message.Blocks {
			if block.Call != nil {
				input = append(input, inputItem{Type: "function_call", Namespace: toolNamespace, CallID: block.Call.ID,
					Name: block.Call.Name, Arguments: string(block.Call.Arguments)})
			} else if block.Value != "" {
				input = append(input, inputItem{Type: "message", Role: role, Content: block.Value})
			}
		}
	}
	payload := map[string]any{"model": request.ModelID, "input": input, "store": false, "stream": true, "include": []string{"reasoning.encrypted_content"}}
	if len(tools) > 0 {
		payload["tools"] = []any{map[string]any{"type": "namespace", "name": toolNamespace, "description": "Pigo workspace tools", "tools": tools}}
	}
	if request.Thinking.Enabled() {
		payload["reasoning"] = map[string]string{"effort": string(request.Thinking), "summary": "auto"}
	} else if request.Thinking == model.ThinkingOff {
		payload["reasoning"] = map[string]string{"effort": "none"}
	}
	return json.Marshal(payload)
}

type responseEvent struct {
	Type     string         `json:"type"`
	Delta    string         `json:"delta"`
	Code     string         `json:"code"`
	Message  string         `json:"message"`
	Response *responseFinal `json:"response"`
}

type responseFinal struct {
	Output []struct {
		Type      string            `json:"type"`
		CallID    string            `json:"call_id"`
		Name      string            `json:"name"`
		Arguments string            `json:"arguments"`
		ID        string            `json:"id"`
		Encrypted string            `json:"encrypted_content"`
		Summary   []json.RawMessage `json:"summary"`
		Content   []struct {
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
		} `json:"content"`
	} `json:"output"`
	Usage *struct {
		model.Usage
		Details *struct {
			Cached int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Incomplete struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}

func decodeResponse(ctx context.Context, stream *streamhttp.Reader, onText, onReasoning func(string) error) (model.Result, error) {
	var reasoning strings.Builder
	var delivered int
	for {
		raw, err := stream.Next()
		if ctx.Err() != nil {
			return model.Result{}, ctx.Err()
		}
		if err != nil {
			return model.Result{}, err
		}
		var event responseEvent
		if json.Unmarshal(raw, &event) != nil || event.Type == "" {
			return model.Result{}, model.ErrProtocol
		}
		switch event.Type {
		case "response.output_text.delta", "response.refusal.delta":
			delivered += len(event.Delta)
			if delivered > 1<<20 {
				return model.Result{}, model.ErrOutputLimit
			}
			if onText != nil && event.Delta != "" {
				if err := onText(event.Delta); err != nil {
					return model.Result{}, err
				}
			}
		case "response.reasoning_summary_text.delta":
			if reasoning.Len()+len(event.Delta) > 1<<20 {
				return model.Result{}, model.ErrOutputLimit
			}
			reasoning.WriteString(event.Delta)
			if onReasoning != nil && event.Delta != "" {
				if err := onReasoning(event.Delta); err != nil {
					return model.Result{}, err
				}
			}
		case "response.completed":
			return collectResponse(event.Response, reasoning.String(), delivered > 0, onText)
		case "response.incomplete":
			if event.Response != nil && event.Response.Incomplete.Reason == "content_filter" {
				return model.Result{}, model.ErrFiltered
			}
			if event.Response != nil && event.Response.Incomplete.Reason == "max_output_tokens" {
				return model.Result{}, model.ErrOutputLimit
			}
			return model.Result{}, model.ErrInterrupted
		case "error":
			return model.Result{}, responseError(event.Code, event.Message)
		case "response.failed":
			if event.Response == nil {
				return model.Result{}, model.ErrRemote
			}
			return model.Result{}, responseError(event.Response.Error.Code, event.Response.Error.Message)
		}
	}
}

func responseError(code, message string) error {
	if err := streamhttp.ClassifyProviderError(code, message); err != nil {
		return err
	}
	switch code {
	case "invalid_api_key", "invalid_token":
		return model.ErrAuthentication
	default:
		return model.ErrRemote
	}
}

func collectResponse(response *responseFinal, reasoning string, streamed bool, onText func(string) error) (model.Result, error) {
	if response == nil {
		return model.Result{}, model.ErrProtocol
	}
	result := model.Result{Message: model.Message{Role: model.Assistant, Reasoning: reasoning}, Stop: model.StopCompleted}
	for _, item := range response.Output {
		switch item.Type {
		case "reasoning":
			if item.ID == "" || item.Encrypted == "" {
				continue
			}
			summary := item.Summary
			if summary == nil {
				summary = []json.RawMessage{}
			}
			encoded, err := json.Marshal(map[string]any{"type": "reasoning", "id": item.ID,
				"encrypted_content": item.Encrypted, "summary": summary})
			if err != nil {
				return model.Result{}, model.ErrProtocol
			}
			result.Message.Replay = append(result.Message.Replay, encoded)
		case "message":
			for _, part := range item.Content {
				value := part.Text + part.Refusal
				result.Message.Blocks = append(result.Message.Blocks, model.Block{Value: value})
				if !streamed && onText != nil && value != "" {
					if err := onText(value); err != nil {
						return model.Result{}, err
					}
				}
			}
		case "function_call":
			result.Message.Blocks = append(result.Message.Blocks, model.Block{Call: &model.ToolCall{
				ID: item.CallID, Name: item.Name, Arguments: json.RawMessage(item.Arguments),
			}})
			result.Stop = model.StopTools
		}
	}
	if usage := response.Usage; usage != nil {
		result.Usage = &usage.Usage
		if usage.Details != nil {
			result.Usage.CacheReadTokens = usage.Details.Cached
			result.Usage.CacheReported = true
		}
	}
	return result, nil
}
