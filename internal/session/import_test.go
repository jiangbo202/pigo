package session

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestNativeImportPreservesBranchesAndNames(t *testing.T) {
	dir := t.TempDir()
	source, err := Create(dir, dir)
	must(t, err)
	defer source.Close()
	first := complete(t, source, "第一条", "first")
	complete(t, source, "left", "left answer")
	must(t, source.Branch(first))
	complete(t, source, "right", "right answer")
	tree := source.Tree("user")
	must(t, source.LabelEntry(tree[0].ID, "起点"))
	must(t, source.SetName("导入测试"))
	var data bytes.Buffer
	must(t, source.Export(&data))
	store := Store{Dir: t.TempDir(), Flat: true}
	imported, err := store.Import(bytes.NewReader(data.Bytes()), dir)
	must(t, err)
	id := imported.Header.ID
	if id == source.Header.ID || imported.Name() != "导入测试" || len(imported.Tree("labeled")) != 1 {
		t.Fatal("import lost metadata")
	}
	if history := transcript(imported.Messages()); strings.Contains(history, "left answer") || !strings.Contains(history, "right answer") {
		t.Fatal("wrong imported branch")
	}
	must(t, imported.Close())
	imported, err = store.Open(id)
	must(t, err)
	defer imported.Close()
	must(t, imported.Branch(first))
	if history := transcript(imported.Messages()); strings.Contains(history, "right answer") || !strings.Contains(history, "first") {
		t.Fatal("imported ancestry invalid")
	}
}

func TestPiImportPreservesToolResultsImagesAndBranches(t *testing.T) {
	var imageBytes bytes.Buffer
	must(t, png.Encode(&imageBytes, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	imagePart := map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(imageBytes.Bytes())}
	entries := []map[string]any{
		{"type": "session", "version": 3, "id": "pi-id", "cwd": "/old", "timestamp": "2026-01-01T00:00:00Z"},
		{"type": "model_change", "id": "m", "parentId": nil, "provider": "deepseek", "modelId": "deepseek-flash"},
		{"type": "message", "id": "u", "parentId": "m", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "看图"}, imagePart}}},
		{"type": "message", "id": "a", "parentId": "u", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "toolCall", "id": "call", "name": "read", "arguments": map[string]any{"path": "photo.png"}}}}},
		{"type": "message", "id": "r", "parentId": "a", "message": map[string]any{"role": "toolResult", "toolCallId": "call", "toolName": "read", "content": []any{map[string]any{"type": "text", "text": "already read"}, imagePart}}},
		{"type": "message", "id": "done", "parentId": "r", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "left reply"}}}},
		{"type": "message", "id": "other", "parentId": "u", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "right reply"}}}},
	}
	var data bytes.Buffer
	for _, entry := range entries {
		must(t, json.NewEncoder(&data).Encode(entry))
	}
	store := Store{Dir: t.TempDir(), Flat: true}
	j, err := store.Import(&data, t.TempDir())
	must(t, err)
	defer j.Close()
	if j.PreferredModel() != "deepseek/deepseek-flash" {
		t.Fatal("imported model lost")
	}
	history := transcript(j.Messages())
	if !strings.Contains(history, "right reply") || strings.Contains(history, "left reply") {
		t.Fatalf("wrong Pi branch: %s", history)
	}
	var toolNode string
	for _, item := range j.Tree("all") {
		if item.Kind == ToolResult {
			toolNode = item.ID
		}
	}
	if toolNode == "" {
		t.Fatal("completed tool result lost")
	}
	must(t, j.Branch(toolNode))
	images := 0
	results := 0
	for _, message := range j.Messages() {
		if message.Outcome != nil {
			results++
			if message.Outcome.Output != "already read" {
				t.Fatal("historical tool result changed")
			}
		}
		for _, block := range message.Blocks {
			if block.Image != nil {
				images++
			}
		}
	}
	if results != 1 || images != 2 {
		t.Fatalf("result/image snapshots lost: %d/%d", results, images)
	}
}

func TestMessageBranchClosesPendingToolsWithoutExecuting(t *testing.T) {
	j := NewMemory(t.TempDir())
	svc := Service{Journal: j}
	must(t, svc.Begin("work", j.Header.Workspace))
	call := model.ToolCall{ID: "pending", Name: "write", Arguments: json.RawMessage(`{"path":"never","content":"never"}`)}
	msg := model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: &call}}}
	must(t, j.append(Record{Kind: Assistant, Message: &msg}))
	assistantID := j.Head()
	_, err := j.Recover()
	must(t, err)
	must(t, j.Branch(assistantID))
	if j.pos.running {
		t.Fatal("selected message left a running journal")
	}
	messages := j.Messages()
	if messages[len(messages)-1].Outcome == nil || messages[len(messages)-1].Outcome.Status != model.ToolInterrupted {
		t.Fatal("pending tool was not safely closed")
	}
}
