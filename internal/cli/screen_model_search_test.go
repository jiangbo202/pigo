package cli

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
)

func TestRankModelChoices(t *testing.T) {
	const (
		sonnet = "anthropic/claude-sonnet-5-5 · Claude Sonnet 5.5"
		opus   = "anthropic/claude-opus-5-5 · Claude Opus 5.5"
		older  = "anthropic/claude-opus-4-5"
		codex  = "openai/gpt-5.2-codex"
		local  = "local/中文-模型-2"
	)
	items := []string{sonnet, older, opus, codex, local}
	names := map[string]string{opus: "anthropic/claude-opus-5-5", sonnet: "anthropic/claude-sonnet-5-5"}
	for _, tt := range []struct{ query, first string }{
		{"opus55", opus},
		{"55opus", opus},
		{"OPUS5", opus},
		{"opus45", older},
		{"codex52", codex},
		{"openai/codex52", codex},
		{"anthropic/claude-sonnet-5-5", sonnet},
		{"sonnet 55", sonnet},
		{"中文2", local},
		{"不存在", ""},
	} {
		t.Run(tt.query, func(t *testing.T) {
			got := rankModelChoices(items, names, strings.ToLower(tt.query))
			if tt.first == "" && len(got) == 0 {
				return
			}
			if len(got) == 0 || got[0] != tt.first {
				t.Fatalf("want first match %q, got %v", tt.first, got)
			}
		})
	}
	if got := rankModelChoices(items, names, ""); !slices.Equal(got, items) {
		t.Fatalf("empty search reordered the catalog: %v", got)
	}
	tied := []string{"local-a/opus-5.5", "local-b/opus-5.5"}
	if got := rankModelChoices(tied, nil, "opus55"); !slices.Equal(got, tied) {
		t.Fatalf("equal scores changed catalog order: %v", got)
	}
}

func TestModelPickerSelectsBestVersionMatch(t *testing.T) {
	const opus = "anthropic/claude-opus-5-5"
	const sonnet = "anthropic/claude-sonnet-5-5"
	registry, err := model.NewRegistry(model.Provider{
		ID: "anthropic", Protocol: "test", Credential: "TEST_KEY", Client: &testSessionClient{},
		Models: []model.Metadata{
			{ID: "claude-opus-5-5", ContextTokens: 4096, MaxOutputTokens: 100},
			{ID: "claude-sonnet-5-5", ContextTokens: 4096, MaxOutputTokens: 100},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := invocation{
		App:           App{Models: registry, Env: func(string) string { return "" }},
		agentDir:      t.TempDir(),
		modelOverride: sonnet,
	}
	m := newScreen(t.Context(), run, nil, resources.Theme{})
	if _, handled := m.openPreference("/model"); !handled {
		t.Fatal("/model did not open its selector")
	}
	if !strings.Contains(m.View(), "› "+sonnet) {
		t.Fatal("the unfiltered picker should highlight the current model")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("55opus")})
	if view := m.View(); !strings.Contains(view, "› "+opus) {
		t.Fatalf("the search did not highlight Opus: %q", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.result == nil {
		t.Fatal("Enter did not start model selection")
	}
	select {
	case result := <-m.result:
		if result.model != opus || m.preferences != nil {
			t.Fatalf("Enter selected %q, want %q", result.model, opus)
		}
	case <-t.Context().Done():
		t.Fatal("model selection did not finish")
	}
}
