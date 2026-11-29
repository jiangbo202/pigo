package messages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

const start = `{"type":"message_start","message":{"role":"assistant","usage":{"input_tokens":10,"cache_read_input_tokens":2,"output_tokens":1}}}`
const blockStart = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_1","name":"read","input":{}}}`
const first = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`
const second = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"main.go\"}"}}`
const blockStop = `{"type":"content_block_stop","index":0}`
const trailer = `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":8}}`
const stop = `{"type":"message_stop"}`

func frames(events ...string) string {
	var data strings.Builder
	for _, e := range events {
		data.WriteString("event: message\ndata: " + e + "\n\n")
	}
	return data.String()
}

func TestMessagesToolRoundTrip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "test-key" || r.Header.Get("anthropic-version") != "2023-06-01" {
			t.Error("missing Messages authentication")
		}
		var body request
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.System != "system" || !body.Stream || body.MaxTokens != 100 || len(body.Tools) != 1 || !isObject(body.Tools[0].InputSchema) {
			t.Errorf("incorrect Messages payload: %+v", body)
		}
		if len(body.Messages) != 3 || body.Messages[2].Role != model.User || len(body.Messages[2].Content) != 2 ||
			body.Messages[2].Content[0].Type != "tool_result" || body.Messages[2].Content[0].ToolUseID != "previous_1" ||
			body.Messages[2].Content[1].Type != "text" {
			t.Errorf("incorrect projected history: %+v", body.Messages)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		wire := frames(start, blockStart, first, second, blockStop, trailer, stop)
		for i := range len(wire) {
			fmt.Fprint(w, wire[i:i+1])
			w.(http.Flusher).Flush()
		}
	}))
	defer server.Close()
	client := NewClient(server.Client(), server.URL)
	req := model.Request{ModelID: "fake", OutputTokens: 100,
		Tools: []model.Tool{{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}},
		Messages: []model.Message{
			{Role: model.System, Blocks: []model.Block{{Value: "system"}}},
			{Role: model.User, Blocks: []model.Block{{Value: "first"}}},
			{Role: model.Assistant, Blocks: []model.Block{{Call: &model.ToolCall{ID: "previous_1", Name: "read", Arguments: json.RawMessage(`{"path":"file"}`)}}}},
			{Role: model.ToolResult, Outcome: &model.Outcome{ID: "previous_1", Name: "read", Status: model.ToolOK, Output: "found"}},
			{Role: model.User, Blocks: []model.Block{{Value: "new prompt"}}},
		},
	}
	result, err := client.Stream(context.Background(), "test-key", req, nil)
	if err != nil || result.Stop != model.StopTools || len(result.Message.Blocks) != 1 || result.Usage == nil || result.Usage.TotalTokens != 20 || !result.Usage.CacheReported || result.Usage.CacheReadTokens != 2 {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
	call := result.Message.Blocks[0].Call
	if call == nil || call.ID != "call_1" || string(call.Arguments) != `{"path":"main.go"}` {
		t.Fatalf("wrong call: %+v", call)
	}
	req.Messages[2].Blocks[0].Call.Arguments = json.RawMessage(`"non-object Chat Completions arguments"`)
	if _, err := encode(req); !errors.Is(err, model.ErrProtocol) {
		t.Fatalf("expected incompatible history, got %v", err)
	}
}

func TestMessagesProtocolErrors(t *testing.T) {
	for _, test := range []struct {
		name, wire string
		want       error
	}{
		{"truncated", frames(start, blockStart, first), model.ErrInterrupted},
		{"malformed arguments", frames(start, blockStart, first, blockStop, trailer, stop), model.ErrProtocol},
		{"missing message delta", frames(start, stop), model.ErrProtocol},
		{"remote error", frames(start, `{"type":"error","error":{"message":"private"}}`), model.ErrRemote},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := decode(strings.NewReader(test.wire), nil)
			if !errors.Is(err, test.want) || strings.Contains(err.Error(), "private") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}
