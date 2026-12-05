package session

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
)

func TestSessionPublishDiscardsPartialJournal(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	workspace := t.TempDir()
	failure := errors.New("failed to populate journal")
	journal, err := store.publish(workspace, func(target *Journal) error {
		if err := (Service{Journal: target}).Begin("first message", workspace); err != nil {
			return err
		}
		items, warnings, err := store.List(workspace)
		if err != nil || len(warnings) != 0 || len(items) != 0 {
			t.Errorf("partially written session is visible: %v, %v, %v", items, warnings, err)
		}
		return failure
	})
	if journal != nil || !errors.Is(err, failure) {
		t.Fatalf("publish returned journal %v and error %v", journal, err)
	}
	entries, err := os.ReadDir(store.workspaceDir(workspace))
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed publish left files: %v, %v", entries, err)
	}
}

func TestPiImportRejectsUnresolvedCompactionBoundary(t *testing.T) {
	const history = `{"type":"session","version":3,"id":"fixture"}
{"type":"message","id":"u","message":{"role":"user","content":"retained content"}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"done"}}
{"type":"compaction","id":"c","parentId":"a","summary":"summary","firstKeptEntryId":"unknown"}`
	j, err := (Store{Dir: t.TempDir(), Flat: true}).Import(strings.NewReader(history), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "firstKeptEntryId") {
		if j != nil {
			j.Close()
		}
		t.Fatalf("want unresolved compaction boundary, got %v", err)
	}
}

func TestContextEditRejectsCompactedMessage(t *testing.T) {
	j := NewMemory(t.TempDir())
	end := complete(t, j, "original first", "answer")
	first := j.Tree("user")[0].ID
	complete(t, j, "second", "second answer")
	must(t, j.append(Record{Kind: Summary, Compaction: &Compaction{Version: 1, From: first, Through: end, Model: "fake/model", Text: "original first"}}))
	replacement := &model.Message{Blocks: []model.Block{{Value: "corrected first"}}}
	if err := j.EditContext(first, replacement); err == nil || !strings.Contains(err.Error(), "already compacted") {
		t.Fatalf("want compacted-message error, got %v", err)
	}
}

func TestCopyRetainsLabelsOnCopiedAncestry(t *testing.T) {
	workspace := t.TempDir()
	j := NewMemory(workspace)
	complete(t, j, "first", "answer")
	target := j.Tree("user")[0].ID
	must(t, j.LabelEntry(target, "label"))
	copy, err := (Store{}).Copy(j, workspace, "", true)
	must(t, err)
	if len(copy.Tree("labeled")) != 1 {
		t.Fatal("copy dropped a label for a copied message")
	}
}

func TestForkRestoresImageOnlyDraft(t *testing.T) {
	workspace := t.TempDir()
	j := NewMemory(workspace)
	must(t, (Service{Journal: j}).BeginBlocks([]model.Block{{Image: &model.Image{MediaType: "image/png", Data: []byte("fixture")}}}, workspace))
	target := j.Head()
	_, draft, err := j.ForkPoint(target)
	must(t, err)
	if draft.Text != "" || len(draft.Images) != 1 || string(draft.Images[0].Image.Data) != "fixture" {
		t.Fatalf("wrong image-only draft: %+v", draft)
	}
}

func TestPiToolResultImportRetainsDuration(t *testing.T) {
	const history = `{"type":"session","version":3,"id":"fixture"}
{"type":"message","id":"u","message":{"role":"user","content":"hello"}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":[{"type":"toolCall","id":"x","name":"read","arguments":{}}]}}
{"type":"message","id":"r","parentId":"a","message":{"role":"toolResult","toolCallId":"x","toolName":"read","content":"ok","durationMs":123}}`
	j, err := (Store{Dir: t.TempDir(), Flat: true}).Import(strings.NewReader(history), t.TempDir())
	must(t, err)
	defer j.Close()
	for _, m := range j.Messages() {
		if m.Outcome != nil && m.Outcome.DurationMS == 123 {
			return
		}
	}
	t.Fatal("valid tool duration was lost on import")
}

func TestPiImportLabelsAssistantRatherThanRunEnd(t *testing.T) {
	const history = `{"type":"session","version":3,"id":"fixture"}
{"type":"message","id":"u","message":{"role":"user","content":"hello"}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"done"}}
{"type":"label","id":"l","parentId":"a","targetId":"a","label":"answer"}`
	j, err := (Store{Dir: t.TempDir(), Flat: true}).Import(strings.NewReader(history), t.TempDir())
	must(t, err)
	defer j.Close()
	for _, item := range j.Tree("labeled") {
		if item.Kind == Assistant && item.Label == "answer" {
			return
		}
	}
	t.Fatal("assistant label ended up on the synthetic run_end")
}

func TestContextEditRejectsChangedToolArguments(t *testing.T) {
	dir := t.TempDir()
	j := NewMemory(dir)
	must(t, (Service{Journal: j}).Begin("test", dir))
	old := &model.ToolCall{ID: "x", Name: "read", Arguments: []byte(`{"path":"a.txt"}`)}
	must(t, j.append(Record{Kind: Assistant, Message: &model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: old}}}}))
	id := j.Head()
	must(t, j.append(Record{Kind: Intent, CallID: "x"}))
	must(t, j.append(Record{Kind: ToolResult, CallID: "x", ToolName: "read", Outcome: &model.Outcome{Status: model.ToolOK, Output: "content of a.txt"}}))
	_, err := j.Recover()
	must(t, err)
	changed := &model.ToolCall{ID: "x", Name: "read", Arguments: []byte(`{"path":"b.txt"}`)}
	edit := &model.Message{Blocks: []model.Block{{Call: changed}}}
	if err := j.EditContext(id, edit); err == nil || !strings.Contains(err.Error(), "tool call arguments") {
		t.Fatalf("want tool-arguments error, got %v", err)
	}
	// Legacy edits remain loadable, but changed calls and their results no longer enter model context.
	must(t, j.append(Record{Kind: ContextEdit, TargetID: id, Message: edit}))
	if projected := transcript(j.Messages()); strings.Contains(projected, "b.txt") || strings.Contains(projected, "content of a.txt") {
		t.Fatalf("legacy edit leaked an unrelated call or result: %s", projected)
	}
}

func TestBranchSummarySwitchIsAtomicOnWriteFailure(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	j, err := Create(dir, work)
	must(t, err)
	first := complete(t, j, "first", "first answer")
	current := complete(t, j, "second", "second answer")
	j.writer = failingWriter{j.writer, BranchSummary}
	if _, err := j.NavigateWithSummary(first, "carry progress", nil); err == nil || j.Head() != current {
		t.Fatalf("failed summary changed head to %s, err %v", j.Head(), err)
	}
	id := j.Header.ID
	must(t, j.Close())
	j, err = Open(dir, id)
	must(t, err)
	defer j.Close()
	if j.Head() != current {
		t.Fatal("failed branch switch survived reopen")
	}
	_, err = j.NavigateWithSummary(first, "carry progress", nil)
	must(t, err)
	if got := transcript(j.Messages()); !strings.Contains(got, "carry progress") || strings.Contains(got, "second answer") {
		t.Fatalf("wrong summary branch: %s", got)
	}
}

func TestJournalReservesRecoverySpaceBeforeToolStarts(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	j, err := Create(dir, work)
	must(t, err)
	defer j.Close()
	s := Service{Journal: j}
	must(t, s.Begin("tool task", work))
	call := model.ToolCall{ID: "one", Name: "read", Arguments: []byte(`{}`)}
	must(t, j.append(Record{Kind: Assistant, Message: &model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}}}))
	j.size = maxJournal - 2048
	err = s.Observe(t.Context(), agent.Event{Type: agent.ToolStarted, ToolCallID: call.ID})
	if !errors.Is(err, errStorageLimit) || j.pos.intent {
		t.Fatalf("tool can start without space to store its result: %v", err)
	}
	_, err = j.Recover()
	must(t, err)
	if j.pos.running {
		t.Fatal("run was not recoverable")
	}
}

func TestOversizedToolResultRetainsFinalStatus(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	j, err := Create(dir, work)
	must(t, err)
	defer j.Close()
	s := Service{Journal: j}
	must(t, s.Begin("tool task", work))
	call := model.ToolCall{ID: "one", Name: "read", Arguments: []byte(`{}`)}
	must(t, j.append(Record{Kind: Assistant, Message: &model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}}}))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.ToolStarted, ToolCallID: call.ID}))
	out := model.Outcome{ID: call.ID, Name: call.Name, Status: model.ToolOK, Output: strings.Repeat("x", maxRecord)}
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.ToolFinished, Outcome: &out}))
	persisted := j.nodes[j.Head()].Outcome
	if persisted.Status != model.ToolOK || !persisted.Truncated || j.pos.intent {
		t.Fatalf("tool status was lost: %+v", persisted)
	}
}

func TestLegacyFullJournalCanWriteRecoveryTail(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	j, err := Create(dir, work)
	must(t, err)
	defer j.Close()
	s := Service{Journal: j}
	must(t, s.Begin("task", work))
	call := model.ToolCall{ID: "one", Name: "read", Arguments: []byte(`{}`)}
	must(t, j.append(Record{Kind: Assistant, Message: &model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}}}))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.ToolStarted, ToolCallID: call.ID}))
	j.size = maxJournal
	if _, err := j.Recover(); err != nil || j.pos.running || j.size <= maxJournal {
		t.Fatalf("legacy journal failed to recover: size=%d running=%t err=%v", j.size, j.pos.running, err)
	}
	if err := s.Begin("another task", work); !errors.Is(err, errStorageLimit) {
		t.Fatalf("recovery tail allowed regular journal growth: %v", err)
	}
}
