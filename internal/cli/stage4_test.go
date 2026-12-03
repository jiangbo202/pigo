package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

type modeClient func(context.Context, model.Request, func(string) error) (model.Result, error)

func (f modeClient) Stream(ctx context.Context, _ string, req model.Request, text func(string) error) (model.Result, error) {
	return f(ctx, req, text)
}

func stage4App(t *testing.T, client modeClient, input string, out, diag *bytes.Buffer) App {
	t.Helper()
	registry, err := model.NewRegistry(model.Provider{
		ID: "fake", Credential: "FAKE_KEY", Protocol: "test", Client: client,
		Models: []model.Metadata{{ID: "model", ContextTokens: 8192, MaxOutputTokens: 500, SupportsTools: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return App{Input: strings.NewReader(input), Output: out, Diagnostics: diag, DefaultModel: "fake/model", Models: registry,
		Env: func(k string) string {
			if k == "FAKE_KEY" {
				return "private-fake-key"
			}
			return ""
		},
	}
}

func textReply(text string, onText func(string) error) (model.Result, error) {
	return model.Result{Stop: model.StopCompleted, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: text}}}}, onText(text)
}

func TestModeParity(t *testing.T) {
	for _, mode := range []string{"print", "json", "interactive"} {
		t.Run(mode, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("target", []byte("before"), 0600); err != nil {
				t.Fatal(err)
			}
			var calls int
			client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
				calls++
				if calls == 1 {
					call := model.ToolCall{ID: "tool_one", Name: "edit", Arguments: json.RawMessage(`{"path":"target","old_text":"before","new_text":"after"}`)}
					return model.Result{Stop: model.StopTools, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}}}, nil
				}
				last := req.Messages[len(req.Messages)-1]
				if last.Outcome == nil || last.Outcome.Status != model.ToolOK {
					t.Fatalf("unexpected tool outcome: %+v", last.Outcome)
				}
				return textReply("done", onText)
			})
			var out, diag bytes.Buffer
			app := stage4App(t, client, "fix it\n/exit\n", &out, &diag)
			args := []string{"--agent-dir", t.TempDir(), "--no-session", "--mode", mode, "--allow-write"}
			if mode != "interactive" {
				args = append(args, "-p", "fix it")
			}
			if code := app.Run(t.Context(), args); code != exitOK {
				t.Fatalf("exit=%d, stderr=%q", code, diag.String())
			}
			content, err := os.ReadFile("target")
			if err != nil || string(content) != "after" || calls != 2 {
				t.Fatalf("file=%q, calls=%d, error=%v", content, calls, err)
			}
			if mode == "json" {
				events := parseEvents(t, out.String())
				var modelReady, toolDone, completed int
				firstTurn := events[1].TurnID
				for _, event := range events {
					if event.TurnID != firstTurn {
						continue
					}
					switch event.Type {
					case agent.TurnFinished:
						modelReady = event.Seq
					case agent.ToolFinished:
						if event.Tool != nil && event.Tool.Name == "edit" && event.Tool.Status == model.ToolOK {
							toolDone = event.Seq
						}
					case agent.TurnCompleted:
						if len(event.ToolResults) != 1 || event.ToolResults[0].CallID != "tool_one" || event.ToolResults[0].Status != model.ToolOK {
							t.Fatalf("missing finalized tool result: %+v", event)
						}
						completed = event.Seq
					}
				}
				if modelReady == 0 || modelReady >= toolDone || toolDone >= completed || events[len(events)-1].Status != agent.Succeeded {
					t.Fatalf("events: %+v", events)
				}
			} else if out.String() != "done\n" {
				t.Fatalf("stdout=%q", out.String())
			}
		})
	}
}

func TestManualCompactionPublishesRetryAndCompletion(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"retry":{"baseDelayMs":0}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	attempts := 0
	client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		if len(req.Tools) != 0 {
			return textReply("done", onText)
		}
		attempts++
		if attempts == 1 {
			return model.Result{}, model.ErrTransient
		}
		return model.Result{Stop: model.StopCompleted, Message: model.Message{Role: model.Assistant,
			Blocks: []model.Block{{Value: "prior work summarized"}}}}, nil
	})
	app := stage4App(t, client, "", &out, &diag)
	if code := app.Run(t.Context(), []string{"--agent-dir", dir, "-p", strings.Repeat("older details ", 100)}); code != exitOK {
		t.Fatal(diag.String())
	}
	if code := app.Run(t.Context(), []string{"--agent-dir", dir, "--continue", "-p", "latest"}); code != exitOK {
		t.Fatal(diag.String())
	}
	out.Reset()
	if code := app.Run(t.Context(), []string{"--agent-dir", dir, "--continue", "--compact", "--mode", "json"}); code != exitOK {
		t.Fatal(diag.String())
	}
	decoder := json.NewDecoder(&out)
	var started, retry, finished jsonEvent
	for _, event := range []*jsonEvent{&started, &retry, &finished} {
		if err := decoder.Decode(event); err != nil {
			t.Fatal(err)
		}
	}
	if started.Type != agent.CompactionStarted || started.Compaction == nil || started.Compaction.Reason != "manual" ||
		retry.Type != agent.RetryScheduled || retry.Retry == nil || retry.Retry.Attempt != 1 || retry.Retry.MaxRetries != 3 || retry.Retry.Reason != "transient" || retry.Category != "provider" ||
		finished.Type != agent.CompactionFinished || finished.Status != agent.Succeeded || finished.Compaction == nil || *finished.Compaction != *started.Compaction ||
		started.Seq != 1 || retry.Seq != 2 || finished.Seq != 3 || started.RunID == "" || started.RunID != retry.RunID || started.RunID != finished.RunID || decoder.More() {
		t.Fatalf("unexpected manual compaction events: %+v, %+v, %+v", started, retry, finished)
	}
}

func TestModelTurnLimit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		settings  string
		wantTurns int
		wantError bool
	}{
		{name: "default continues past eight turns", wantTurns: 9},
		{name: "configured limit", settings: `{"limits":{"turns":8}}`, wantTurns: 8, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			dir := t.TempDir()
			if tc.settings != "" {
				if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(tc.settings), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile("target", []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			var turns int
			client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
				turns++
				if turns > 1 {
					last := req.Messages[len(req.Messages)-1].Outcome
					if last == nil || last.Status != model.ToolOK || last.ID != fmt.Sprintf("tool_%d", turns-1) {
						t.Fatalf("turn %d received tool result %+v", turns, last)
					}
				}
				if turns == 9 {
					if result := req.Messages[len(req.Messages)-1].Outcome; result.Name != "bash" || !strings.Contains(result.Output, "BUILD_OK") {
						t.Fatalf("missing build result: %+v", result)
					}
					return textReply("build confirmed", onText)
				}
				call := model.ToolCall{ID: fmt.Sprintf("tool_%d", turns), Name: "read", Arguments: json.RawMessage(`{"path":"target"}`)}
				if turns == 8 {
					call.Name = "bash"
					call.Arguments = json.RawMessage(`{"command":"printf BUILD_OK"}`)
				}
				return model.Result{Stop: model.StopTools, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}}}, nil
			})
			var out, diag bytes.Buffer
			app := stage4App(t, client, "", &out, &diag)
			code := app.Run(t.Context(), []string{"--agent-dir", dir, "--no-session", "-p", "verify build"})
			if turns != tc.wantTurns {
				t.Fatalf("model turns = %d, want %d, stderr = %q", turns, tc.wantTurns, diag.String())
			}
			if tc.wantError {
				if code != exitRun || !strings.Contains(diag.String(), "run budget exhausted: model turns") || strings.Contains(diag.String(), "bash:") {
					t.Fatalf("exit = %d, stderr = %q", code, diag.String())
				}
			} else if code != exitOK || out.String() != "build confirmed\n" || !strings.Contains(diag.String(), "bash: ok (exit 0)") {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, out.String(), diag.String())
			}
		})
	}
}

func TestContextOverflowContinuesWithoutReplayingTools(t *testing.T) {
	for _, tc := range []struct {
		name       string
		failAgain  bool
		streamText bool
		wantCode   int
		wantRetry  bool
	}{
		{name: "success", wantCode: exitOK, wantRetry: true},
		{name: "bounded retry", failAgain: true, wantCode: exitRun, wantRetry: true},
		{name: "no retry after visible output", streamText: true, wantCode: exitRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			dir := t.TempDir()
			var out, diag bytes.Buffer
			var attempts, summaries int
			const older = "OLDER HISTORY"
			client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
				if len(req.Tools) == 0 {
					summaries++
					if !strings.Contains(contextText(req), older) || strings.Contains(contextText(req), "CURRENT TASK") {
						t.Fatalf("unexpected summary input: %s", contextText(req))
					}
					return model.Result{Stop: model.StopCompleted, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: "prior work summarized"}}}}, nil
				}
				last := req.Messages[len(req.Messages)-1]
				if last.Outcome != nil {
					attempts++
					if last.Outcome.ID != "write_marker" || last.Outcome.Status != model.ToolOK {
						t.Fatalf("missing prior tool result: %+v", last.Outcome)
					}
					if attempts == 1 {
						if tc.streamText {
							if err := onText("visible partial text"); err != nil {
								return model.Result{}, err
							}
						}
						return model.Result{}, model.ErrContextOverflow
					}
					if text := contextText(req); !strings.Contains(text, "prior work summarized") || strings.Contains(text, older) || !strings.Contains(text, "CURRENT TASK") {
						t.Fatalf("retry received wrong context: %s", text)
					}
					if tc.failAgain {
						return model.Result{}, model.ErrContextOverflow
					}
					return textReply("continued after compaction", onText)
				}
				if last.Blocks[0].Value == older {
					return textReply(strings.Repeat("detail ", 100), onText)
				}
				call := model.ToolCall{ID: "write_marker", Name: "bash", Arguments: json.RawMessage(`{"command":"printf x >> marker"}`)}
				return model.Result{Stop: model.StopTools, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}}}, nil
			})
			app := stage4App(t, client, "", &out, &diag)
			if code := app.Run(t.Context(), []string{"--agent-dir", dir, "-p", older}); code != exitOK {
				t.Fatalf("initial exit = %d, stderr = %s", code, &diag)
			}
			out.Reset()
			diag.Reset()
			code := app.Run(t.Context(), []string{"--agent-dir", dir, "--continue", "--mode", "json", "-p", "CURRENT TASK"})
			if code != tc.wantCode || (tc.wantRetry && (summaries != 1 || attempts != 2)) || (!tc.wantRetry && (summaries != 0 || attempts != 1)) {
				t.Fatalf("exit = %d, summaries = %d, attempts = %d, stderr = %s", code, summaries, attempts, &diag)
			}
			var started, finished, retry jsonEvent
			var answered bool
			for _, event := range parseEvents(t, out.String()) {
				switch event.Type {
				case agent.CompactionStarted:
					started = event
				case agent.CompactionFinished:
					finished = event
				case agent.RetryScheduled:
					retry = event
				case agent.TurnFinished:
					answered = answered || event.Text == "continued after compaction"
				}
			}
			if tc.wantRetry && (started.Compaction == nil || started.Compaction.Reason != "overflow" ||
				started.Seq >= finished.Seq || finished.Seq >= retry.Seq || started.TurnID == "" || started.TurnID != retry.TurnID ||
				retry.Retry == nil || retry.Retry.Reason != "context_overflow" || retry.Retry.MaxRetries != 1) {
				t.Fatalf("wrong overflow recovery events: %+v, %+v, %+v", started, finished, retry)
			}
			if !tc.wantRetry && (started.Seq != 0 || retry.Seq != 0) || answered != (tc.wantCode == exitOK) {
				t.Fatalf("unexpected recovery output: %s", &out)
			}
			if result, err := os.ReadFile("marker"); err != nil || string(result) != "x" {
				t.Fatalf("tool should have run exactly once, marker = %q, err = %v", result, err)
			}
		})
	}
}

func TestDirectShellPrivacyAndContext(t *testing.T) {
	for _, ephemeral := range []bool{false, true} {
		t.Run(map[bool]string{true: "ephemeral", false: "persisted"}[ephemeral], func(t *testing.T) {
			t.Chdir(t.TempDir())
			dir := filepath.Join(t.TempDir(), "agent")
			if err := os.WriteFile("fixture.txt", []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			var calls int
			client := modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
				calls++
				data := contextText(req)
				if !strings.Contains(data, "User-run shell command") || !strings.Contains(data, "fixture.txt") ||
					!strings.Contains(data, "exit 7") || strings.Contains(data, "PRIVATE_ONLY") {
					t.Fatalf("incorrect shell history: %s", data)
				}
				return textReply("context OK", onText)
			})
			var out, diag bytes.Buffer
			input := "!\n!ls -l\n!!printf PRIVATE_ONLY\n!exit 7\n!printf '%020000d' 1\nfollow up\n/exit\n"
			app := stage4App(t, client, input, &out, &diag)
			args := []string{"--mode", "interactive", "--agent-dir", dir}
			if ephemeral {
				args = append(args, "--no-session")
			}
			if code := app.Run(t.Context(), args); code != 0 {
				t.Fatalf("exit=%d, stderr=%q", code, diag.String())
			}
			for _, text := range []string{"fixture.txt", "PRIVATE_ONLY", "context OK"} {
				if !strings.Contains(out.String(), text) {
					t.Errorf("stdout missing %q", text)
				}
			}
			if calls != 1 || strings.Contains(diag.String(), "PRIVATE_ONLY") || !strings.Contains(diag.String(), "shell output truncated") ||
				!strings.Contains(diag.String(), "shell exit 7") || !strings.Contains(diag.String(), "enter a shell command") {
				t.Fatalf("calls=%d, stderr=%q", calls, diag.String())
			}
			store := session.Store{Dir: filepath.Join(dir, "sessions")}
			items, _, err := store.List("")
			if err != nil {
				t.Fatal(err)
			}
			if ephemeral {
				if len(items) != 0 {
					t.Fatal("private session created a file")
				}
				return
			}
			if len(items) != 1 {
				t.Fatalf("sessions: %v", items)
			}
			journal, err := store.Open(items[0].Header.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer journal.Close()
			var file bytes.Buffer
			err = journal.Export(&file)
			if err != nil || strings.Contains(file.String(), "PRIVATE_ONLY") || !strings.Contains(file.String(), "direct_shell") ||
				!strings.Contains(file.String(), "ls -l") {
				t.Fatalf("incorrect persisted shell records: %v", err)
			}
		})
	}
}

func TestJSONFailureAndCancel(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(map[bool]string{true: "cancel", false: "failure"}[cancel], func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			client := modeClient(func(ctx context.Context, _ model.Request, _ func(string) error) (model.Result, error) {
				if cancel {
					stop()
					return model.Result{}, ctx.Err()
				}
				return model.Result{}, model.ErrRemote
			})
			var out, diag bytes.Buffer
			app := stage4App(t, client, "", &out, &diag)
			code := app.Run(ctx, []string{"--agent-dir", t.TempDir(), "--mode", "json", "--no-session", "--log-level", "debug", "-p", "test"})
			want, status, category := exitRun, agent.Failed, "provider"
			if cancel {
				want, status, category = exitCanceled, agent.Canceled, "canceled"
			}
			events := parseEvents(t, out.String())
			end := events[len(events)-1]
			if code != want || end.Status != status || end.Category != category || !strings.Contains(diag.String(), "run_id="+end.RunID) ||
				strings.Contains(diag.String(), "private-fake-key") {
				t.Fatalf("exit=%d end=%+v stderr=%q", code, end, diag.String())
			}
		})
	}
}

func parseEvents(t *testing.T, text string) []jsonEvent {
	t.Helper()
	var events []jsonEvent
	for i, line := range strings.Split(strings.TrimSpace(text), "\n") {
		var event jsonEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.Version != 1 || event.Seq != i+1 || event.RunID == "" || event.SessionID == "" ||
			(i != 0 && event.RunID != events[0].RunID) {
			t.Fatalf("event %d: %+v", i, event)
		}
		events = append(events, event)
	}
	if events[0].Type != agent.RunStarted || events[len(events)-1].Type != agent.RunFinished {
		t.Fatalf("bad event boundaries: %+v", events)
	}
	for _, event := range events[:len(events)-1] {
		if event.Type == agent.RunFinished {
			t.Fatal("multiple run terminal events")
		}
	}
	return events
}

func TestTerminalEditorPasteAndCancel(t *testing.T) {
	var e editor
	var event inputEvent
	for _, b := range []byte("错\x7f" + pasteStart + "你好\n世界" + pasteEnd + "\r") {
		_, event = e.feed(b)
	}
	if event.line != "你好\n世界" {
		t.Fatalf("paste = %q", event.line)
	}
	for _, b := range []byte("discard\x03") {
		_, event = e.feed(b)
	}
	if !event.cancel || len(e.text) != 0 {
		t.Fatal("Ctrl-C did not clear the editor")
	}
	_, event = e.feed(4)
	if !event.end {
		t.Fatal("Ctrl-D did not terminate an empty line")
	}
}

func TestJSONRejectsStreamAndMissingPrompt(t *testing.T) {
	var out, diag bytes.Buffer
	app := stage4App(t, func(context.Context, model.Request, func(string) error) (model.Result, error) {
		return model.Result{}, errors.New("must not be called")
	}, "", &out, &diag)
	if code := app.Run(t.Context(), []string{"--mode", "json", "--stream", "-p", "prompt"}); code != exitUsage || out.Len() != 0 {
		t.Fatalf("mode validation exit=%d output=%q", code, out.String())
	}
}
