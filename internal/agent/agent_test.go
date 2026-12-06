package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/tools"
)

type fakeModel func(context.Context, model.Request, func(string) error) (model.Result, error)

func (f fakeModel) Stream(ctx context.Context, _ string, request model.Request, onText func(string) error) (model.Result, error) {
	return f(ctx, request, onText)
}

func call(id, name, args string) model.Block {
	return model.Block{Call: &model.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}}
}

func calls(blocks ...model.Block) model.Result {
	return model.Result{Stop: model.StopTools, Message: model.Message{Role: model.Assistant, Blocks: blocks}}
}

func answer(text string) model.Result {
	return model.Result{Stop: model.StopCompleted, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: text}}}}
}

func TestExtensionSteeringFollowsCommittedToolBatch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "example"), []byte("evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	registry, err := tools.Open(dir, tools.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()

	var queued []ExtensionInput
	var finished int
	delivered := false
	first := true
	runner := Runner{
		Tools: registry, Limits: Limits{Turns: 3, Calls: 4, OutputBytes: 64 << 10},
		Model: fakeModel(func(_ context.Context, req model.Request, _ func(string) error) (model.Result, error) {
			if first {
				first = false
				return calls(call("a", "read", `{"path":"example"}`), call("b", "read", `{"path":"example"}`)), nil
			}
			last := req.Messages[len(req.Messages)-1]
			if !delivered || len(req.Messages) != 5 || last.Role != model.User || last.Blocks[0].Value != "Child finished" {
				t.Fatalf("extension message missing from next request: %+v", req.Messages)
			}
			return answer("Acknowledged"), nil
		}),
		PollExtensionInputs: func() []ExtensionInput {
			items := queued
			queued = nil
			return items
		},
		PendingExtensionInputs: func() bool { return len(queued) != 0 },
		Observe: func(_ context.Context, event Event) error {
			switch event.Type {
			case ToolFinished:
				if event.Outcome.Status != model.ToolOK {
					t.Fatalf("tool was interrupted by an extension message: %+v", event.Outcome)
				}
				finished++
				if finished == 1 {
					queued = []ExtensionInput{{ID: "sample/task1", Text: "Child finished"}}
				}
			case ExtensionReceived:
				if finished != 2 || delivered || event.ExtensionMessageID != "sample/task1" {
					t.Fatalf("unexpected extension delivery: %+v", event)
				}
				delivered = true
			}
			return nil
		},
	}
	msg := model.Message{Role: model.User, Blocks: []model.Block{{Value: "Read both files"}}}
	if _, err := runner.Run(t.Context(), "fixture-session", model.Request{Tools: registry.Definitions(), Messages: []model.Message{msg}}); err != nil {
		t.Fatal(err)
	}
	if !delivered {
		t.Fatal("extension message was never delivered")
	}
}

func startRun(t *testing.T, ctx context.Context, root string, policy tools.Policy, f fakeModel,
	observe Observer,
) (model.Result, []Event, error) {
	t.Helper()
	registry, err := tools.Open(root, policy)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	var events []Event
	runner := Runner{
		Model: f, Tools: registry, Limits: Limits{Turns: 8, Calls: 8, OutputBytes: 256 << 10, Duration: 2 * time.Minute},
		Observe: func(ctx context.Context, event Event) error {
			events = append(events, event)
			if observe != nil {
				return observe(ctx, event)
			}
			return nil
		},
	}
	result, err := runner.Run(ctx, "fixture-session", model.Request{
		Tools: registry.Definitions(), Messages: []model.Message{{Role: model.User, Blocks: []model.Block{{Value: "repair Total"}}}},
	})
	if len(events) == 0 {
		t.Fatal("missing run events")
	}
	for i, event := range events {
		if event.Seq != i+1 || event.SessionID != "fixture-session" || event.RunID == "" || event.RunID != events[0].RunID {
			t.Fatalf("invalid event correlation: %+v", event)
		}
		if event.Type == RunFinished && i != len(events)-1 {
			t.Fatal("early terminal event")
		}
	}
	if events[0].Type != RunStarted || events[len(events)-1].Type != RunFinished {
		t.Fatal("missing start or terminal event")
	}
	return result, events, err
}

func TestRepairFixture(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../../testdata/repair")); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, root)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	goTest := func() (string, error) {
		cmd := exec.CommandContext(ctx, "go", "test", "./...")
		cmd.Dir = root
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	if output, err := goTest(); err == nil || !strings.Contains(output, "Total(7, 3) = 4, want 10") {
		t.Fatalf("expected initial test failure, got %v\n%s", err, output)
	}

	steps := []model.Block{
		call("r1", "read", `{"path":"total_test.go"}`),
		call("r2", "read", `{"path":"total.go"}`),
		call("e1", "edit", `{"path":"total.go","old_text":"return first - second","new_text":"return first + second"}`),
		call("b1", "bash", `{"command":"go test ./...","timeout_seconds":60}`),
	}
	var outcomes []model.Outcome
	turn := 0
	f := fakeModel(func(_ context.Context, req model.Request, text func(string) error) (model.Result, error) {
		if len(req.Messages) != 1+2*turn {
			t.Fatalf("turn %d: got %d history messages", turn, len(req.Messages))
		}
		if turn > 0 {
			result := req.Messages[len(req.Messages)-1]
			want := steps[turn-1].Call
			if result.Role != model.ToolResult || result.Outcome == nil ||
				result.Outcome.ID != want.ID || result.Outcome.Name != want.Name || result.Outcome.Status != model.ToolOK {
				t.Fatalf("unexpected tool result for %s: %+v", want.Name, result.Outcome)
			}
			outcomes = append(outcomes, *result.Outcome)
		}
		if turn == len(steps) {
			const textValue = "修正了求和逻辑，测试通过。"
			return answer(textValue), text(textValue)
		}
		response := calls(steps[turn])
		turn++
		return response, nil
	})
	var toolIDs []string
	result, events, err := startRun(t, ctx, root, tools.Policy{Write: true, Shell: true}, f, func(_ context.Context, event Event) error {
		switch event.Type {
		case ToolStarted:
			if event.ToolCallID == "e1" {
				if !strings.Contains(event.Text, "-\treturn first - second") || !strings.Contains(event.Text, "+\treturn first + second") {
					t.Fatalf("missing edit preview: %q", event.Text)
				}
				if !reflect.DeepEqual(before, snapshot(t, root)) {
					t.Fatal("workspace was changed before the edit preview")
				}
			}
		case ToolFinished:
			if event.TurnID == "" || event.Outcome.ID != event.ToolCallID {
				t.Fatal("missing tool correlation")
			}
			toolIDs = append(toolIDs, event.ToolCallID)
		}
		return nil
	})
	if err != nil || events[len(events)-1].Status != Succeeded || result.Message.Blocks[0].Value != "修正了求和逻辑，测试通过。" {
		t.Fatalf("run result = %+v, err = %v", result, err)
	}
	if !reflect.DeepEqual(toolIDs, []string{"r1", "r2", "e1", "b1"}) {
		t.Fatalf("tool events = %v", toolIDs)
	}
	if !strings.Contains(outcomes[0].Output, "TestTotal") || !strings.Contains(outcomes[1].Output, "first - second") ||
		outcomes[3].ExitCode == nil || *outcomes[3].ExitCode != 0 || !strings.Contains(outcomes[3].Output, "example.com/pigo-repair") {
		t.Fatalf("unexpected fixture tool outputs: %+v", outcomes)
	}
	before["total.go"] = strings.Replace(before["total.go"], "first - second", "first + second", 1)
	if !reflect.DeepEqual(before, snapshot(t, root)) {
		t.Fatal("unexpected workspace change")
	}
	if output, err := goTest(); err != nil {
		t.Fatalf("repaired tests failed: %v\n%s", err, output)
	}
}

func TestRunFailurePaths(t *testing.T) {
	a := call("a", "edit", `{"path":"target.txt","old_text":"before","new_text":"after"}`)
	b := call("b", "write", `{"path":"other.txt","content":"new"}`)
	for _, tc := range []struct {
		name         string
		policy       tools.Policy
		first        model.Result
		streamErr    error
		next         model.Result
		cancelEvent  EventType
		wantStatus   RunStatus
		wantError    error
		wantOutcomes []model.ToolStatus
		committed    bool
	}{
		{name: "rejected", first: calls(a), wantStatus: Succeeded, wantOutcomes: []model.ToolStatus{model.ToolDenied}},
		{name: "unknown and invalid", first: calls(call("i", "read", `{"extra":true}`), call("u", "other", `{}`)),
			wantStatus: Succeeded, wantOutcomes: []model.ToolStatus{model.ToolInvalid, model.ToolInvalid}},
		{name: "malformed batch", policy: tools.Policy{Write: true}, first: calls(a, call("bad", "write", "{")),
			wantStatus: Failed, wantError: model.ErrProtocol},
		{name: "duplicate within turn", policy: tools.Policy{Write: true}, first: calls(a, a),
			wantStatus: Failed, wantError: model.ErrProtocol},
		{name: "duplicate across turns", policy: tools.Policy{Write: true}, first: calls(a), next: calls(a),
			wantStatus: Failed, wantError: model.ErrProtocol, wantOutcomes: []model.ToolStatus{model.ToolOK}, committed: true},
		{name: "disconnect", policy: tools.Policy{Write: true}, first: calls(a), streamErr: model.ErrInterrupted,
			wantStatus: Failed, wantError: model.ErrInterrupted},
		{name: "cancel at preview", policy: tools.Policy{Write: true}, first: calls(a, b), cancelEvent: ToolStarted,
			wantStatus: Canceled, wantError: context.Canceled, wantOutcomes: []model.ToolStatus{model.ToolInterrupted}},
		{name: "cancel after commit", policy: tools.Policy{Write: true}, first: calls(a, b), cancelEvent: ToolFinished,
			wantStatus: Canceled, wantError: context.Canceled, wantOutcomes: []model.ToolStatus{model.ToolOK}, committed: true},
		{name: "call budget", policy: tools.Policy{Write: true}, first: calls(a, b,
			call("c", "read", `{}`), call("d", "read", `{}`), call("e", "read", `{}`), call("f", "read", `{}`),
			call("g", "read", `{}`), call("h", "read", `{}`), call("i", "read", `{}`)),
			wantStatus: Failed, wantError: ErrBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "target.txt")
			if err := os.WriteFile(path, []byte("before"), 0644); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			turn := 0
			f := fakeModel(func(_ context.Context, _ model.Request, _ func(string) error) (model.Result, error) {
				turn++
				if turn == 1 {
					return tc.first, tc.streamErr
				}
				if tc.next.Stop != "" {
					return tc.next, nil
				}
				return answer("done"), nil
			})
			_, events, err := startRun(t, ctx, root, tc.policy, f, func(_ context.Context, event Event) error {
				if event.Type == tc.cancelEvent {
					cancel()
				}
				return nil
			})
			if !errors.Is(err, tc.wantError) || events[len(events)-1].Status != tc.wantStatus {
				t.Fatalf("err = %v, terminal status = %v", err, events[len(events)-1].Status)
			}
			wantText := "before"
			if tc.committed {
				wantText = "after"
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != wantText {
				t.Fatalf("file = %q, err = %v, want %q", data, err, wantText)
			}
			if _, err := os.Stat(filepath.Join(root, "other.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected second write: %v", err)
			}
			var statuses []model.ToolStatus
			for _, event := range events {
				if event.Outcome != nil {
					statuses = append(statuses, event.Outcome.Status)
				}
			}
			if !reflect.DeepEqual(statuses, tc.wantOutcomes) {
				t.Fatalf("outcomes = %v, want %v", statuses, tc.wantOutcomes)
			}
		})
	}
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	dir := os.DirFS(root)
	err := fs.WalkDir(dir, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(dir, path)
		files[path] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestSteeringOneAtATimeAndAll(t *testing.T) {
	for _, one := range []bool{false, true} {
		steering := make(chan string, 2)
		steering <- "first"
		steering <- "second"
		var delivered []int
		modelFn := fakeModel(func(_ context.Context, req model.Request, _ func(string) error) (model.Result, error) {
			n := 0
			for _, msg := range req.Messages {
				if msg.Role == model.User {
					n++
				}
			}
			delivered = append(delivered, n)
			return answer("done"), nil
		})
		runner := Runner{Model: modelFn, Steering: steering, SteeringOneAtATime: one, Limits: Limits{Turns: 3, Calls: 3, OutputBytes: 1024, Duration: time.Second}}
		_, err := runner.Run(t.Context(), "", model.Request{})
		if err != nil {
			t.Fatal(err)
		}
		if one {
			if len(delivered) != 2 || delivered[0] != 1 || delivered[1] != 2 {
				t.Fatalf("one-at-a-time: %v", delivered)
			}
		} else if len(delivered) != 1 || delivered[0] != 2 {
			t.Fatalf("all: %v", delivered)
		}
	}
}
