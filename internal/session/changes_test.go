package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/tools"
)

func TestChangeCheckpointSurvivesMissingToolResult(t *testing.T) {
	workspace := t.TempDir()
	path := filepath.Join(workspace, "测试 文件.txt")
	must(t, os.WriteFile(path, []byte("user lines\nbefore\n"), 0600))
	store := Store{Dir: t.TempDir()}
	j, err := store.Create(workspace)
	must(t, err)
	id := j.Header.ID
	service := Service{Journal: j}
	runID := strings.Repeat("A", 26)
	call := model.ToolCall{ID: "edit-once", Name: "edit", Arguments: []byte(`{"path":"测试 文件.txt","old_text":"before","new_text":"after"}`)}
	must(t, service.Begin("edit the file", workspace))
	assistant := model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}}
	must(t, service.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, RunID: runID, Message: &assistant}))
	registry, err := tools.Open(workspace, tools.Policy{Write: true})
	must(t, err)
	defer registry.Close()
	action, outcome := registry.Prepare(t.Context(), call)
	if action.Change == nil || action.Apply == nil {
		t.Fatalf("cannot prepare edit: %+v", outcome)
	}
	must(t, service.Observe(t.Context(), agent.Event{Type: agent.ToolStarted, RunID: runID, ToolCallID: call.ID}))
	must(t, service.RecordFileChange(workspace, runID, call.ID, *action.Change))
	if result := action.Apply(t.Context()); result.Status != model.ToolOK {
		t.Fatalf("apply edit: %+v", result)
	}
	// Simulate a process ending after the write but before recording the result.
	must(t, j.Close())
	reopened, err := store.Open(id)
	must(t, err)
	defer reopened.Close()
	_, err = reopened.Recover()
	must(t, err)
	changes, err := reopened.Changes()
	must(t, err)
	if len(changes) != 1 || changes[0].Status != "unknown" {
		t.Fatalf("interrupted change: %+v", changes)
	}
	checkpoint, err := reopened.Change(changes[0].ID)
	must(t, err)
	restored, err := tools.UndoFileChange(t.Context(), workspace, checkpoint.File)
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	if !restored || string(data) != "user lines\nbefore\n" {
		t.Fatalf("undo lost the preimage: %q", data)
	}
}
