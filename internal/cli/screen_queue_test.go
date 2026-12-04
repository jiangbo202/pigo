package cli

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/session"
)

func TestScreenSendsQueuedAttachmentsThroughPromptPipeline(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	screenshot, err := makeImage("Clipboard screenshot", pngData.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan model.Request, 1)
	registry, err := model.NewRegistry(model.Provider{
		ID: "fixture", Protocol: "test", NoAuth: true,
		Client: modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
			requests <- req
			return textReply("done", onText)
		}),
		Models: []model.Metadata{{ID: "vision", ContextTokens: 10000, MaxOutputTokens: 100, SupportsImages: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	path := filepath.Join(cwd, "中文 文件.txt")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	m := newScreen(t.Context(), invocation{
		App:       App{Env: func(string) string { return "1" }, Models: registry, DefaultModel: "fixture/vision"},
		sf:        sessionFlags{ephemeral: true},
		workspace: config.Workspace{CWD: cwd, Root: cwd}, agentDir: t.TempDir(),
	}, nil, resources.Theme{})
	m.editor.Focus()
	m.cancel = func() {}
	m.pending = &messageQueue{}
	m.result = make(chan screenResult, 1)
	m.result <- screenResult{model: "fixture/vision", models: registry}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("检查 @")})
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if got := m.editor.Value(); got != "检查 @中文\\ 文件.txt " {
		t.Fatalf("completed draft = %q", got)
	}
	m.Update(clipboardImageResult{block: screenshot})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.steeringLen() != 0 || len(m.followUps) != 1 || len(m.followUps[0].Images) != 1 ||
		m.editor.Value() != "" || len(m.images) != 0 {
		t.Fatal("draft with attachments was not queued intact")
	}
	if err := os.WriteFile(path, []byte("updated before sending"), 0600); err != nil {
		t.Fatal(err)
	}
	m.Update(screenDone{flushed: true})

	select {
	case req := <-requests:
		user := req.Messages[len(req.Messages)-1]
		if len(user.Blocks) != 3 || !strings.Contains(user.Blocks[1].Value, "updated before sending") ||
			user.Blocks[2].Image == nil || !bytes.Equal(user.Blocks[2].Image.Data, screenshot.Image.Data) {
			t.Fatalf("unexpected queued prompt: %+v", user.Blocks)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("queued follow-up never reached the model")
	}
	select {
	case <-m.result:
	case <-time.After(3 * time.Second):
		t.Fatal("queued follow-up did not complete")
	}
}

func TestScreenQueueRetrievalPreservesOversizedDraftAndImages(t *testing.T) {
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "1" }}}, nil, resources.Theme{})
	long := strings.Repeat("界", inputLimit/3) + "x"
	m.followUps = []session.Draft{{Text: long}}
	m.editor.SetValue("保留原草稿")
	m.openQueue()
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.editor.Value() != "保留原草稿" || len(m.followUps) != 1 || m.followUps[0].Text != long {
		t.Fatal("retrieval modified the queue or draft even though the message did not fit")
	}
	if merged, ok := mergeDrafts(m.followUps[0], session.Draft{}); !ok || merged.Text != long {
		t.Fatal("a message at the byte limit should fit an empty draft")
	}

	current := model.Block{Attachment: "current"}
	queued := model.Block{Attachment: "queued"}
	m.images = []model.Block{current}
	m.followUps = []session.Draft{{Images: []model.Block{queued}}, {Images: []model.Block{{Attachment: "later"}}}}
	m.Update(tea.KeyMsg{Type: tea.KeyUp, Alt: true})
	if m.editor.Value() != "保留原草稿" || len(m.images) != 2 || m.images[0].Attachment != "queued" ||
		m.images[1].Attachment != "current" || len(m.followUps) != 1 || m.followUps[0].Images[0].Attachment != "later" {
		t.Fatal("retrieval should preserve the existing screenshot and leave excess screenshots queued")
	}
}

func TestScreenFollowUpBatchesRespectMessageBoundaries(t *testing.T) {
	m := &screen{run: invocation{settings: config.Settings{FollowUpMode: "all"}}}
	m.followUps = []session.Draft{
		{Text: strings.Repeat("x", inputLimit)},
		{Text: "second"},
		{Text: "third"},
		{Text: "看 @截图.png"},
		{Text: "last"},
	}
	for _, want := range []string{m.followUps[0].Text, "second\n\nthird", "看 @截图.png", "last"} {
		if got := m.takeFollowUp().Text; got != want {
			t.Fatalf("batched follow-up differs: got %d bytes, want %d", len(got), len(want))
		}
	}
	if len(m.followUps) != 0 {
		t.Fatal("queue not drained")
	}
}

func TestRegularScreenShowsCompletionAndApproval(t *testing.T) {
	m := newScreen(t.Context(), invocation{
		App:      App{Env: func(string) string { return "1" }},
		settings: config.Settings{TUIMode: "regular"},
	}, nil, resources.Theme{})
	m.editor.Focus()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/h")})
	if view := m.View(); !strings.Contains(view, "/help") || !strings.Contains(view, "complete") {
		t.Fatalf("completion missing from regular terminal: %q", view)
	}
	m.Update(confirmation{name: "write", answer: make(chan bool, 1)})
	if view := m.View(); !strings.Contains(view, "Allow write?") || strings.Contains(view, "Show commands and shortcuts") {
		t.Fatalf("approval is obscured in regular terminal: %q", view)
	}
}
