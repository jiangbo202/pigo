package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestCobraSubcommandsAndCompatibility(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	var lastPrompt string
	client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		lastPrompt = req.Messages[len(req.Messages)-1].Blocks[0].Value
		return textReply("done", onText)
	})
	app := stage4App(t, client, "", &out, &diag)
	dir := t.TempDir()
	run := func(args ...string) (string, string) {
		t.Helper()
		out.Reset()
		diag.Reset()
		if code := app.Run(t.Context(), args); code != exitOK {
			t.Fatalf("%q exit=%d stderr=%q", args, code, diag.String())
		}
		return out.String(), diag.String()
	}
	legacy, _ := run("--agent-dir", dir, "--list-models")
	modern, _ := run("model", "list", "--agent-dir", dir)
	if legacy != modern || !strings.Contains(modern, "fake/model") {
		t.Fatalf("catalog differs: %q vs %q", legacy, modern)
	}
	_, stderr := run("-agent-dir", dir, "--p", "session")
	if lastPrompt != "session" {
		t.Fatalf("prompt confused with a subcommand: %q", lastPrompt)
	}
	id := strings.TrimSpace(strings.TrimPrefix(stderr, "pigo: session "))
	text, _ := run("--agent-dir", dir, "session", "resume", id, "-p", "-version")
	if text != "done\n" || lastPrompt != "-version" {
		t.Fatalf("dash-prefixed prompt was changed: output=%q prompt=%q", text, lastPrompt)
	}
	sessions, _ := run("session", "list", "--agent-dir", dir)
	if !strings.Contains(sessions, id) {
		t.Fatalf("saved session missing from %q", sessions)
	}
	help, _ := run("help", "session", "resume")
	if !strings.Contains(help, "pigo session resume ID") || !strings.Contains(help, "--allow-other-workspace") {
		t.Fatalf("contextual help missing: %q", help)
	}
	zsh, _ := run("completion", "zsh")
	if !strings.Contains(zsh, "#compdef pigo") {
		t.Fatal("no zsh completion script")
	}

	content := `{"providers":[{"id":"custom","protocol":"openai-chat-completions","endpoint":"http://127.0.0.1:8080","credentialEnv":"DONT_READ_THIS_KEY","models":[{"id":"choice","contextTokens":8192,"maxOutputTokens":512}]}]}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	completion, _ := run("__complete", "--agent-dir", dir, "--model", "custom/")
	if !strings.Contains(completion, "custom/choice") || strings.Contains(completion, "DONT_READ_THIS_KEY") {
		t.Fatalf("model completion = %q", completion)
	}
}

func TestModelSetUpdatesOneModelAndRollsBackInvalidChanges(t *testing.T) {
	var out, diag bytes.Buffer
	var request model.Request
	client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		request = req
		return textReply("done", onText)
	})
	app := stage4App(t, client, "", &out, &diag)
	registry, err := model.NewRegistry(model.Provider{
		ID: "fake", Protocol: "openai-chat-completions", Credential: "FAKE_KEY", Client: client,
		Models: []model.Metadata{
			{ID: "model", ContextTokens: 8192, MaxOutputTokens: 512},
			{ID: "other", ContextTokens: 8192, MaxOutputTokens: 512},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	app.Models = registry
	dir := t.TempDir()
	run := func(exit int, args ...string) string {
		t.Helper()
		out.Reset()
		diag.Reset()
		args = append([]string{"--agent-dir", dir}, args...)
		if code := app.Run(t.Context(), args); code != exit {
			t.Fatalf("%q exit=%d stderr=%q", args, code, diag.String())
		}
		return out.String()
	}
	run(exitOK, "model", "set", "fake/model", "--thinking-levels", "off,high", "--default-thinking", "high")
	run(exitOK, "model", "set", "fake/model", "--fast")
	run(exitUsage, "model", "set", "fake/model", "--default-thinking", "low")
	if got := run(exitOK, "model", "show", "fake/model"); !strings.Contains(got, "Default thinking: high") || !strings.Contains(got, "Fast mode available: on") {
		t.Fatalf("unexpected saved model configuration: %q", got)
	}
	run(exitOK, "--fast", "--no-session", "-p", "updated")
	if request.Thinking != model.ThinkingHigh || request.Fast == nil || !*request.Fast {
		t.Fatalf("override was not applied to the prompt: %+v", request)
	}
	if got := run(exitOK, "model", "show", "fake/other"); !strings.Contains(got, "Thinking levels: (none)") || !strings.Contains(got, "Fast mode available: off") {
		t.Fatalf("override affected another model: %q", got)
	}
	run(exitOK, "model", "set", "fake/model", "--reset")
	if got := run(exitOK, "model", "show", "fake/model"); !strings.Contains(got, "Thinking levels: (none)") || !strings.Contains(got, "Fast mode available: off") {
		t.Fatalf("reset failed: %q", got)
	}
}

func TestProjectPackageScopeRequiresTrustAndOverridesUserPackage(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	app := stage4App(t, nil, "", &out, &diag)
	agent, pkg := t.TempDir(), t.TempDir()
	const theme = `{"prompt":"cyan","status":"green"}`
	if err := os.Mkdir(filepath.Join(pkg, "themes"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "themes", "demo.json"), []byte(theme), 0600); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"id":"demo","version":"1.0.0","files":{"themes/demo.json":"%x"}}`, sha256.Sum256([]byte(theme)))
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(status int, args ...string) string {
		t.Helper()
		out.Reset()
		diag.Reset()
		if code := app.Run(t.Context(), append([]string{"--agent-dir", agent}, args...)); code != status {
			t.Fatalf("%q exit=%d stderr=%q", args, code, diag.String())
		}
		return out.String()
	}

	run(exitOK, "package", "install", pkg)
	if got := run(exitOK, "package", "list"); !strings.Contains(got, "demo@1.0.0\tactive") {
		t.Fatalf("installed user package should be active: %q", got)
	}
	run(exitRun, "package", "install", "--local", pkg)
	if _, err := os.Lstat(".pigo"); !os.IsNotExist(err) {
		t.Fatalf("untrusted install created project state: %v", err)
	}
	run(exitOK, "--trust-workspace")
	run(exitOK, "package", "install", "--local", pkg)
	if got := run(exitOK, "package", "list", "--local"); !strings.Contains(got, "demo@1.0.0\tactive") {
		t.Fatalf("local package listing: %q", got)
	}
	if got := run(exitOK, "resource", "list"); !strings.Contains(got, "project package demo@1.0.0") || strings.Count(got, "demo@1.0.0") != 1 {
		t.Fatalf("project package should override user package: %q", got)
	}
	run(exitOK, "package", "disable", "demo", "--local")
	if got := run(exitOK, "resource", "list"); !strings.Contains(got, "\tpackage demo@1.0.0") {
		t.Fatalf("disabling local package should reveal user package: %q", got)
	}
	run(exitOK, "package", "enable", "--local", "demo@1.0.0")
	run(exitOK, "--untrust-workspace")
	if got := run(exitOK, "resource", "list"); !strings.Contains(got, "\tpackage demo@1.0.0") {
		t.Fatalf("revoking trust should hide project packages: %q", got)
	}
}

func TestRuntimeIdentityFollowsSelectedModelAcrossRequests(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	var requests []model.Request
	client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		requests = append(requests, req)
		return textReply("done", onText)
	})
	app := stage4App(t, client, "", &out, &diag)
	registry, err := model.NewRegistry(model.Provider{
		ID: "fake", Protocol: "test", Credential: "FAKE_KEY", Client: client,
		Models: []model.Metadata{
			{ID: "model", ContextTokens: 8192, MaxOutputTokens: 500, SupportsTools: true, Capabilities: &model.Capabilities{ThinkingLevels: []model.Thinking{"off", "high"}, FastMode: true}},
			{ID: "other", ContextTokens: 8192, MaxOutputTokens: 500},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	app.Models = registry
	dir := t.TempDir()
	for _, args := range [][]string{
		{"--agent-dir", dir, "--model", "fake/model", "--thinking", "high", "--fast", "-p", "你是什么模型"},
		{"--agent-dir", dir, "--continue", "--model", "fake/other", "-p", "现在是什么模型"},
	} {
		if code := app.Run(t.Context(), args); code != exitOK {
			t.Fatalf("exit %d: %s", code, diag.String())
		}
	}
	if len(requests) != 2 {
		t.Fatalf("requests=%d", len(requests))
	}
	for i, id := range []string{"model", "other"} {
		prompt := requests[i].Messages[0].Blocks[0].Value
		if !strings.Contains(prompt, fmt.Sprintf("provider=%q, model=%q, model_id=%q", "fake", "fake/"+id, id)) {
			t.Fatalf("current runtime identity missing for %s", id)
		}
		if strings.Contains(prompt, "private-fake-key") {
			t.Fatal("credential in system prompt")
		}
	}
	if !strings.Contains(requests[0].Messages[0].Blocks[0].Value, `Reasoning level="high". Fast mode=true.`) {
		t.Fatal("effective controls missing")
	}
	if strings.Contains(requests[1].Messages[0].Blocks[0].Value, "Reasoning level=") || strings.Contains(requests[1].Messages[0].Blocks[0].Value, "Fast mode=") {
		t.Fatal("unsupported controls inherited after model switch")
	}
}
