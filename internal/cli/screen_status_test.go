package cli

import (
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

func TestStatusBarUsesPiInputAccounting(t *testing.T) {
	for _, tc := range []struct {
		name   string
		usage  model.Usage
		want   []string
		absent []string
	}{
		{"deepseek", model.Usage{InputTokens: 1654, OutputTokens: 8, CacheReadTokens: 1408, CacheReported: true}, []string{"↑246", "↓8", "R1.4k", "CH85.1%"}, nil},
		{"cache writes", model.Usage{InputTokens: 1000, OutputTokens: 20, CacheReadTokens: 700, CacheWriteTokens: 100, CacheReported: true}, []string{"↑200", "R700", "W100", "CH70.0%"}, nil},
		{"fully cached", model.Usage{InputTokens: 700, CacheReadTokens: 700, CacheReported: true}, []string{"↑0", "R700", "CH100.0%"}, nil},
		{"legacy without cache", model.Usage{InputTokens: 217, OutputTokens: 92}, []string{"↑217", "↓92"}, []string{"CH"}},
		{"reported zero cache", model.Usage{InputTokens: 217, CacheReported: true}, []string{"↑217"}, []string{"CH"}},
		{"inconsistent cache", model.Usage{InputTokens: 100, CacheReadTokens: 200}, []string{"↑0"}, []string{"↑-"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := screen{model: "fixture/model", stats: screenStats{total: tc.usage, latest: tc.usage, reported: true}}
			status := m.statusBar(160)
			for _, want := range tc.want {
				if !strings.Contains(status, want) {
					t.Fatalf("missing %q in %q", want, status)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(status, absent) {
					t.Fatalf("unexpected %q in %q", absent, status)
				}
			}
		})
	}
}

func TestReopenedSessionUsesPiInputAccounting(t *testing.T) {
	dir := t.TempDir()
	journal, err := session.Create(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	id := journal.Header.ID
	service := session.Service{Journal: journal}
	if err := service.Begin("你好", dir); err != nil {
		t.Fatal(err)
	}
	reply := model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: "你好"}}}
	usage := model.Usage{InputTokens: 1654, OutputTokens: 8, TotalTokens: 1662, CacheReadTokens: 1408, CacheReported: true}
	if err := service.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &reply, Usage: &usage}); err != nil {
		t.Fatal(err)
	}
	if err := service.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = session.Open(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	run := invocation{}
	m := screen{stats: run.screenStats(journal, "fixture/model")}
	if status := m.statusBar(160); !strings.Contains(status, "↑246") || !strings.Contains(status, "CH85.1%") {
		t.Fatalf("incorrect restored usage: %s", status)
	}
}
