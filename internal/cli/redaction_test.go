package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
)

func TestStreamingRedactionAtEveryBoundary(t *testing.T) {
	secrets := []string{"private-fake-key", "private-fake-key-long", "中文密钥"}
	const input = "prefix private-fake-key-long / 中文密钥 / private-fake-key suffix"
	const want = "prefix [redacted] / [redacted] / [redacted] suffix"
	for split := 0; split <= len(input); split++ {
		r := streamRedactor{secrets: secrets}
		got := r.push(input[:split], false) + r.push(input[split:], false) + r.push("", true)
		if got != want {
			t.Fatalf("split %d: %q", split, got)
		}
	}
	r := streamRedactor{secrets: secrets}
	var got string
	for _, b := range []byte(input) {
		got += r.push(string([]byte{b}), false)
	}
	got += r.push("", true)
	if got != want {
		t.Fatalf("byte-sized chunks: %q", got)
	}
	// A partial match at EOF is ordinary text, and must not disappear.
	if got := r.push("private-fa", false) + r.push("", true); got != "private-fa" {
		t.Fatalf("EOF lost text: %q", got)
	}
}

func splitKeyReply(_ context.Context, _ model.Request, onText func(string) error) (model.Result, error) {
	for _, chunk := range []string{"prefix private-", "fake-", "key suffix"} {
		if err := onText(chunk); err != nil {
			return model.Result{}, err
		}
	}
	return model.Result{Stop: model.StopCompleted, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: "prefix private-fake-key suffix"}}}}, nil
}

func TestCredentialRedactionAcrossPublicOutputModes(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, mode := range []string{"print", "stream", "json", "interactive"} {
		t.Run(mode, func(t *testing.T) {
			var out, diag bytes.Buffer
			app := stage4App(t, modeClient(splitKeyReply), "hello\n/exit\n", &out, &diag)
			args := []string{"--agent-dir", t.TempDir(), "--no-session"}
			switch mode {
			case "interactive":
				args = append(args, "--mode", "interactive")
			case "json":
				args = append(args, "--mode", "json", "-p", "hello")
			default:
				args = append(args, "-p", "hello")
				if mode == "stream" {
					args = append(args, "--stream")
				}
			}
			if code := app.Run(t.Context(), args); code != 0 {
				t.Fatalf("exit=%d %s", code, diag.String())
			}
			if strings.Contains(out.String()+diag.String(), "private-fake-key") {
				t.Fatal("credential leaked")
			}
			if !strings.Contains(out.String(), "[redacted]") {
				t.Fatalf("missing redaction: %s", out.String())
			}
		})
	}
}

func TestReasoningRedactionAndCanceledStreamFlush(t *testing.T) {
	var text, reasoning strings.Builder
	client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		for _, s := range []string{"private-", "fake-key"} {
			if err := req.OnReasoning(s); err != nil {
				return model.Result{}, err
			}
		}
		if err := onText("visible private-fa"); err != nil {
			return model.Result{}, err
		}
		return model.Result{}, context.Canceled
	})
	_, err := (redactingClient{Client: client, secrets: []string{"private-fake-key"}}).Stream(t.Context(), "", model.Request{OnReasoning: func(s string) error { reasoning.WriteString(s); return nil }}, func(s string) error { text.WriteString(s); return nil })
	if !errors.Is(err, context.Canceled) || text.String() != "visible private-fa" || reasoning.String() != "[redacted]" {
		t.Fatalf("text=%q reasoning=%q error=%v", text.String(), reasoning.String(), err)
	}
}

func TestSDKObserverRedactsWithoutChangingExecutedArguments(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	calls := 0
	client := modeClient(func(_ context.Context, _ model.Request, onText func(string) error) (model.Result, error) {
		calls++
		if calls == 1 {
			return model.Result{Stop: model.StopTools, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &model.ToolCall{ID: "write-one", Name: "write", Arguments: json.RawMessage(`{"path":"fixture.txt","content":"private-fake-key"}`)}}}}}, nil
		}
		return splitKeyReply(context.Background(), model.Request{}, onText)
	})
	app := stage4App(t, client, "", &out, &diag)
	var observed strings.Builder
	embedded, err := OpenEmbedded(EmbedOptions{App: app, Workspace: t.TempDir(), AgentDir: t.TempDir(), NoSession: true, AllowWrite: true, Observe: func(e agent.Event) {
		if e.Type == agent.TextDelta {
			observed.WriteString(e.Text)
		}
		raw, _ := json.Marshal(e)
		if strings.Contains(string(raw), "private-fake-key") {
			t.Error("SDK observer leaked credential")
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer embedded.Close()
	result, err := embedded.Run(t.Context(), "hello", false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(embedded.r.workspace.CWD, "fixture.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "private-fake-key" {
		t.Fatal("output redaction changed tool execution")
	}
	if strings.Contains(result+observed.String(), "private-fake-key") || !strings.Contains(result, "[redacted]") {
		t.Fatal("SDK result or deltas leaked credential")
	}
}

func TestRPCResolvedCredentialRedaction(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	app := stage4App(t, modeClient(splitKeyReply), "", &out, &diag)
	app.Env = func(string) string { return "" }
	dir := t.TempDir()
	if err := config.SaveCredential(dir, "fake", "!printf private-fake-key"); err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, app, "--agent-dir", dir, "--no-session")
	p.write(1, "initialize", map[string]int{"protocol_version": 1})
	p.response(1)
	p.write(2, "prompt", map[string]string{"text": "hello"})
	p.response(2)
	var text strings.Builder
	for {
		frame := p.next()
		raw, _ := json.Marshal(frame)
		if strings.Contains(string(raw), "private-fake-key") {
			t.Fatal("RPC event leaked newly resolved credential")
		}
		if frame["method"] != "run/event" {
			continue
		}
		event := frame["params"].(map[string]any)["event"].(map[string]any)
		if event["type"] == string(agent.TextDelta) {
			if s, ok := event["text"].(string); ok {
				text.WriteString(s)
			}
		}
		if event["type"] == string(agent.RunFinished) {
			break
		}
	}
	if text.String() != "prefix [redacted] suffix" {
		t.Fatalf("RPC text=%q", text.String())
	}
	p.write(3, "shutdown", nil)
	p.response(3)
	if code := <-p.done; code != 0 {
		t.Fatalf("RPC exit=%d", code)
	}
}

func TestRedactionPreservesInternalReplayAndMasksAdjacentBlocks(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	calls := 0
	replay := json.RawMessage(`{"opaque":"private-fake-key"}`)
	client := modeClient(func(_ context.Context, req model.Request, _ func(string) error) (model.Result, error) {
		calls++
		if calls == 2 {
			found := false
			for _, m := range req.Messages {
				if m.Role == model.Assistant && len(m.Replay) == 1 && bytes.Equal(m.Replay[0], replay) {
					found = true
				}
			}
			if !found {
				t.Error("public event redaction discarded internal replay state")
			}
		}
		return model.Result{Stop: model.StopCompleted, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: "private-"}, {Value: "fake-key"}}, Replay: []json.RawMessage{replay}}}, nil
	})
	app := stage4App(t, client, "", &out, &diag)
	embedded, err := OpenEmbedded(EmbedOptions{App: app, Workspace: t.TempDir(), AgentDir: t.TempDir(), NoSession: true, Observe: func(e agent.Event) {
		if e.Message != nil && len(e.Message.Replay) != 0 {
			t.Error("opaque provider state exposed in public event")
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer embedded.Close()
	for range 2 {
		result, err := embedded.Run(t.Context(), "hello", false)
		if err != nil {
			t.Fatal(err)
		}
		if result != "[redacted]\n" {
			t.Fatalf("adjacent answer blocks leaked: %q", result)
		}
	}
}
