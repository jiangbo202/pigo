package session

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestExactContextBudget(t *testing.T) {
	j := NewMemory(t.TempDir())
	s := Service{Journal: j}
	must(t, s.Begin("latest user input", j.Header.Workspace))
	req := model.Request{ModelID: "fake", OutputTokens: 12,
		Messages: []model.Message{{Role: model.System, Blocks: []model.Block{{Value: "system instructions"}}}},
		Tools:    []model.Tool{{Name: "read", Parameters: []byte(`{"type":"object"}`)}},
	}
	withUser := req
	withUser.Messages = append(append([]model.Message{}, req.Messages...), j.Messages()...)
	want := Estimate(withUser)
	for window := 1; window < 1000; window++ {
		c := Context{Window: window, Service: s}
		if c.budget(req.OutputTokens) != want {
			continue
		}
		prepared, err := c.Prepare(t.Context(), req)
		must(t, err)
		if Estimate(prepared) != want {
			t.Fatal("system instructions, tool schemas or latest user input were omitted")
		}
		c.Window--
		if _, err := c.Prepare(t.Context(), req); !errors.Is(err, ErrContextBudget) {
			t.Fatalf("below exact budget: %v", err)
		}
		return
	}
	t.Fatal("test could not set a window at the exact estimate")
}

func TestAutomaticCompactionRetainsHistoryAndRejectsLongSummary(t *testing.T) {
	for _, tooLong := range []bool{false, true} {
		j := NewMemory(t.TempDir())
		old := complete(t, j, "OLDER "+strings.Repeat("o", 440), strings.Repeat("p", 280))
		complete(t, j, "RECENT "+strings.Repeat("r", 700), strings.Repeat("s", 380))
		s := Service{Journal: j}
		must(t, s.Begin("CURRENT", j.Header.Workspace))
		req := model.Request{ModelID: "fake", OutputTokens: 30,
			Messages: []model.Message{{Role: model.System, Blocks: []model.Block{{Value: "system instructions"}}}},
		}
		var n int
		client := fakeClient(func(_ context.Context, summaryReq model.Request) (model.Result, error) {
			n++
			history := transcript(summaryReq.Messages[1:])
			if !strings.Contains(history, "OLDER") || strings.Contains(history, "RECENT") || len(summaryReq.Tools) > 0 {
				t.Fatalf("invalid summary input: %s", history)
			}
			if tooLong {
				return assistant(strings.Repeat("large", 1000)), nil
			}
			return assistant("summary of the older objective"), nil
		})
		c := Context{Window: 640, ModelName: "fake/model", Selection: model.Selection{Client: client}, Service: s}
		original := transcript(j.Messages())
		prepared, err := c.Prepare(t.Context(), req)
		if n != 1 {
			t.Fatalf("number of summary requests = %d, error = %v", n, err)
		}
		if tooLong {
			if !errors.Is(err, ErrContextBudget) || transcript(j.Messages()) != original {
				t.Fatalf("large summary not rejected, err = %v", err)
			}
			continue
		}
		must(t, err)
		summary := j.nodes[j.head].Compaction
		if summary == nil || summary.Through != old || Estimate(prepared) > c.budget(req.OutputTokens) {
			t.Fatalf("invalid saved summary: %+v", summary)
		}
		text := transcript(prepared.Messages)
		if strings.Contains(text, "OLDER") || !strings.Contains(text, "summary of the older objective") ||
			!strings.Contains(text, "RECENT") || !strings.Contains(text, "CURRENT") {
			t.Fatalf("invalid context: %s", text)
		}
		if !strings.Contains(transcript(project(j.chain(), nil)), "OLDER") {
			t.Fatal("lost original history after compaction")
		}
	}
}

func TestRepeatedCompactionStaysOnItsBranch(t *testing.T) {
	j := NewMemory(t.TempDir())
	first := complete(t, j, "COMMON", "common answer")
	complete(t, j, "LEFT", "left answer")
	complete(t, j, "LEFT RECENT", "latest left answer")
	s := Service{Journal: j}
	var calls []string
	client := fakeClient(func(_ context.Context, req model.Request) (model.Result, error) {
		calls = append(calls, transcript(req.Messages[1:]))
		return assistant("summary " + strings.Repeat("x", len(calls))), nil
	})
	c := Context{Window: 2000, ModelName: "fake/model", Selection: model.Selection{Client: client}, Service: s}
	req := model.Request{ModelID: "fake", OutputTokens: 100}
	must(t, c.Compact(t.Context(), req))
	complete(t, j, "NEW LEFT", "new left answer")
	must(t, c.Compact(t.Context(), req))
	if len(calls) != 2 || !strings.Contains(calls[1], "summary x") ||
		strings.Contains(calls[1], "COMMON") || !strings.Contains(calls[1], "LEFT RECENT") {
		t.Fatalf("received wrong source for repeat summary: %v", calls)
	}
	must(t, j.Branch(first))
	complete(t, j, "RIGHT", "right answer")
	text := transcript(j.Messages())
	if !strings.Contains(text, "COMMON") || !strings.Contains(text, "RIGHT") ||
		strings.Contains(text, "LEFT") || strings.Contains(text, "summary") {
		t.Fatalf("the left summary leaked into the right branch: %s", text)
	}
}

func TestAdaptiveOutputFollowsModelAndAvailableContext(t *testing.T) {
	j := NewMemory(t.TempDir())
	service := Service{Journal: j}
	must(t, service.Begin(strings.Repeat("a", 1000), j.Header.Workspace))
	req := model.Request{ModelID: "fake", OutputTokens: 600}
	for _, tc := range []struct {
		window int
		want   int
	}{
		{window: 1200, want: 600},
		{window: 640, want: 576 - Estimate(model.Request{Messages: j.Messages()})},
		{window: 390, want: 351 - Estimate(model.Request{Messages: j.Messages()})},
	} {
		c := Context{Window: tc.window, AdaptiveOutput: true, Service: service}
		out, err := c.Prepare(t.Context(), req)
		must(t, err)
		if out.OutputTokens != tc.want || tc.want < 1 {
			t.Fatalf("window=%d: requested %d output tokens, want %d", tc.window, out.OutputTokens, tc.want)
		}
	}
}

func TestDisabledAutoCompactionReturnsActionableBudgetError(t *testing.T) {
	j := NewMemory(t.TempDir())
	complete(t, j, "old "+strings.Repeat("a", 1000), "reply")
	s := Service{Journal: j}
	must(t, s.Begin("new", j.Header.Workspace))
	c := Context{Window: 100, DisableAutoCompact: true, Service: s}
	_, err := c.Prepare(t.Context(), model.Request{OutputTokens: 20})
	if !errors.Is(err, ErrContextBudget) || !strings.Contains(err.Error(), "/compact") {
		t.Fatalf("unexpected budget error: %v", err)
	}
}
