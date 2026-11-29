package chatcompletions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/cli"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
)

const deepSeekFinal = "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n"

func TestDeepSeekCLI(t *testing.T) {
	const key = "fake-deepseek-key"
	for _, modelID := range []string{"deepseek-flash", "deepseek-v4-pro"} {
		t.Run(modelID, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/chat/completions" || req.Header.Get("Authorization") != "Bearer "+key {
					t.Error("incorrect DeepSeek path or credential")
				}
				var payload chatRequest
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Errorf("decode DeepSeek request: %v", err)
				}
				if !payload.Stream || !payload.StreamOptions.IncludeUsage || payload.Model != modelID ||
					payload.MaxTokens != 393216 || payload.MaxCompletionTokens != 0 ||
					payload.Thinking == nil || payload.Thinking.Type != "disabled" {
					t.Errorf("unexpected DeepSeek request: %+v", payload)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, firstText+deepSeekFinal+done)
			}))
			defer server.Close()
			deepseek := DeepSeek(server.Client())
			client := deepseek.Client.(*Client)
			if client.endpoint != "https://api.deepseek.com/chat/completions" {
				t.Fatal("wrong production DeepSeek endpoint")
			}
			client.endpoint = server.URL + "/chat/completions"
			registry, err := model.NewRegistry(OpenAI(server.Client()), deepseek)
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			app := cli.App{Output: &stdout, Diagnostics: &stderr, Models: registry, DefaultModel: config.DefaultModel,
				Env: func(name string) string {
					switch name {
					case config.AgentDirEnv, "PIGO_STREAM", "PIGO_LOG_LEVEL", "PIGO_MAX_OUTPUT_TOKENS":
						return ""
					case config.ModelEnv:
						return "deepseek/" + modelID
					case "DEEPSEEK_API_KEY":
						return key
					default:
						t.Errorf("unexpected environment lookup: %s", name)
						return ""
					}
				},
			}
			code := app.Run(context.Background(), []string{"--agent-dir", t.TempDir(), "--no-session", "--stream", "-p", "test"})
			assertRun(t, code, 0, stdout.String(), "你好\n", stderr.String(), "")
		})
	}
}

func TestDeepSeekStream(t *testing.T) {
	result, err := decodeStream(strings.NewReader(firstText+deepSeekFinal+done), nil, nil)
	if err != nil || result.Usage == nil || *result.Usage != (model.Usage{InputTokens: 3, OutputTokens: 2, TotalTokens: 5}) {
		t.Fatalf("DeepSeek result = %+v, error = %v", result, err)
	}
	for _, usage := range []string{`"prompt_cache_hit_tokens":2`, `"prompt_tokens_details":{"cached_tokens":2}`} {
		body := strings.Replace(deepSeekFinal, `"total_tokens":5`, `"total_tokens":5,`+usage, 1)
		result, err := decodeStream(strings.NewReader(firstText+body+done), nil, nil)
		if err != nil || result.Usage == nil || !result.Usage.CacheReported || result.Usage.CacheReadTokens != 2 {
			t.Fatalf("cached usage = %+v, error = %v", result.Usage, err)
		}
	}
	for reason, want := range map[string]error{
		"aborted":                      model.ErrInterrupted,
		"insufficient_system_resource": model.ErrRemote,
	} {
		body := firstText + strings.Replace(deepSeekFinal, `"stop"`, `"`+reason+`"`, 1) + done
		if _, err := decodeStream(strings.NewReader(body), nil, nil); !errors.Is(err, want) {
			t.Errorf("finish reason %s: error = %v, want %v", reason, err, want)
		}
	}
}

func TestDeepSeekThinkingReplaysReasoningForToolCalls(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload chatRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Error(err)
			http.Error(w, "bad request", 400)
			return
		}
		if payload.Thinking == nil || payload.Thinking.Type != "enabled" || payload.ReasoningEffort != model.ThinkingHigh {
			t.Error("high thinking was not sent")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if len(payload.Messages) == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"provider thinking\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"r1\",\"type\":\"function\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n"+done)
			return
		}
		reasoning := payload.Messages[1].Reasoning
		if reasoning == nil || *reasoning != "provider thinking" || payload.Messages[2].ToolCallID != "r1" {
			t.Error("tool continuation lost provider reasoning or the tool result")
		}
		fmt.Fprint(w, firstText+deepSeekFinal+done)
	}))
	defer server.Close()

	client := NewClient(server.Client(), server.URL, true)
	req := model.Request{
		ModelID: "deepseek-flash", Thinking: model.ThinkingHigh,
		Messages: []model.Message{{Role: model.User, Blocks: []model.Block{{Value: "read the fixture"}}}},
		Tools:    []model.Tool{{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}},
	}
	var output, thinking strings.Builder
	req.OnReasoning = func(s string) error { thinking.WriteString(s); return nil }
	stream := func(s string) error { output.WriteString(s); return nil }
	result, err := client.Stream(t.Context(), "test-key", req, stream)
	if err != nil || result.Stop != model.StopTools || output.Len() != 0 || thinking.String() != "provider thinking" {
		t.Fatalf("thinking was not kept separate from answer text: stop=%q, err=%v", result.Stop, err)
	}
	req.Messages = append(req.Messages, result.Message, model.Message{Role: model.ToolResult,
		Outcome: &model.Outcome{ID: "r1", Name: "read", Status: model.ToolOK, Output: "found"}})
	result, err = client.Stream(t.Context(), "test-key", req, stream)
	if err != nil || result.Stop != model.StopCompleted || output.String() != "你好" {
		t.Fatalf("unexpected final answer: %q, stop=%q, err=%v", output.String(), result.Stop, err)
	}
}
