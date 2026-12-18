package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

type testSessionClient struct {
	last  model.Request
	calls int
}

func (client *testSessionClient) Stream(_ context.Context, _ string, req model.Request, _ func(string) error) (model.Result, error) {
	client.last, client.calls = req, client.calls+1
	return model.Result{
		Stop:    model.StopCompleted,
		Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: "answer"}}},
	}, nil
}

func TestSessionCLI(t *testing.T) {
	dir, cwd := filepath.Join(t.TempDir(), "agent"), t.TempDir()
	t.Chdir(cwd)
	client := &testSessionClient{}
	registry, err := model.NewRegistry(model.Provider{
		ID: "fake", Credential: "FAKE_KEY", Protocol: "fake", Client: client,
		Models: []model.Metadata{
			{ID: "first", ContextTokens: 4096, MaxOutputTokens: 100},
			{ID: "second", ContextTokens: 4096, MaxOutputTokens: 100},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	key := "do-not-store-fake-secret"
	run := func(want int, args ...string) (string, string) {
		t.Helper()
		var out, diagnostics bytes.Buffer
		app := App{
			Output: &out, Diagnostics: &diagnostics, Models: registry, DefaultModel: "fake/first",
			Env: func(name string) string {
				if name == "FAKE_KEY" {
					return key
				}
				if name == config.AgentDirEnv {
					return filepath.Join(dir, "unused")
				}
				return ""
			},
		}
		code := app.Run(t.Context(), append([]string{"--agent-dir", dir}, args...))
		if code != want {
			t.Fatalf("%q: exit %d, stdout %q, stderr %q", args, code, out.String(), diagnostics.String())
		}
		return out.String(), diagnostics.String()
	}
	out, _ := run(exitOK, "--list-sessions")
	if out != "" || client.calls != 0 {
		t.Fatal("empty session list used the model")
	}
	if err := os.WriteFile("AGENTS.md", []byte("PROJECT INSTRUCTION"), 0600); err != nil {
		t.Fatal(err)
	}
	run(exitOK, "--no-session", "-p", "ephemeral")
	if context := contextText(client.last); strings.Contains(context, "PROJECT") || !strings.Contains(context, "ephemeral") || client.last.ModelID != "first" {
		t.Fatalf("incorrect ephemeral context: %s", context)
	}
	run(exitOK, "--no-session", "--output-tokens", "40", "-p", "explicit output budget")
	if client.last.OutputTokens != 40 {
		t.Fatalf("explicit output limit = %d, want 40", client.last.OutputTokens)
	}

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("--no-session created a directory: %v", err)
	}
	run(exitOK, "--trust-workspace")
	out, stderr := run(exitOK, "--model", "fake/second", "--append-system", "APPENDED", "-p", "BASE "+key)
	if out != "answer\n" || !strings.HasPrefix(stderr, "pigo: session ") {
		t.Fatalf("first invocation = %q, %q", out, stderr)
	}
	id := strings.TrimSpace(strings.TrimPrefix(stderr, "pigo: session "))
	if context := contextText(client.last); !strings.Contains(context, "PROJECT INSTRUCTION") ||
		!strings.Contains(context, "APPENDED") || strings.Contains(context, key) ||
		client.last.ModelID != "second" {
		t.Fatalf("incorrect trusted context: %s", context)
	}
	history, _ := run(exitOK, "--history", id)
	lines := strings.Split(strings.TrimSpace(history), "\n")
	checkpoint := strings.Fields(lines[1])[0]
	run(exitOK, "--continue", "-p", "LEFT")
	if context := contextText(client.last); !strings.Contains(context, "BASE") || !strings.Contains(context, "LEFT") || client.last.ModelID != "second" {
		t.Fatalf("resume failed: %s, model %s", context, client.last.ModelID)
	}
	run(exitOK, "--resume", id, "--branch", checkpoint, "-p", "RIGHT")
	if context := contextText(client.last); strings.Contains(context, "LEFT") || !strings.Contains(context, "RIGHT") {
		t.Fatalf("wrong branch context: %s", context)
	}
	out, stderr = run(exitOK, "--export-session", id)
	if !strings.Contains(out, "LEFT") || !strings.Contains(out, "RIGHT") || strings.Contains(out, key) ||
		!strings.Contains(stderr, "can contain project code") {
		t.Fatal("unexpected export or diagnostic")
	}
	other := t.TempDir()
	if err := os.Chdir(other); err != nil {
		t.Fatal(err)
	}
	_, stderr = run(exitUsage, "--resume", id, "-p", "different")
	if !strings.Contains(stderr, "--allow-other-workspace") {
		t.Fatalf("no workspace confirmation: %q", stderr)
	}
	run(exitOK, "--resume", id, "--allow-other-workspace", "-p", "allowed")
	if context := contextText(client.last); strings.Contains(context, "PROJECT INSTRUCTION") || !strings.Contains(context, "allowed") {
		t.Fatalf("wrong workspace after confirmation: %s", context)
	}
	key = ""
	run(exitOK, "--delete-session", id)
	out, _ = run(exitOK, "--list-sessions")
	if out != "" {
		t.Fatalf("deleted session listed: %q", out)
	}
}

func contextText(req model.Request) string {
	var text strings.Builder
	for _, message := range req.Messages {
		for _, block := range message.Blocks {
			fmt.Fprintln(&text, block.Value)
		}
	}
	return text.String()
}

func TestTreeSummarySendsOnlyAbandonedBranch(t *testing.T) {
	cwd := t.TempDir()
	journal := session.NewMemory(cwd)
	service := session.Service{Journal: journal}
	complete := func(prompt, reply string) (user, assistant, end string) {
		t.Helper()
		if err := service.Begin(prompt, cwd); err != nil {
			t.Fatal(err)
		}
		user = journal.Head()
		message := model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: reply}}}
		if err := service.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &message}); err != nil {
			t.Fatal(err)
		}
		assistant = journal.Head()
		if err := service.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}); err != nil {
			t.Fatal(err)
		}
		return user, assistant, journal.Head()
	}
	_, _, common := complete("shared prompt", "shared answer")
	rightUser, _, _ := complete("destination prompt", "destination answer")
	if err := journal.Branch(common); err != nil {
		t.Fatal(err)
	}
	leftUser, _, _ := complete("remove this original", "abandoned answer")
	edit := model.Message{Blocks: []model.Block{{Value: "edited abandoned prompt @missing/path.txt"}}}
	if err := journal.EditContext(leftUser, &edit); err != nil {
		t.Fatal(err)
	}
	client := &testSessionClient{}
	registry, err := model.NewRegistry(model.Provider{
		ID: "fake", Protocol: "fake", NoAuth: true, Client: client,
		Models: []model.Metadata{{ID: "test", ContextTokens: 4096, MaxOutputTokens: 100, SupportsTools: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var draft session.Draft
	run := invocation{
		App:      App{Models: registry, DefaultModel: "fake/test", Diagnostics: &bytes.Buffer{}, Env: func(string) string { return "" }},
		agentDir: t.TempDir(), workspace: config.Workspace{CWD: cwd},
		restoreDraft: func(got session.Draft, _ bool) { draft = got },
	}
	if err := run.changeSessionContext(t.Context(), &journal, "/tree", rightUser+" --summary"); err != nil {
		t.Fatal(err)
	}
	input := contextText(client.last)
	if client.calls != 1 || len(client.last.Tools) != 0 || !strings.Contains(input, "edited abandoned prompt @missing/path.txt") ||
		!strings.Contains(input, "abandoned answer") || strings.Contains(input, "remove this original") ||
		strings.Contains(input, "shared prompt") || strings.Contains(input, "destination prompt") {
		t.Fatalf("wrong summary request: %d calls, input %q", client.calls, input)
	}
	records := journal.ConversationRecords()
	last := records[len(records)-1]
	if last.Kind != session.BranchSummary || last.Parent != common || draft.Text != "destination prompt" {
		t.Fatalf("wrong summary destination: %+v, draft %+v", last, draft)
	}
	if err := run.changeSessionContext(t.Context(), &journal, "/tree", journal.Head()+" --summary"); err != nil || client.calls != 1 {
		t.Fatalf("selecting the current summary should be a no-op: %d calls, err %v", client.calls, err)
	}
}
