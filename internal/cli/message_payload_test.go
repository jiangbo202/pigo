package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
	"github.com/jiangbo202/pigo/internal/tools"
)

func TestPromptCheckpointAndNativeToolPayload(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	dir := t.TempDir()
	var out, diag bytes.Buffer
	var firstPrompt string
	var screenshot bytes.Buffer
	if err := png.Encode(&screenshot, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		calls++
		prompt := req.Messages[0].Blocks[0].Value
		hasBash := slices.ContainsFunc(req.Tools, func(t model.Tool) bool { return t.Name == "bash" })
		switch calls {
		case 1:
			if !hasBash || !strings.Contains(prompt, "old instructions") {
				t.Fatal("incorrect first run configuration")
			}
			firstPrompt = prompt
			call := model.ToolCall{ID: "capture-1", Name: "capture", Arguments: json.RawMessage(`{}`)}
			return model.Result{Stop: model.StopTools, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}}}, nil
		case 2, 3:
			found := false
			for _, message := range req.Messages {
				if result := message.Outcome; result != nil && result.ID == "capture-1" {
					found = len(result.Images) == 1 && bytes.Equal(result.Images[0].Data, screenshot.Bytes())
				}
			}
			if !found {
				t.Fatal("image did not travel with its tool result")
			}
			if calls == 3 && (hasBash || !strings.Contains(prompt, "new instructions") || strings.Contains(prompt, "old instructions")) {
				t.Fatal("restored run did not use current configuration")
			}
		default:
			t.Fatalf("unexpected provider call %d", calls)
		}
		return textReply("done", onText)
	})
	app := stage4App(t, client, "", &out, &diag)
	var err error
	app.Models, err = model.NewRegistry(model.Provider{ID: "fake", Credential: "FAKE_KEY", Protocol: "test", Client: client,
		Models: []model.Metadata{{ID: "model", ContextTokens: 16384, MaxOutputTokens: 500, SupportsTools: true, SupportsImages: true}}})
	if err != nil {
		t.Fatal(err)
	}
	app.HostTools = []tools.ExtensionTool{{Name: "capture", Description: "Capture a screenshot", Permission: tools.Read,
		Run: func(context.Context, json.RawMessage) model.Outcome {
			return model.Outcome{Status: model.ToolOK, Output: "captured", Images: []model.Image{{MediaType: "image/png", Data: screenshot.Bytes()}},
				Details: json.RawMessage(`{"count":1,"token":"private-fake-key"}`)}
		}}}
	run := func(instructions string, args ...string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"appendInstructions":["`+instructions+`"]}`), 0600); err != nil {
			t.Fatal(err)
		}
		if code := app.Run(t.Context(), append([]string{"--agent-dir", dir, "--mode", "json", "-p", "capture"}, args...)); code != exitOK {
			t.Fatalf("exit=%d, stderr=%s", code, &diag)
		}
	}
	run("old instructions")
	var payload *jsonTool
	for _, event := range parseEvents(t, out.String()) {
		if event.Type == agent.ToolFinished {
			payload = event.Tool
		}
	}
	if payload == nil || payload.CallID != "capture-1" || len(payload.Images) != 1 || !strings.Contains(string(payload.Details), "[redacted]") {
		t.Fatalf("bad tool event: %+v", payload)
	}
	run("new instructions", "--continue", "--allow-bash=false")
	store := session.Store{Dir: filepath.Join(dir, "sessions")}
	items, _, err := store.List("")
	if err != nil || len(items) != 1 {
		t.Fatalf("session list: %+v, %v", items, err)
	}
	j, err := store.Open(items[0].Header.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if snapshot := j.LatestPromptSnapshot(); snapshot == nil || !strings.Contains(snapshot.Prompt, "new instructions") ||
		slices.ContainsFunc(snapshot.Tools, func(t model.Tool) bool { return t.Name == "bash" }) {
		t.Fatalf("missing current prompt checkpoint: %+v", snapshot)
	}
	for _, record := range j.ConversationRecords() {
		if record.Kind != session.End {
			continue
		}
		if err := j.Branch(record.ID); err != nil {
			t.Fatal(err)
		}
		break
	}
	snapshot := j.LatestPromptSnapshot()
	if snapshot == nil || snapshot.Prompt != firstPrompt || !slices.ContainsFunc(snapshot.Tools, func(t model.Tool) bool { return t.Name == "bash" }) {
		t.Fatal("branch lost its original prompt or tool configuration")
	}
	var html bytes.Buffer
	if err := j.ExportHTML(&html); err != nil || !strings.Contains(html.String(), "data:image/png;base64,") {
		t.Fatalf("tool image missing from HTML: %v", err)
	}
}

func TestRunRejectedBeforeProviderHasNoPromptCheckpoint(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	attempted := false
	client := modeClient(func(_ context.Context, _ model.Request, out func(string) error) (model.Result, error) {
		attempted = true
		return textReply("done", out)
	})
	var out, diag bytes.Buffer
	app := stage4App(t, client, "", &out, &diag)
	if code := app.Run(t.Context(), []string{"--agent-dir", dir, "-p", strings.Repeat("input ", 18000)}); code != exitRun || attempted {
		t.Fatalf("expected rejection before provider call, code=%d attempted=%t: %s", code, attempted, &diag)
	}
	store := session.Store{Dir: filepath.Join(dir, "sessions")}
	items, _, err := store.List("")
	if err != nil || len(items) != 1 {
		t.Fatalf("session list: %+v %v", items, err)
	}
	j, err := store.Open(items[0].Header.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if j.LatestPromptSnapshot() != nil {
		t.Fatal("request rejected during context preparation was recorded as a provider attempt")
	}
}
