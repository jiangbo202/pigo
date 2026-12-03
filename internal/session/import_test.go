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
		{"type": "message", "id": "s", "parentId": "m", "message": map[string]any{"role": "system", "content": "Original prompt", "sections": map[string]any{"cwd": "/old", "note": "first"}, "toolsAdded": []model.Tool{{Name: "read"}}}},
		{"type": "message", "id": "u", "parentId": "s", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "看图"}, imagePart}}},
		{"type": "message", "id": "a", "parentId": "u", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "toolCall", "id": "call", "name": "read", "arguments": map[string]any{"path": "photo.png"}}}}},
		{"type": "message", "id": "r", "parentId": "a", "message": map[string]any{"role": "toolResult", "toolCallId": "call", "toolName": "read", "details": map[string]any{"width": 2}, "content": []any{map[string]any{"type": "text", "text": "already read"}, imagePart}}},
		{"type": "message", "id": "done", "parentId": "r", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "left reply"}}}},
		{"type": "message", "id": "update", "parentId": "u", "message": map[string]any{"role": "system", "content": "", "sections": map[string]any{"cwd": nil, "note": "second"}, "toolsRemoved": []model.Tool{{Name: "read"}}, "toolsAdded": []model.Tool{{Name: "screen"}}}},
		{"type": "message", "id": "other", "parentId": "update", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "right reply"}}}},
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
	updated := j.LatestPromptSnapshot()
	if updated == nil || updated.Prompt != "Original prompt" || len(updated.Sections) != 1 || updated.Sections[0].Text != "second" ||
		len(updated.Tools) != 1 || updated.Tools[0].Name != "screen" {
		t.Fatalf("Pi system delta not applied on the active branch: %+v", updated)
	}
	history := transcript(j.Messages())
	if !strings.Contains(history, "right reply") || strings.Contains(history, "left reply") || strings.Contains(history, "Original prompt") {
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
	old := j.LatestPromptSnapshot()
	if old == nil || len(old.Sections) != 2 || len(old.Tools) != 1 || old.Tools[0].Name != "read" {
		t.Fatalf("Pi system delta leaked across branches: %+v", old)
	}
	images := 0
	results := 0
	for _, message := range j.Messages() {
		if message.Outcome != nil {
			results++
			if message.Outcome.Output != "already read" || len(message.Outcome.Images) != 1 || string(message.Outcome.Details) != `{"width":2}` {
				t.Fatal("historical tool result lost its image or details")
			}
			images += len(message.Outcome.Images)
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

func TestPiImportPreservesContextEditsAndCompactionBoundary(t *testing.T) {
	const history = `{"type":"session","version":3,"id":"fixture"}
{"type":"message","id":"old","message":{"role":"user","content":"original old prompt"}}
{"type":"message","id":"ans","parentId":"old","message":{"role":"assistant","content":[{"type":"text","text":"original old answer"}]}}
{"type":"message","id":"keep","parentId":"ans","message":{"role":"user","content":"retained question"}}
{"type":"message","id":"calls","parentId":"keep","message":{"role":"assistant","content":[{"type":"toolCall","id":"a","name":"read","arguments":{"path":"a"}},{"type":"toolCall","id":"b","name":"read","arguments":{"path":"b"}}]}}
{"type":"message","id":"r1","parentId":"calls","message":{"role":"toolResult","toolCallId":"a","toolName":"read","content":"hidden tool output"}}
{"type":"message","id":"r2","parentId":"r1","message":{"role":"toolResult","toolCallId":"b","toolName":"read","content":"original tool output"}}
{"type":"context_edit","id":"omit","parentId":"r2","targetId":"r1","replacement":null}
{"type":"context_edit","id":"edit","parentId":"omit","targetId":"r2","replacement":{"content":"updated tool output"}}
{"type":"compaction","id":"c","parentId":"edit","summary":"earlier work summarized","firstKeptEntryId":"KEEP_ID"}
{"type":"message","id":"reply","parentId":"c","message":{"role":"assistant","content":[{"type":"text","text":"later reply"}]}}
`
	for _, keep := range []string{"keep", "c"} {
		t.Run(keep, func(t *testing.T) {
			store := Store{Dir: t.TempDir(), Flat: true}
			j, err := store.Import(strings.NewReader(strings.Replace(history, "KEEP_ID", keep, 1)), t.TempDir())
			must(t, err)
			id := j.Header.ID
			var originalNode string
			for _, record := range j.ConversationRecords() {
				if record.Outcome != nil && record.Outcome.Output == "original tool output" {
					originalNode = record.ID
				}
			}
			if originalNode == "" {
				t.Fatal("original tool result was lost")
			}
			must(t, j.Close())
			j, err = store.Open(id)
			must(t, err)
			defer j.Close()
			messages := j.Messages()
			text := transcript(messages)
			if !strings.Contains(text, "earlier work summarized") || !strings.Contains(text, "later reply") ||
				strings.Contains(text, "original old") || strings.Contains(text, "hidden tool output") || strings.Contains(text, "original tool output") {
				t.Fatalf("wrong context after import and reopen: %s", text)
			}
			if keep == "keep" {
				if len(messages) != 5 || messages[2].Blocks[0].Call.ID != "b" || len(messages[2].Blocks) != 1 ||
					messages[3].Outcome.ID != "b" || messages[3].Outcome.Output != "updated tool output" {
					t.Fatalf("tool call and result mismatch: %s", text)
				}
			} else if len(messages) != 2 {
				t.Fatalf("retain-none compaction resurrected earlier messages: %s", text)
			}
			must(t, j.Branch(originalNode))
			if text := transcript(j.Messages()); !strings.Contains(text, "original tool output") || !strings.Contains(text, "hidden tool output") || strings.Contains(text, "updated tool output") {
				t.Fatalf("edits leaked to the original branch: %s", text)
			}
		})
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

func TestLegacyToolResultImagesStayWithTheirCall(t *testing.T) {
	image := &model.Image{MediaType: "image/png", Data: []byte("legacy")}
	messages := project([]Record{{Kind: ToolResult, CallID: "call", ToolName: "screen",
		Outcome: &model.Outcome{Status: model.ToolOK, Output: "original"},
		Message: &model.Message{Role: model.User, Blocks: []model.Block{{Value: "legacy caption"}, {Image: image}}},
	}}, nil)
	if len(messages) != 1 || messages[0].Role != model.ToolResult || messages[0].Outcome.ID != "call" ||
		len(messages[0].Outcome.Images) != 1 || messages[0].Outcome.Output != "original" {
		t.Fatalf("unexpected projection of legacy tool result: %+v", messages)
	}
	plain := (Context{}).messagesForModel(append([]model.Message(nil), messages...))
	if len(plain[0].Outcome.Images) != 0 || !strings.Contains(plain[0].Outcome.Output, "omitted") || len(messages[0].Outcome.Images) != 1 {
		t.Fatal("text-only projection should omit images while preserving stored results")
	}
}
