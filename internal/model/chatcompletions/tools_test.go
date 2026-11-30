package chatcompletions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/cli"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
)

const wireTools = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Checking\"}}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"id\":\"call_B\",\"type\":\"function\",\"function\":{\"name\":\"read\",\"arguments\":\"{\\\"path\\\":\"}}]}}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_A\",\"type\":\"function\",\"function\":{\"name\":\"read\",\"arguments\":\"{\\\"path\\\":\"}}]}}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"function\":{\"arguments\":\"\\\"b.txt\\\"}\"}},{\"index\":0,\"function\":{\"arguments\":\"\\\"a.txt\\\"}\"}}]}}]}\n\n"

const wireToolFinish = "data: {\"choices\":[{\"index\":0,\"finish_reason\":\"tool_calls\"}]}\n\n"

func TestToolStreamRoundTrip(t *testing.T) {
	for _, provider := range []func(*http.Client) model.Provider{OpenAI, DeepSeek} {
		providerID := provider(&http.Client{}).ID
		t.Run(providerID, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for _, name := range []string{"a", "b"} {
				if err := os.WriteFile(name+".txt", []byte(name+" contents"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var payload chatRequest
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Errorf("decode request: %v", err)
				}
				if len(payload.Tools) != 2 {
					t.Errorf("default tool definitions = %+v", payload.Tools)
				} else {
					for i, name := range []string{"read", "bash"} {
						tool := payload.Tools[i]
						if tool.Type != "function" || tool.Function.Name != name || !json.Valid(tool.Function.Parameters) {
							t.Errorf("default tool %q = %+v", name, tool)
						}
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				switch requests.Add(1) {
				case 1:
					finish := wireToolFinish
					if providerID == "deepseek" {
						finish = strings.Replace(deepSeekFinal, `"stop"`, `"tool_calls"`, 1)
					}
					fmt.Fprint(w, wireTools+finish+done)
				case 2:
					if len(payload.Messages) != 5 {
						t.Errorf("second request history size = %d", len(payload.Messages))
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					assistant := payload.Messages[2]
					if assistant.Role != model.Assistant || assistant.Content != "Checking" || assistant.ToolCalls == nil || len(*assistant.ToolCalls) != 2 {
						t.Errorf("assistant history = %+v", assistant)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					for i, name := range []string{"a", "b"} {
						id := "call_" + strings.ToUpper(name)
						call := (*assistant.ToolCalls)[i]
						result := payload.Messages[3+i]
						var outcome model.Outcome
						err := json.Unmarshal([]byte(result.Content), &outcome)
						if call.ID != id || call.Function.Name != "read" || call.Function.Arguments != fmt.Sprintf(`{"path":"%s.txt"}`, name) ||
							result.Role != "tool" || result.ToolCallID != id || err != nil ||
							outcome.Status != model.ToolOK || outcome.Output != name+" contents" {
							t.Errorf("bad history at index %d: call = %+v, tool result = %+v", i, call, result)
						}
					}
					fmt.Fprint(w, firstText+stopChunk+done)
				default:
					t.Error("unexpected additional model call")
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()

			entry := provider(server.Client())
			entry.Client.(*Client).endpoint = server.URL
			registry, err := model.NewRegistry(entry)
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			app := cli.App{Output: &stdout, Diagnostics: &stderr, DefaultModel: entry.ID + "/" + entry.Models[0].ID,
				Models: registry, Env: func(name string) string {
					if name == entry.Credential {
						return testKey
					}
					if name != config.ModelEnv && name != config.AgentDirEnv && name != "PIGO_STREAM" && name != "PIGO_LOG_LEVEL" && name != "PIGO_MAX_OUTPUT_TOKENS" {
						t.Errorf("wrong credential environment lookup: %q", name)
					}
					return ""
				},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			assertRun(t, app.Run(ctx, []string{"--agent-dir", t.TempDir(), "--no-session", "-p", "read both files"}), 0, stdout.String(), "你好\n", stderr.String(), "")
			if requests.Load() != 2 {
				t.Errorf("model calls = %d, want 2", requests.Load())
			}
		})
	}
}

func TestRejectMalformedToolStreams(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want error
	}{
		{name: "disconnect", body: wireTools + wireToolFinish, want: model.ErrInterrupted},
		{name: "incomplete JSON", body: strings.Replace(wireTools, `a.txt\"}`, `a.txt\"`, 1) + wireToolFinish + done, want: model.ErrProtocol},
		{name: "duplicate ID", body: strings.Replace(wireTools, "call_B", "call_A", 1) + wireToolFinish + done, want: model.ErrProtocol},
		{name: "missing ID", body: strings.Replace(wireTools, "call_B", "", 1) + wireToolFinish + done, want: model.ErrProtocol},
		{name: "missing index", body: strings.ReplaceAll(wireTools, `"index":1`, `"index":2`) + wireToolFinish + done, want: model.ErrProtocol},
		{name: "mismatched finish", body: wireTools + stopChunk + done, want: model.ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if result, err := decodeStream(strings.NewReader(tc.body), nil, nil); !errors.Is(err, tc.want) || len(result.Message.Blocks) != 0 {
				t.Errorf("decode = %+v, err = %v; expected %v", result, err, tc.want)
			}
		})
	}
}
