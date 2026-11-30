package chatcompletions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/cli"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/streamhttp"
)

const (
	testKey   = "test-credential"
	firstText = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"你好\"}}]}\n\n"
	stopChunk = "data: {\"choices\":[{\"index\":0,\"finish_reason\":\"stop\"}]}\n\n"
	done      = "data: [DONE]\n\n"
)

func TestPrintOverHTTP(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		status     int
		body       string
		wantCode   int
		wantOutput string
		wantError  string
		attempts   int32
	}{
		{name: "print", body: firstText + stopChunk + done, wantOutput: "你好\n", attempts: 1},
		{name: "stream", args: []string{"--stream"}, body: firstText + stopChunk + done, wantOutput: "你好\n", attempts: 1},
		{name: "empty", body: stopChunk + done, wantCode: 1, wantError: "no text", attempts: 1},
		{name: "401", status: 401, body: testKey, wantCode: 1, wantError: "authentication", attempts: 1},
		{name: "429", status: 429, body: testKey, wantCode: 1, wantError: "rate limit", attempts: 4},
		{name: "quota", status: 429, body: `{"error":{"code":"insufficient_quota","message":"` + testKey + `"}}`, wantCode: 1, wantError: "quota exhausted", attempts: 1},
		{name: "503", status: 503, body: testKey, wantCode: 1, wantError: "HTTP 503", attempts: 4},
		{name: "454", status: 454, body: testKey, wantCode: 1, wantError: "HTTP 454", attempts: 1},
		{name: "disconnect in print", body: firstText, wantCode: 1, wantError: "ended before completion", attempts: 1},
		{name: "disconnect in stream", args: []string{"--stream"}, body: firstText, wantCode: 1, wantOutput: "你好\n", wantError: "ended before completion", attempts: 1},
		{name: "malformed", body: "data: {\n\n" + done, wantCode: 1, wantError: "malformed JSON", attempts: 1},
		{name: "missing finish", body: firstText + done, wantCode: 1, wantError: "missing finish reason", attempts: 1},
		{name: "unfinished event", body: firstText + stopChunk + "data: [DONE]\n", wantCode: 1, wantError: "ended before completion", attempts: 1},
		{name: "oversized event", body: "data: " + strings.Repeat("x", streamhttp.MaxEventBytes) + "\n\n", wantCode: 1, wantError: "too large", attempts: 1},
		{name: "oversized multiline event", body: "data: " + strings.Repeat("x", streamhttp.MaxEventBytes/2) + "\ndata: " + strings.Repeat("x", streamhttp.MaxEventBytes/2) + "\n\n", wantCode: 1, wantError: "too large", attempts: 1},
		{name: "length cutoff", body: firstText + strings.Replace(stopChunk, ":\"stop\"", ":\"length\"", 1) + done, wantCode: 1, wantError: "output limit", attempts: 1},
		{name: "remote stream error", body: "data: {\"error\":{\"message\":\"" + testKey + "\"}}\n\n", wantCode: 1, wantError: "stream reported an error", attempts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				attempts.Add(1)
				if req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer "+testKey {
					t.Error("unexpected HTTP method or authentication header")
				}
				var payload chatRequest
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Errorf("decode request: %v", err)
				}
				if payload.Model != "gpt-4.1-mini" || !payload.Stream || !payload.StreamOptions.IncludeUsage ||
					payload.MaxCompletionTokens != 32768 || payload.MaxTokens != 0 || payload.Thinking != nil {
					t.Errorf("unexpected request options: %+v", payload)
				}
				if len(payload.Messages) != 2 || payload.Messages[0].Role != model.System ||
					!strings.Contains(payload.Messages[0].Content, "You are Pigo") ||
					!strings.Contains(payload.Messages[0].Content, "Working directory: ") ||
					payload.Messages[1] != (chatMessage{Role: model.User, Content: "解释 Go context"}) {
					t.Errorf("unexpected messages: %+v", payload.Messages)
				}
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			app, transport := newTestApp(t, server, &stdout, &stderr, func(key string) string {
				if key == "OPENAI_API_KEY" {
					return testKey
				}
				return ""
			})
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"retry":{"baseDelayMs":0}}`), 0600); err != nil {
				t.Fatal(err)
			}
			code := app.Run(t.Context(), append([]string{"--agent-dir", dir, "--no-session", "-p", "解释 Go context"}, tc.args...))
			assertRun(t, code, tc.wantCode, stdout.String(), tc.wantOutput, stderr.String(), tc.wantError)
			if attempts.Load() != tc.attempts || transport.closed.Load() != tc.attempts {
				t.Errorf("attempts = %d, bodies closed = %d, want %d each", attempts.Load(), transport.closed.Load(), tc.attempts)
			}
		})
	}
}

func TestSelection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		env       string
		key       string
		args      []string
		wantError string
	}{
		{name: "missing key", wantError: "set OPENAI_API_KEY"},
		{name: "unknown model", key: testKey, args: []string{"--model", "openai/unknown"}, wantError: "unknown model"},
		{name: "environment", env: "invalid/model", key: testKey, wantError: "unknown provider"},
		{name: "CLI overrides environment", env: "invalid/model", args: []string{"--model", config.DefaultModel}, wantError: "set OPENAI_API_KEY"},
		{name: "invalid explicit model", env: config.DefaultModel, args: []string{"--model="}, wantError: "provider/model-id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Error("configuration error should prevent an HTTP request")
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer server.Close()
			app, _ := newTestApp(t, server, &stdout, &stderr, func(key string) string {
				switch key {
				case config.ModelEnv:
					return tc.env
				case "OPENAI_API_KEY":
					return tc.key
				default:
					return ""
				}
			})
			code := app.Run(context.Background(), append([]string{"--no-session", "-p", "test"}, tc.args...))
			assertRun(t, code, 2, stdout.String(), "", stderr.String(), tc.wantError)
		})
	}
}

func TestFragmentedStreamAndUsage(t *testing.T) {
	events := "\xef\xbb\xbfdata: {\"choices\":[\rdata: {\"index\":0,\"delta\":{\"content\":\"你好\"}}]}\r\r" +
		": heartbeat\r\n\r\n" +
		stopChunk + "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n" + done
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range len(events) {
			fmt.Fprint(w, events[i:i+1])
			w.(http.Flusher).Flush()
		}
	}))
	defer server.Close()

	var text bytes.Buffer
	client := &Client{http: server.Client(), endpoint: server.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := client.Stream(ctx, testKey, model.Request{ModelID: "gpt-4.1-mini"}, func(value string) error {
		_, err := text.WriteString(value)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Usage == nil || *result.Usage != (model.Usage{InputTokens: 3, OutputTokens: 2, TotalTokens: 5}) {
		t.Errorf("usage = %+v", result.Usage)
	}
	if text.String() != "你好" || result.Stop != model.StopCompleted ||
		result.Message.Role != model.Assistant || len(result.Message.Blocks) != 1 || result.Message.Blocks[0].Value != text.String() {
		t.Errorf("result = %+v, text = %q", result, text.String())
	}
}

func TestCancellationDuringStream(t *testing.T) {
	disconnected := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, firstText)
		w.(http.Flusher).Flush()
		<-req.Context().Done()
		close(disconnected)
	}))
	defer server.Close()

	stdout := &signalingWriter{firstWrite: make(chan struct{})}
	var stderr bytes.Buffer
	app, transport := newTestApp(t, server, stdout, &stderr, func(name string) string {
		if name == "OPENAI_API_KEY" {
			return testKey
		}
		return ""
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	exited := make(chan int, 1)
	go func() {
		exited <- app.Run(ctx, []string{"--no-session", "-p", "test", "--stream", "--model", config.DefaultModel})
	}()
	select {
	case <-stdout.firstWrite:
		cancel()
	case <-ctx.Done():
		t.Fatal("stream did not start")
	}
	select {
	case code := <-exited:
		assertRun(t, code, 130, stdout.buffer.String(), "你好\n", stderr.String(), "request canceled")
	case <-time.After(time.Second):
		t.Fatal("CLI did not return after cancellation")
	}
	select {
	case <-disconnected:
	case <-time.After(time.Second):
		t.Fatal("server did not observe cancellation")
	}
	if transport.closed.Load() != 1 {
		t.Errorf("closed %d response bodies, want 1", transport.closed.Load())
	}
}

type signalingWriter struct {
	buffer     bytes.Buffer
	firstWrite chan struct{}
}

func (w *signalingWriter) Write(p []byte) (int, error) {
	if w.buffer.Len() == 0 {
		close(w.firstWrite)
	}
	return w.buffer.Write(p)
}

func TestRetryAfter(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, firstText+stopChunk+done)
	}))
	defer server.Close()
	client := &Client{http: server.Client(), endpoint: server.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := client.Stream(ctx, testKey, model.Request{}, nil); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < time.Second || attempts.Load() != 2 {
		t.Errorf("retry elapsed %s with %d attempts", time.Since(start), attempts.Load())
	}
}

func TestDeadlineDuringRetry(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	app, transport := newTestApp(t, server, &stdout, &stderr, func(key string) string {
		if key == "OPENAI_API_KEY" {
			return testKey
		}
		return ""
	})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	code := app.Run(ctx, []string{"--no-session", "-p", "test"})
	assertRun(t, code, 1, stdout.String(), "", stderr.String(), "model request timed out")
	if attempts.Load() != 1 || transport.closed.Load() != 1 {
		t.Errorf("attempts = %d, bodies closed = %d, want 1 each", attempts.Load(), transport.closed.Load())
	}
}

func TestCLIModelRetriesIdleAndTransientFailures(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, err := io.Copy(io.Discard, req.Body); err != nil {
			return
		}
		switch attempts.Add(1) {
		case 1:
			<-req.Context().Done()
			return
		case 2:
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			<-req.Context().Done()
			return
		case 3:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case 4:
		default:
			t.Error("retry budget was exceeded")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []string{firstText, stopChunk, done} {
			select {
			case <-time.After(120 * time.Millisecond):
			case <-req.Context().Done():
				return
			}
			fmt.Fprint(w, chunk)
			w.(http.Flusher).Flush()
		}
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	app, _ := newTestApp(t, server, &out, &diag, func(key string) string {
		if key == "OPENAI_API_KEY" {
			return testKey
		}
		return ""
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"httpIdleTimeoutMs":250,"retry":{"baseDelayMs":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	code := app.Run(ctx, []string{"--agent-dir", dir, "--no-session", "-p", "test"})
	if code != 0 || out.String() != "你好\n" || attempts.Load() != 4 || !strings.Contains(diag.String(), "retrying model request (3/3) in 4ms") {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q, attempts = %d", code, out.String(), diag.String(), attempts.Load())
	}
}

func FuzzDecodeStream(f *testing.F) {
	f.Add(firstText + stopChunk + done)
	f.Add(wireTools + wireToolFinish + done)
	f.Add(firstText)
	f.Add("data: {\rdata: }\r\r")
	f.Fuzz(func(t *testing.T, input string) {
		var text strings.Builder
		result, err := decodeStream(strings.NewReader(input), func(value string) error {
			text.WriteString(value)
			return nil
		}, nil)
		if text.Len() > maxOutputBytes {
			t.Fatal("stream exceeded output budget")
		}
		if err != nil {
			return
		}
		var combined strings.Builder
		calls := 0
		for _, block := range result.Message.Blocks {
			if block.Call == nil {
				combined.WriteString(block.Value)
			} else {
				calls++
				if !json.Valid(block.Call.Arguments) {
					t.Fatal("invalid arguments in a completed stream")
				}
			}
		}
		if combined.String() != text.String() || (calls > 0) != (result.Stop == model.StopTools) {
			t.Fatal("successful stream did not produce a matching final message")
		}
	})
}

func TestOpenAISmoke(t *testing.T) {
	testProviderSmoke(t, "PIGO_SMOKE_OPENAI", OpenAI(&http.Client{}))
}

func TestDeepSeekSmoke(t *testing.T) {
	testProviderSmoke(t, "PIGO_SMOKE_DEEPSEEK", DeepSeek(&http.Client{}))
}

func testProviderSmoke(t *testing.T, optIn string, provider model.Provider) {
	t.Helper()
	if os.Getenv(optIn) != "1" {
		t.Skipf("set %s=1 to run a real %s request", optIn, provider.ID)
	}
	key := strings.TrimSpace(os.Getenv(provider.Credential))
	if key == "" {
		t.Fatalf("set %s before running the smoke test", provider.Credential)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	request := model.Request{
		ModelID: provider.Models[0].ID, OutputTokens: 128,
		Messages: []model.Message{{Role: model.User, Blocks: []model.Block{{Value: "Explain Go context in one short sentence."}}}},
	}
	var increments int
	start := time.Now()
	result, err := provider.Client.Stream(ctx, key, request, func(string) error {
		increments++
		return nil
	})
	if err != nil {
		t.Fatal(strings.ReplaceAll(err.Error(), key, "[redacted]"))
	}
	if increments == 0 || result.Usage == nil || result.Stop != model.StopCompleted {
		t.Fatal("missing response text, successful stop, or usage")
	}
	t.Logf("elapsed %s, text increments %d, usage %+v", time.Since(start), increments, *result.Usage)
}

func assertRun(t *testing.T, code, wantCode int, output, wantOutput, diagnostic, wantError string) {
	t.Helper()
	if code != wantCode || output != wantOutput ||
		(wantError == "" && diagnostic != "") || (wantError != "" && !strings.Contains(diagnostic, wantError)) {
		t.Errorf("exit = %d, stdout = %q, stderr = %q; want exit = %d, stdout = %q, diagnostic = %q",
			code, output, diagnostic, wantCode, wantOutput, wantError)
	}
	if strings.Contains(diagnostic, testKey) {
		t.Error("credential leaked in diagnostic")
	}
}

func newTestApp(t *testing.T, server *httptest.Server, out, diag io.Writer, env func(string) string) (cli.App, *countingTransport) {
	t.Helper()
	httpClient := server.Client()
	transport := &countingTransport{base: httpClient.Transport}
	httpClient.Transport = transport
	provider := OpenAI(httpClient)
	provider.Client.(*Client).endpoint = server.URL
	registry, err := model.NewRegistry(provider)
	if err != nil {
		t.Fatal(err)
	}
	agentDir := t.TempDir()
	return cli.App{Output: out, Diagnostics: diag, Env: func(name string) string {
		if name == config.AgentDirEnv {
			return agentDir
		}
		return env(name)
	}, Models: registry, DefaultModel: config.DefaultModel}, transport
}

type countingTransport struct {
	base   http.RoundTripper
	closed atomic.Int32
}

func (t *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err == nil {
		resp.Body = countedBody{ReadCloser: resp.Body, count: &t.closed}
	}
	return resp, err
}

type countedBody struct {
	io.ReadCloser
	count *atomic.Int32
}

func (b countedBody) Close() error {
	b.count.Add(1)
	return b.ReadCloser.Close()
}
