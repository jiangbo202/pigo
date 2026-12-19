package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/tools"
)

type fakeClient func(context.Context, model.Request) (model.Result, error)

func (f fakeClient) Stream(ctx context.Context, _ string, req model.Request, _ func(string) error) (model.Result, error) {
	return f(ctx, req)
}

func assistant(text string) model.Result {
	return model.Result{Stop: model.StopCompleted, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: text}}}}
}

func complete(t *testing.T, j *Journal, prompt, answer string) string {
	t.Helper()
	s := Service{Journal: j}
	must(t, s.Begin(prompt, j.Header.Workspace))
	m := assistant(answer).Message
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &m}))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}))
	return j.head
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestNavigateTreeEditsUserMessageWithinSameSession(t *testing.T) {
	j := NewMemory(t.TempDir())
	must(t, j.RecordModel("fake/model"))
	modelCheckpoint := j.Head()
	oldHead := complete(t, j, "old question\nwith a second line", "old reply")
	var userID, assistantID string
	for _, entry := range j.Tree("all") {
		switch entry.Kind {
		case User:
			userID = entry.ID
		case Assistant:
			assistantID = entry.ID
		}
	}
	draft, err := j.NavigateTree(userID)
	must(t, err)
	if draft.Text != "old question\nwith a second line" || j.Head() != modelCheckpoint || len(j.Messages()) != 0 {
		t.Fatalf("draft = %q, head = %q, history = %+v", draft.Text, j.Head(), j.Messages())
	}
	newHead := complete(t, j, "edited question", "new reply")
	draft, err = j.NavigateTree(assistantID)
	must(t, err)
	if !draft.Empty() || !strings.Contains(transcript(j.Messages()), "old reply") || strings.Contains(transcript(j.Messages()), "new reply") {
		t.Fatalf("assistant navigation selected the wrong history, draft = %q, history = %+v", draft.Text, j.Messages())
	}
	for _, head := range []string{oldHead, newHead} {
		if _, err := j.NavigateTree(head); err != nil {
			t.Fatalf("original and edited branches must both be reachable: %v", err)
		}
	}
}

func TestJournalPersistenceBranchAndIndex(t *testing.T) {
	root, dir := t.TempDir(), filepath.Join(t.TempDir(), "sessions")
	j, err := Create(dir, root)
	must(t, err)
	id := j.Header.ID
	must(t, j.RecordModel("first/model"))
	base := complete(t, j, "initial", "base response")
	left := complete(t, j, "left question", "left answer")
	must(t, j.Branch(base))
	must(t, j.RecordModel("second/model"))
	right := complete(t, j, "right question", "right answer")

	if _, err := Open(dir, id); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("concurrent open = %v", err)
	}
	if err := Delete(dir, id); err == nil {
		t.Fatal("deleted an open session")
	}
	must(t, j.Close())
	j, err = Open(dir, id)
	must(t, err)
	if history := transcript(j.Messages()); !strings.Contains(history, "right answer") || strings.Contains(history, "left answer") {
		t.Fatalf("wrong reopened branch: %s", history)
	}
	if j.head != right || j.PreferredModel() != "second/model" {
		t.Fatal("did not restore branch or model")
	}
	must(t, j.Branch(left))
	if history := transcript(j.Messages()); !strings.Contains(history, "left answer") || strings.Contains(history, "right answer") {
		t.Fatalf("wrong selected branch: %s", history)
	}
	if j.PreferredModel() != "first/model" {
		t.Fatal("model did not follow the selected branch")
	}
	if err := j.Branch(j.entries[0].ID); err == nil {
		t.Fatal("allowed branching at a non-checkpoint record")
	}
	var data bytes.Buffer
	must(t, j.Export(&data))
	for _, marker := range []string{"left answer", "right answer", "schema_version"} {
		if !strings.Contains(data.String(), marker) {
			t.Errorf("export missing %q", marker)
		}
	}
	must(t, j.Close())
	items, warnings, err := List(dir)
	must(t, err)
	if len(items) != 1 || len(warnings) != 0 || items[0].Header.ID != id {
		t.Fatalf("index: %+v, warnings %v", items, warnings)
	}
	info, err := os.Stat(filepath.Join(dir, id+".jsonl"))
	must(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %v", info.Mode().Perm())
	}
	must(t, Delete(dir, id))
	items, _, err = List(dir)
	must(t, err)
	if len(items) != 0 {
		t.Fatal("deleted session is still indexed")
	}
}

func TestSessionIndexReadsFormattedRecordsAndIgnoresUncommittedTail(t *testing.T) {
	dir := t.TempDir()
	j, err := Create(dir, t.TempDir())
	must(t, err)
	complete(t, j, "检查中文会话", "完成")
	must(t, j.SetName("会话名称"))
	must(t, j.SetName("未提交的名称"))
	path := j.Path()
	must(t, j.Close())

	data, err := os.ReadFile(path)
	must(t, err)
	data = bytes.ReplaceAll(data, []byte(`"type":`), []byte(`"type" : `))
	must(t, os.WriteFile(path, bytes.TrimSuffix(data, []byte("\n")), 0600))
	items, warnings, err := List(dir)
	must(t, err)
	if len(warnings) != 0 || len(items) != 1 || items[0].Name != "会话名称" ||
		items[0].Preview != "检查中文会话" {
		t.Fatalf("index = %+v, warnings = %v", items, warnings)
	}
	j, err = Open(dir, j.Header.ID)
	must(t, err)
	defer j.Close()
	if j.Name() != items[0].Name {
		t.Fatalf("resumed name = %q, index = %q", j.Name(), items[0].Name)
	}
}

func TestSessionIndexRebuildsAndTracksRename(t *testing.T) {
	dir := t.TempDir()
	j, err := Create(dir, t.TempDir())
	must(t, err)
	defer j.Close()
	complete(t, j, "中文预览", "reply")
	check := func(name string) {
		t.Helper()
		items, warnings, err := List(dir)
		must(t, err)
		if len(warnings) != 0 || len(items) != 1 || items[0].Name != name || items[0].Preview != "中文预览" {
			t.Fatalf("index = %+v; warnings = %v", items, warnings)
		}
	}
	must(t, j.SetName("旧名称"))
	check("旧名称")
	check("旧名称")
	index := filepath.Join(dir, sessionIndexName)
	data, err := os.ReadFile(index)
	must(t, err)
	if bytes.Contains(data, []byte("中文预览")) || bytes.Contains(data, []byte("旧名称")) {
		t.Fatal("index contains conversation content")
	}
	must(t, j.SetName("新名称"))
	check("新名称")
	must(t, os.WriteFile(index, []byte("corrupt index"), 0600))
	check("新名称")
	check("新名称")
}

func TestJournalRepairAndRejectDamage(t *testing.T) {
	for _, name := range []string{"tail", "future", "older", "middle", "wrong parent", "duplicate ID"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			j, err := Create(dir, t.TempDir())
			must(t, err)
			complete(t, j, "question", "answer")
			record := j.entries[0]
			id := j.Header.ID
			must(t, j.Close())
			path := filepath.Join(dir, id+".jsonl")
			content, err := os.ReadFile(path)
			must(t, err)
			var damaged []byte
			switch name {
			case "tail":
				damaged = append(bytes.Clone(content), []byte(`{"half":`)...)
			case "future":
				damaged = bytes.Replace(content, []byte(`"schema_version":1`), []byte(`"schema_version":9`), 1)
			case "older":
				damaged = bytes.Replace(content, []byte(`"schema_version":1`), []byte(`"schema_version":0`), 1)
			case "middle":
				first, rest, _ := bytes.Cut(content, []byte("\n"))
				damaged = append(append(bytes.Clone(first), []byte("\ninvalid\n")...), rest...)
			case "wrong parent", "duplicate ID":
				if name == "duplicate ID" {
					record.Parent = j.head
				}
				wire, err := json.Marshal(record)
				must(t, err)
				damaged = append(append(bytes.Clone(content), wire...), '\n')
			}
			must(t, os.WriteFile(path, damaged, 0600))
			reopened, openErr := Open(dir, id)
			after, err := os.ReadFile(path)
			must(t, err)
			if name != "tail" {
				if openErr == nil || !bytes.Equal(damaged, after) {
					t.Fatalf("damage was accepted or changed: %v", openErr)
				}
				return
			}
			must(t, openErr)
			defer reopened.Close()
			backups, err := filepath.Glob(path + ".recovery-*.bak")
			must(t, err)
			if len(backups) != 1 || len(reopened.Notices) != 1 || !bytes.Equal(content, after) {
				t.Fatal("did not preserve and repair the tail")
			}
			backedUp, err := os.ReadFile(backups[0])
			must(t, err)
			if !bytes.Equal(backedUp, damaged) {
				t.Fatal("backup differs from original damaged bytes")
			}
		})
	}
}

func writeCalls(names ...string) model.Result {
	msg := model.Message{Role: model.Assistant}
	for _, name := range names {
		args, _ := json.Marshal(map[string]string{"path": name, "content": name})
		msg.Blocks = append(msg.Blocks, model.Block{Call: &model.ToolCall{ID: name, Name: "write", Arguments: args}})
	}
	return model.Result{Stop: model.StopTools, Message: msg}
}

func runWrites(ctx context.Context, j *Journal, observe agent.Observer, names ...string) error {
	registry, err := tools.Open(j.Header.Workspace, tools.Policy{Write: true})
	if err != nil {
		return err
	}
	defer registry.Close()
	client := fakeClient(func(_ context.Context, req model.Request) (model.Result, error) {
		if len(req.Messages) == 0 {
			return writeCalls(names...), nil
		}
		return assistant("done"), nil
	})
	runner := agent.Runner{
		Model: client, Tools: registry, Observe: observe,
		Limits: agent.Limits{Turns: 4, Calls: 8, OutputBytes: 8192, Duration: 10 * time.Second},
	}
	_, err = runner.Run(ctx, j.Header.ID, model.Request{Tools: registry.Definitions()})
	return err
}

func TestCrashProcess(t *testing.T) {
	id := os.Getenv("PIGO_CRASH_TEST_SESSION")
	if id == "" {
		return
	}
	j, err := Open(os.Getenv("PIGO_CRASH_TEST_DIR"), id)
	must(t, err)
	s := Service{Journal: j}
	must(t, s.Begin("create three files", j.Header.Workspace))
	must(t, runWrites(t.Context(), j, func(ctx context.Context, e agent.Event) error {
		if e.Type == agent.ToolFinished && e.ToolCallID == "two" {
			os.Exit(73)
		}
		return s.Observe(ctx, e)
	}, "one", "two", "three"))
	t.Fatal("crash point was not reached")
}

func TestRecoveryNeverReplaysTools(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	j, err := Create(dir, root)
	must(t, err)
	id := j.Header.ID
	must(t, j.Close())
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCrashProcess$")
	cmd.Env = append(os.Environ(), "PIGO_CRASH_TEST_SESSION="+id, "PIGO_CRASH_TEST_DIR="+dir)
	output, err := cmd.CombinedOutput()
	var exited *exec.ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != 73 {
		t.Fatalf("crash child: %v, %s", err, output)
	}
	// External changes after the interruption would be overwritten by a replay.
	must(t, os.WriteFile(filepath.Join(root, "two"), []byte("external change"), 0600))
	j, err = Open(dir, id)
	must(t, err)
	warnings, err := j.Recover()
	must(t, err)
	if len(warnings) != 2 || !strings.Contains(warnings[0], "outcome is unknown") || !strings.Contains(warnings[1], "before the tool started") {
		t.Fatalf("recovery warnings = %v", warnings)
	}
	history := j.Messages()
	if len(history) != 5 {
		t.Fatalf("recovered history length = %d", len(history))
	}
	for i, name := range []string{"one", "two", "three"} {
		got := history[2+i]
		want := model.ToolInterrupted
		if i == 0 {
			want = model.ToolOK
		}
		if got.Outcome == nil || got.Outcome.ID != name || got.Outcome.Status != want {
			t.Fatalf("unexpected recovery outcome: %+v", got.Outcome)
		}
	}
	one, err := os.ReadFile(filepath.Join(root, "one"))
	must(t, err)
	two, err := os.ReadFile(filepath.Join(root, "two"))
	must(t, err)
	_, err = os.Stat(filepath.Join(root, "three"))
	if !errors.Is(err, os.ErrNotExist) || string(one) != "one" || string(two) != "external change" {
		t.Fatal("recovery changed the workspace")
	}
	must(t, j.Close())
	j, err = Open(dir, id)
	must(t, err)
	defer j.Close()
	if again, err := j.Recover(); err != nil || len(again) != 0 {
		t.Fatalf("recovery was not idempotent: %v, %v", again, err)
	}
	complete(t, j, "followup", "resumed")
}

type failingWriter struct {
	durableWriter
	kind Kind
}

func (w failingWriter) Write(data []byte) (int, error) {
	if bytes.Contains(data, []byte(fmt.Sprintf(`"type":"%s"`, w.kind))) {
		return 0, errors.New("simulated disk write failure")
	}
	return w.durableWriter.Write(data)
}

func TestWriteFailuresGuardSideEffects(t *testing.T) {
	for _, kind := range []Kind{Intent, ToolResult} {
		t.Run(string(kind), func(t *testing.T) {
			dir, root := t.TempDir(), t.TempDir()
			j, err := Create(dir, root)
			must(t, err)
			j.writer = failingWriter{j.writer, kind}
			s := Service{Journal: j}
			must(t, s.Begin("create file", root))
			err = runWrites(t.Context(), j, s.Observe, "target")
			want := "tool was not started"
			if kind == ToolResult {
				want = "tool outcome is unknown"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("run error = %v", err)
			}
			_, fileErr := os.Stat(filepath.Join(root, "target"))
			if (kind == Intent && !errors.Is(fileErr, os.ErrNotExist)) || (kind == ToolResult && fileErr != nil) {
				t.Fatalf("unexpected side effect: %v", fileErr)
			}
			id := j.Header.ID
			must(t, j.Close())
			j, err = Open(dir, id)
			must(t, err)
			defer j.Close()
			warnings, err := j.Recover()
			must(t, err)
			if len(warnings) != 1 || (kind == ToolResult) != strings.Contains(warnings[0], "outcome is unknown") {
				t.Fatalf("recovery warnings = %v", warnings)
			}
		})
	}
}

func TestJournalRedactsKnownCredentials(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	j, err := Create(dir, root)
	must(t, err)
	defer j.Close()
	secret := "very-secret-key"
	s := Service{Journal: j, Secrets: []string{secret}}
	must(t, s.Begin("prompt "+secret, root))
	res := writeCalls("a")
	res.Message.Blocks[0].Call.Arguments = []byte(`{"path":"test","content":"very-secret-\u006bey"}`)
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &res.Message}))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.ToolStarted, ToolCallID: "a"}))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.ToolFinished, Outcome: &model.Outcome{ID: "a", Name: "write", Status: model.ToolOK, Output: secret}}))
	m := assistant("answer " + secret).Message
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &m}))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}))
	var out bytes.Buffer
	must(t, j.Export(&out))
	if text := out.String(); strings.Contains(text, "very-secret") || strings.Count(text, "[redacted]") < 4 {
		t.Fatal("credentials were not scrubbed before export")
	}
}

func TestJournalRestoresTurnUsage(t *testing.T) {
	dir := t.TempDir()
	j, err := Create(dir, t.TempDir())
	must(t, err)
	id := j.Header.ID
	complete(t, j, "before usage was stored", "old answer")

	s := Service{Journal: j}
	must(t, s.Begin("new question", j.Header.Workspace))
	msg := assistant("new answer").Message
	recorded := model.Usage{InputTokens: 900, OutputTokens: 67, TotalTokens: 967, CacheReadTokens: 768, CacheReported: true}
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &msg, Usage: &recorded}))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}))
	must(t, j.Close())

	j, err = Open(dir, id)
	must(t, err)
	defer j.Close()
	total, latest, seen := j.Usage()
	if !seen || total.InputTokens != 900 || total.OutputTokens != 67 || total.CacheReadTokens != 768 || latest != recorded {
		t.Fatalf("usage after reopen = %+v, latest = %+v, recorded = %t", total, latest, seen)
	}
}

func TestCopySessionKeepsOnlySelectedAncestry(t *testing.T) {
	workspace := t.TempDir()
	store := Store{Dir: t.TempDir()}
	original, err := store.Create(workspace)
	must(t, err)
	defer original.Close()
	must(t, original.RecordModel("fixture/model"))
	base := complete(t, original, "base prompt", "base answer")
	left := complete(t, original, "left prompt", "left answer")
	must(t, original.Branch(base))
	right := complete(t, original, "right prompt", "right answer")
	points, current := original.Checkpoints()
	if current != right || len(points) != 3 || points[1].Parent != base || points[2].Parent != base || points[1].ForkFrom != base {
		t.Fatalf("unexpected branch tree: %+v, current %s", points, current)
	}
	for _, test := range []struct{ through, want, other string }{
		{left, "left answer", "right answer"},
		{"", "right answer", "left answer"},
	} {
		copy, err := store.Copy(original, workspace, test.through, false)
		must(t, err)
		id := copy.Header.ID
		if id == original.Header.ID || copy.Path() == original.Path() {
			t.Fatal("copy did not create a separate session")
		}
		must(t, copy.Close())
		copy, err = store.Open(id)
		must(t, err)
		msg := transcript(copy.Messages())
		if !strings.Contains(msg, "base answer") || !strings.Contains(msg, test.want) || strings.Contains(msg, test.other) {
			t.Fatalf("incorrect copied ancestry: %s", msg)
		}
		must(t, copy.Close())
	}
}

func TestNavigateTreeRestoresUserLeaf(t *testing.T) {
	for _, summarize := range []bool{false, true} {
		t.Run(fmt.Sprintf("summary=%t", summarize), func(t *testing.T) {
			work, dir := t.TempDir(), t.TempDir()
			j, err := Create(dir, work)
			must(t, err)
			defer j.Close()
			parent := complete(t, j, "earlier turn", "earlier answer")
			must(t, (Service{Journal: j}).Begin("edit this leaf", work))
			leaf := j.Head()
			messages, err := j.BranchSummaryMessages(leaf)
			must(t, err)
			if len(messages) != 1 || messages[0].Blocks[0].Value != "edit this leaf" {
				t.Fatalf("wrong summary input: %+v", messages)
			}
			var draft Draft
			if summarize {
				draft, err = j.NavigateWithSummary(leaf, "carried leaf", nil)
				must(t, err)
				record := j.nodes[j.Head()]
				if record.Kind != BranchSummary || record.Parent != parent || record.SwitchFrom != leaf {
					t.Fatalf("wrong summary position: %+v", record)
				}
			} else {
				draft, err = j.NavigateTree(leaf)
				must(t, err)
				if j.Head() != parent {
					t.Fatalf("navigation stayed at %s, want %s", j.Head(), parent)
				}
			}
			if draft.Text != "edit this leaf" || strings.Contains(transcript(j.Messages()), draft.Text) {
				t.Fatalf("user leaf should be an editable draft: %+v", draft)
			}
			head := j.Head()
			must(t, j.Close())
			reopened, err := Open(dir, j.Header.ID)
			must(t, err)
			defer reopened.Close()
			if reopened.Head() != head {
				t.Fatalf("reopen head = %s, want %s", reopened.Head(), head)
			}
		})
	}
}

func TestBranchSummaryPreservesTranscriptBudget(t *testing.T) {
	var sent model.Request
	summarizer := Context{
		Window:           512,
		ProjectReference: strings.Repeat("扩展参考资料", 100),
		Selection: model.Selection{
			Model: model.Metadata{ID: "fixture"},
			Client: fakeClient(func(_ context.Context, request model.Request) (model.Result, error) {
				sent = request
				return assistant("summary"), nil
			}),
		},
	}
	messages := []model.Message{
		{Role: model.User, Blocks: []model.Block{{Value: "abandoned prompt"}}},
		assistant("abandoned answer").Message,
	}
	_, _, err := summarizer.SummarizeBranch(t.Context(), messages, 80)
	must(t, err)
	if len(sent.Messages) != 2 || !strings.Contains(sent.Messages[1].Blocks[0].Value, "abandoned prompt") ||
		!strings.Contains(sent.Messages[1].Blocks[0].Value, "abandoned answer") {
		t.Fatalf("oversized reference displaced branch history: %+v", sent.Messages)
	}
}
