package session

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
)

func TestNamedSessionWithImageAndCostCanReopenAndExport(t *testing.T) {
	dir := t.TempDir()
	store := Store{Dir: dir, Flat: true}
	journal, err := store.Create(dir)
	must(t, err)
	id := journal.Header.ID
	must(t, journal.SetName("<demo>"))
	var encoded bytes.Buffer
	must(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	svc := Service{Journal: journal, Pricing: &model.TokenPricing{Standard: model.Rates(2, 4, 1, 3)}}
	must(t, svc.BeginBlocks([]model.Block{
		{Value: "<script>alert(1)</script>"},
		{Attachment: "Screenshot.png", Image: &model.Image{MediaType: "image/png", Data: encoded.Bytes()}},
	}, dir))
	saved := model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: "**Result**"}}}
	must(t, svc.Observe(context.Background(), agent.Event{Type: agent.TurnFinished, Message: &saved,
		Usage: &model.Usage{InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 100, CacheWriteTokens: 200}}))
	must(t, svc.Observe(context.Background(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}))
	must(t, journal.SetName("<demo> renamed"))
	must(t, journal.Close())

	items, _, err := store.List(dir)
	must(t, err)
	if len(items) != 1 || items[0].Name != "<demo> renamed" {
		t.Fatalf("unexpected session items: %+v", items)
	}
	journal, err = store.Open(id)
	must(t, err)
	defer journal.Close()
	cost, partial, known := journal.EstimatedCost()
	if !known || partial || cost != 0.0029 {
		t.Fatalf("cost = %v, partial = %v, known = %v", cost, partial, known)
	}
	var output bytes.Buffer
	must(t, journal.ExportHTML(&output))
	html := output.String()
	for _, content := range []string{"&lt;demo&gt; renamed", "data:image/png;base64,", "<strong>Result</strong>", "&lt;script&gt;"} {
		if !strings.Contains(html, content) {
			t.Errorf("export is missing %q", content)
		}
	}
	if strings.Contains(html, "<script>") {
		t.Fatal("export rendered user input as HTML")
	}
}

func TestHTMLSessionUsageIncludesCompactionAndBranchSummary(t *testing.T) {
	dir := t.TempDir()
	j, err := Create(dir, dir)
	must(t, err)
	svc := Service{Journal: j, Pricing: &model.TokenPricing{Standard: model.Rates(2, 4, 1, 3)}}
	reply := func(text string, usage *model.Usage) {
		t.Helper()
		msg := assistant(text).Message
		must(t, svc.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &msg, Usage: usage}))
		must(t, svc.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}))
	}
	must(t, svc.Begin("selected branch", dir))
	first := j.Head()
	reply("selected reply", &model.Usage{InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 100, CacheWriteTokens: 200})
	firstEnd := j.Head()
	must(t, j.append(Record{
		Kind:       Summary,
		Compaction: &Compaction{Version: 1, From: first, Through: firstEnd, Text: "compacted", Model: "fixture/test"},
		Usage:      svc.withEstimatedCost(&model.Usage{InputTokens: 300, OutputTokens: 50, TotalTokens: 350, CacheReadTokens: 80, CacheWriteTokens: 20}),
	}))
	must(t, svc.Begin("abandoned branch", dir))
	svc.Pricing = nil
	reply("abandoned reply", &model.Usage{InputTokens: 50, OutputTokens: 10, TotalTokens: 60})
	svc.Pricing = &model.TokenPricing{Standard: model.Rates(2, 4, 1, 3)}
	usage := svc.withEstimatedCost(&model.Usage{InputTokens: 120, OutputTokens: 20, TotalTokens: 140, CacheReadTokens: 24, CacheWriteTokens: 6})
	_, err = j.NavigateWithSummary(firstEnd, "carried summary", usage)
	must(t, err)
	id := j.Header.ID
	must(t, j.Close())

	j, err = Open(dir, id)
	must(t, err)
	defer j.Close()
	summary := j.UsageSummary()
	tokens := summary.Total
	if !summary.Recorded || !tokens.CacheReported || tokens.InputTokens != 1470 || tokens.OutputTokens != 280 ||
		tokens.TotalTokens != 1750 || tokens.CacheReadTokens != 204 || tokens.CacheWriteTokens != 226 ||
		summary.Latest.InputTokens != 1000 || summary.CostLabel() != "~$0.0039 (partial)" {
		t.Fatalf("wrong recorded session usage: %+v", summary)
	}
	var out bytes.Buffer
	must(t, j.ExportHTML(&out))
	page := out.String()
	for _, want := range []string{
		"<dt>Total tokens</dt><dd>1750</dd>",
		"<dt>Input tokens (including cache)</dt><dd>1470</dd>",
		"<dt>Output tokens</dt><dd>280</dd>",
		"<dt>Cache read tokens</dt><dd>204</dd>",
		"<dt>Cache write tokens</dt><dd>226</dd>",
		"<dt>Estimated token cost</dt><dd>~$0.0039 (partial)</dd>",
		"carried summary",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("export missing %q", want)
		}
	}
	if strings.Contains(page, "abandoned reply") {
		t.Fatal("export included the abandoned branch in the conversation body")
	}
}

func TestHTMLSessionUsageWithoutRecords(t *testing.T) {
	j := NewMemory(t.TempDir())
	var out bytes.Buffer
	must(t, j.ExportHTML(&out))
	for _, want := range []string{"<dt>Tokens</dt><dd>unavailable</dd>", "<dt>Estimated token cost</dt><dd>unavailable</dd>"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("export missing %q", want)
		}
	}
}
