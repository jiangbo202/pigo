package session

import (
	"os"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
)

func TestSearchReadsActiveBranchWithoutRepairingJournal(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	workspace := t.TempDir()
	j, err := store.Create(workspace)
	must(t, err)
	defer j.Close()
	s := Service{Journal: j}
	must(t, s.Begin("first prompt", workspace))
	call := model.ToolCall{ID: "read-test", Name: "read", Arguments: []byte(`{"path":"测试 文件.go"}`)}
	msg := model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}, Reasoning: "PrivateReasoning"}
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &msg}))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.ToolStarted, ToolCallID: call.ID, ToolName: call.Name}))
	outcome := model.Outcome{ID: call.ID, Name: call.Name, Status: model.ToolOK,
		Output: strings.Repeat("较早内容", 50) + " 测试 文件.go\nErrSnapshot"}
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.ToolFinished, ToolCallID: call.ID, ToolName: call.Name, Outcome: &outcome}))
	toolID := j.Head()
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Canceled}))
	branchPoint := j.Head()
	must(t, s.Begin("OnlyOnOtherBranch", workspace))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Canceled}))
	must(t, j.Branch(branchPoint))
	must(t, j.append(Record{Kind: Summary, Compaction: &Compaction{
		Version: 2, From: j.chain()[0].ID, Through: toolID, Model: "fake/model", Text: "Earlier findings",
	}}))
	file, err := os.OpenFile(j.Path(), os.O_WRONLY|os.O_APPEND, 0)
	must(t, err)
	_, err = file.WriteString(`{"incomplete":`)
	must(t, err)
	must(t, file.Close())
	items, _, err := store.List(workspace)
	must(t, err)

	hits, skipped := Search(t.Context(), items, "测试 文件.go errsnapshot", 5)
	if skipped != 0 || len(hits) != 1 || hits[0].MessageID != toolID || hits[0].Kind != ToolResult ||
		!strings.Contains(hits[0].Excerpt, "测试 文件.go ErrSnapshot") {
		t.Fatalf("hits = %+v, skipped = %d", hits, skipped)
	}
	for _, query := range []string{"OnlyOnOtherBranch", "PrivateReasoning"} {
		if hits, _ := Search(t.Context(), items, query, 5); len(hits) != 0 {
			t.Fatalf("unexpected hits for %q: %+v", query, hits)
		}
	}
	data, err := os.ReadFile(j.Path())
	must(t, err)
	if !strings.HasSuffix(string(data), `{"incomplete":`) {
		t.Fatal("history search repaired the journal")
	}
}
