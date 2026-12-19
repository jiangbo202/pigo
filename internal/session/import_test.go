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

func TestPiImportPreservesSummaryUsageInHTML(t *testing.T) {
	const history = `{"type":"session","version":3,"id":"fixture"}
{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"中文会话"}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"原始回复","usage":{"input":11,"output":4,"cacheRead":2,"cacheWrite":3,"cost":{"total":0}}}}
{"type":"compaction","id":"c","parentId":"a","firstKeptEntryId":"c","summary":"压缩摘要","tokensBefore":1000,"usage":{"input":10,"output":20,"cacheRead":30,"cacheWrite":40,"totalTokens":105,"cost":{"total":0.0012}}}
{"type":"compaction","id":"old","parentId":"c","firstKeptEntryId":"old","summary":"旧分支记录","tokensBefore":2000}
{"type":"branch_summary","id":"b","parentId":"c","fromId":"old","summary":"分支摘要","usage":{"input":5,"output":6,"cacheRead":7,"cacheWrite":8,"totalTokens":26,"cost":{"total":0.0003}}}
`
	store := Store{Dir: t.TempDir(), Flat: true}
	j, err := store.Import(strings.NewReader(history), t.TempDir())
	must(t, err)
	id := j.Header.ID
	must(t, j.Close())
	j, err = store.Open(id)
	must(t, err)
	defer j.Close()

	var reply, compact, previous, branch *Record
	for _, rec := range j.entries {
		switch {
		case rec.Kind == Assistant:
			reply = &rec
		case rec.Kind == Summary && rec.Compaction.Text == "压缩摘要":
			compact = &rec
		case rec.Kind == Summary && rec.Compaction.Text == "旧分支记录":
			previous = &rec
		case rec.Kind == BranchSummary:
			branch = &rec
		}
	}
	if reply == nil || reply.Usage == nil || reply.Usage.TotalTokens != 20 ||
		reply.Usage.EstimatedCostUSD == nil || *reply.Usage.EstimatedCostUSD != 0 {
		t.Fatalf("assistant total fallback or known zero cost was not preserved: %+v", reply)
	}
	if compact == nil || compact.Usage == nil || compact.Usage.TotalTokens != 105 ||
		compact.Usage.EstimatedCostUSD == nil || *compact.Usage.EstimatedCostUSD != 0.0012 {
		t.Fatalf("compaction usage was not preserved: %+v", compact)
	}
	if previous == nil || previous.Usage != nil {
		t.Fatalf("legacy compaction should have unknown usage: %+v", previous)
	}
	if branch == nil || branch.Usage == nil || branch.Usage.TotalTokens != 26 ||
		branch.Usage.EstimatedCostUSD == nil || *branch.Usage.EstimatedCostUSD != 0.0003 {
		t.Fatalf("branch summary usage was not preserved: %+v", branch)
	}

	var html bytes.Buffer
	must(t, j.ExportHTML(&html))
	for _, want := range []string{
		"<dt>Total tokens</dt><dd>151</dd>",
		"<dt>Input tokens (including cache)</dt><dd>116</dd>",
		"<dt>Output tokens</dt><dd>30</dd>",
		"<dt>Cache read tokens</dt><dd>39</dd>",
		"<dt>Cache write tokens</dt><dd>51</dd>",
		"<dt>Estimated token cost</dt><dd>~$0.0015 (partial)</dd>",
		"分支摘要",
	} {
		if !strings.Contains(html.String(), want) {
			t.Errorf("export missing %q", want)
		}
	}
	if strings.Contains(html.String(), "旧分支记录") {
		t.Fatal("export included the unselected compaction in the conversation body")
	}
}

func TestPiImportCountsExtensionCacheWarmingAndToolUsageOnce(t *testing.T) {
	const history = `{"type":"session","version":3,"id":"fixture"}
{"type":"usage","id":"warm","parentId":null,"kind":"cache_warm","provider":"anthropic","model":"fixture","usage":{"input":8,"output":0,"cacheRead":80,"cacheWrite":12,"totalTokens":100,"cost":{"total":0.01}}}
{"type":"message","id":"u","parentId":"warm","message":{"role":"user","content":"中文会话"}}
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":[{"type":"toolCall","id":"x","name":"read","arguments":{"path":"x"}},{"type":"toolCall","id":"y","name":"read","arguments":{"path":"y"}}],"usage":{"input":10,"output":5,"cacheRead":2,"cacheWrite":3,"totalTokens":20,"cost":{"total":0.001}}}}
{"type":"usage","id":"warm2","parentId":"a","kind":"cache_warm","provider":"anthropic","model":"fixture","usage":{"input":8,"output":0,"cacheRead":80,"cacheWrite":12,"totalTokens":100,"cost":{"total":0.01}}}
{"type":"usage","id":"sub1","parentId":"warm2","kind":"subagent","provider":"subagent-provider","model":"subagent-model","note":"child request","usage":{"input":10,"output":20,"cacheRead":30,"cacheWrite":40,"totalTokens":100,"cost":{"total":0.012}}}
{"type":"message","id":"r","parentId":"sub1","message":{"role":"toolResult","toolCallId":"x","toolName":"read","content":"已记录用量的工具结果","usage":{"input":30,"output":7,"cacheRead":20,"cacheWrite":4,"totalTokens":61,"cost":{"total":0.003}}}}
{"type":"message","id":"r2","parentId":"r","message":{"role":"toolResult","toolCallId":"y","toolName":"read","content":"普通工具结果"}}
{"type":"message","id":"done","parentId":"r2","message":{"role":"assistant","content":"最终回复","usage":{"input":14,"output":6,"cacheRead":4,"cacheWrite":1,"totalTokens":25,"cost":{"total":0.002}}}}
{"type":"usage","id":"extra","parentId":"done","kind":"vendor:aux-scan","provider":"fixture","model":"aux","usage":{"input":4,"output":2,"cacheRead":6,"cacheWrite":0,"totalTokens":12,"cost":{"total":0.004}}}
{"type":"usage","id":"sub2","parentId":"warm","kind":"subagent","provider":"subagent-provider","model":"subagent-model","note":"child request","usage":{"input":10,"output":20,"cacheRead":30,"cacheWrite":40,"totalTokens":100,"cost":{"total":0.012}}}
{"type":"usage","id":"warm3","parentId":"sub2","kind":"cache_warm","provider":"anthropic","model":"fixture","usage":{"input":8,"output":0,"cacheRead":80,"cacheWrite":12,"totalTokens":100,"cost":{"total":0.01}}}
{"type":"custom","id":"back","parentId":"extra","customType":"fixture"}
`
	store := Store{Dir: t.TempDir(), Flat: true}
	workspace := t.TempDir()
	j, err := store.Import(strings.NewReader(history), workspace)
	must(t, err)
	var data bytes.Buffer
	must(t, j.Export(&data))
	must(t, j.Close())
	j, err = store.Import(&data, workspace)
	must(t, err)
	defer j.Close()

	usage := j.UsageSummary()
	if usage.Total.TotalTokens != 618 || usage.Total.InputTokens != 558 || usage.Total.OutputTokens != 60 ||
		usage.Total.CacheReadTokens != 332 || usage.Total.CacheWriteTokens != 124 || usage.Latest.TotalTokens != 25 ||
		usage.CostLabel() != "~$0.0640" {
		t.Fatalf("unexpected imported usage: %+v", usage)
	}
	categories := make(map[string]int)
	for _, record := range j.entries {
		if record.Kind == UsageEntry {
			categories[record.Value]++
		}
	}
	if categories["subagent"] != 2 || categories["vendor:aux-scan"] != 1 || len(categories) != 2 {
		t.Fatalf("unexpected imported extension usage categories: %v", categories)
	}
	if messages := j.Messages(); len(messages) != 5 || messages[2].Outcome == nil || messages[3].Outcome == nil {
		t.Fatalf("usage records disrupted the conversation or pending tools: %s", transcript(messages))
	}
	for _, entry := range j.Tree("all") {
		if entry.Kind == CacheWarm || entry.Kind == UsageEntry {
			t.Fatal("a usage record appeared in the conversation tree")
		}
	}
	var html bytes.Buffer
	must(t, j.ExportHTML(&html))
	for _, want := range []string{
		"<dt>Total tokens</dt><dd>618</dd>",
		"<dt>Input tokens (including cache)</dt><dd>558</dd>",
		"<dt>Output tokens</dt><dd>60</dd>",
		"<dt>Cache read tokens</dt><dd>332</dd>",
		"<dt>Cache write tokens</dt><dd>124</dd>",
		"<dt>Estimated token cost</dt><dd>~$0.0640</dd>",
		"已记录用量的工具结果", "普通工具结果", "最终回复",
	} {
		if !strings.Contains(html.String(), want) {
			t.Errorf("export missing %q", want)
		}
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
