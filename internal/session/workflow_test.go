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
