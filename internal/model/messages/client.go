package messages

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/streamhttp"
)

const Protocol = "anthropic-messages"

type Client struct {
	http     *http.Client
	endpoint string
}

func NewClient(client *http.Client, endpoint string) *Client {
	return &Client{http: streamhttp.ClientWithoutRedirect(client), endpoint: endpoint}
}

func Anthropic(client *http.Client) model.Provider {
	longHaiku := model.Rates(.50, 2.50, .05, .625)
	return model.Provider{
		ID: "anthropic", Protocol: Protocol, Credential: "ANTHROPIC_API_KEY",
		Models: []model.Metadata{{ID: "claude-haiku-5-5", Pricing: &model.TokenPricing{Standard: model.Rates(.10, .50, .01, .125), LongInputThreshold: 100000, Long: &longHaiku}, ContextTokens: 1000000, MaxOutputTokens: 128000, SupportsTools: true, SupportsImages: true}},
		Client: NewClient(client, "https://api.anthropic.com/v1/messages"),
	}
}

func DeepSeek(client *http.Client) model.Provider {
	return model.Provider{
		ID: "deepseek-messages", Protocol: Protocol, Credential: "DEEPSEEK_API_KEY",
		Models: []model.Metadata{
			{ID: "deepseek-flash", Pricing: model.DeepSeekPricing("deepseek-flash"), ContextTokens: 1048576, MaxOutputTokens: 393216, SupportsTools: true, SupportsImages: true},
			{ID: "deepseek-v4-pro", Pricing: model.DeepSeekPricing("deepseek-v4-pro"), ContextTokens: 1048576, MaxOutputTokens: 393216, SupportsTools: true},
		},
		Client: NewClient(client, "https://api.deepseek.com/anthropic/v1/messages"),
	}
}

type block struct {
	Source    *imageSource    `json:"source,omitempty"`
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   any             `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

type message struct {
	Role    model.Role `json:"role"`
	Content []block    `json:"content"`
}

type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type request struct {
	Model     string            `json:"model"`
	System    string            `json:"system,omitempty"`
	Messages  []message         `json:"messages"`
	Tools     []tool            `json:"tools,omitempty"`
	MaxTokens int               `json:"max_tokens"`
	Stream    bool              `json:"stream"`
	Thinking  map[string]string `json:"thinking"`
}

func encode(r model.Request) (request, error) {
	payload := request{Model: r.ModelID, MaxTokens: r.OutputTokens, Stream: true, Thinking: map[string]string{"type": "disabled"}}
	var system []string
	var pending []string
	var errorImages []block
	push := func(role model.Role, content ...block) {
		if len(payload.Messages) > 0 && payload.Messages[len(payload.Messages)-1].Role == role {
			last := &payload.Messages[len(payload.Messages)-1]
			last.Content = append(last.Content, content...)
		} else {
			payload.Messages = append(payload.Messages, message{Role: role, Content: content})
		}
	}
	for _, msg := range r.Messages {
		if len(pending) != 0 && msg.Role != model.ToolResult {
			return request{}, fmt.Errorf("%w: Messages history has missing tool results", model.ErrProtocol)
		}
		switch msg.Role {
		case model.System:
			for _, item := range msg.Blocks {
				system = append(system, item.Value)
			}
		case model.Assistant, model.User:
			var content []block
			for _, item := range msg.Blocks {
				switch {
				case item.Call != nil:
					call := item.Call
					if msg.Role != model.Assistant || !isObject(call.Arguments) {
						return request{}, fmt.Errorf("%w: Messages tool history requires JSON object arguments", model.ErrProtocol)
					}
					pending = append(pending, call.ID)
					content = append(content, block{Type: "tool_use", ID: call.ID, Name: call.Name, Input: call.Arguments})
				case item.Image != nil:
					if msg.Role != model.User || !item.Image.Valid() {
						return request{}, fmt.Errorf("%w: invalid image input", model.ErrProtocol)
					}
					content = append(content, block{Type: "image", Source: &imageSource{Type: "base64", MediaType: item.Image.MediaType, Data: item.Image.Data}})
				case item.Value != "":
					content = append(content, block{Type: "text", Text: item.Value})
				}
			}
			if len(content) != 0 {
				push(msg.Role, content...)
			}
		case model.ToolResult:
			out := msg.Outcome
			if out == nil || len(pending) == 0 || pending[0] != out.ID {
				return request{}, fmt.Errorf("%w: Messages tool result does not match the assistant call", model.ErrProtocol)
			}
			text, err := out.WireText()
			if err != nil {
				return request{}, err
			}
			var result any = text
			if len(out.Images) != 0 {
				content := []block{{Type: "text", Text: text}}
				for _, image := range out.Images {
					if !image.Valid() {
						return request{}, model.ErrProtocol
					}
					content = append(content, block{Type: "image", Source: &imageSource{Type: "base64", MediaType: image.MediaType, Data: image.Data}})
				}
				if out.Status == model.ToolOK {
					result = content
				} else {
					// Anthropic only accepts text inside a failed tool result.
					caption := "Images from the error result of tool call " + out.ID + " (" + out.Name + "):"
					errorImages = append(errorImages, block{Type: "text", Text: caption})
					errorImages = append(errorImages, content[1:]...)
				}
			}
			push(model.User, block{Type: "tool_result", ToolUseID: out.ID, Content: result, IsError: out.Status != model.ToolOK})
			pending = pending[1:]
			if len(pending) == 0 && len(errorImages) != 0 {
				push(model.User, errorImages...)
				errorImages = nil
			}
		default:
			return request{}, fmt.Errorf("%w: unsupported Messages history role", model.ErrProtocol)
		}
	}
	if len(pending) != 0 {
		return request{}, fmt.Errorf("%w: Messages history has missing tool results", model.ErrProtocol)
	}
	if len(payload.Messages) == 0 || payload.Messages[0].Role != model.User {
		return request{}, fmt.Errorf("%w: Messages history must start with a user message", model.ErrProtocol)
	}
	payload.System = strings.Join(system, "\n\n")
	for _, entry := range r.Tools {
		payload.Tools = append(payload.Tools, tool{Name: entry.Name, Description: entry.Description, InputSchema: entry.Parameters})
	}
	return payload, nil
}

func isObject(raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) != 0 && raw[0] == '{' && json.Valid(raw)
}

func (c *Client) Stream(ctx context.Context, key string, req model.Request, onText func(string) error) (model.Result, error) {
	payload, err := encode(req)
	if err != nil {
		return model.Result{}, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return model.Result{}, err
	}
	headers := http.Header{"X-Api-Key": {key}, "Anthropic-Version": {"2023-06-01"}}
	res, err := streamhttp.Send(ctx, c.http, c.endpoint, headers, body)
	if err != nil {
		return model.Result{}, err
	}
	defer res.Body.Close()
	result, err := decode(res.Body, onText)
	if ctx.Err() != nil {
		return model.Result{}, ctx.Err()
	}
	return result, err
}
