package session

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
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

func TestCompactionDuringFirstRunKeepsCompleteToolBatch(t *testing.T) {
	dir := t.TempDir()
	j, err := Create(dir, t.TempDir())
	must(t, err)
	defer j.Close()
	s := Service{Journal: j}
	must(t, s.Begin("original task", j.Header.Workspace))
	addBatch := func(usage *model.Usage, ids ...string) []string {
		t.Helper()
		msg := model.Message{Role: model.Assistant}
		var results []string
		for _, id := range ids {
			msg.Blocks = append(msg.Blocks, model.Block{Call: &model.ToolCall{ID: id, Name: "read", Arguments: []byte(`{"path":"fixture"}`)}})
		}
		must(t, s.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &msg, Usage: usage}))
		for _, id := range ids {
			outcome := model.Outcome{ID: id, Name: "read", Status: model.ToolOK, Output: id + strings.Repeat("x", 150)}
			must(t, s.Observe(t.Context(), agent.Event{Type: agent.ToolStarted, ToolCallID: id, ToolName: "read"}))
			must(t, s.Observe(t.Context(), agent.Event{Type: agent.ToolFinished, ToolCallID: id, ToolName: "read", Outcome: &outcome}))
			results = append(results, j.head)
		}
		return results
	}
	old := addBatch(nil, "older-a", "older-b")
	addBatch(&model.Usage{InputTokens: 460, OutputTokens: 70, TotalTokens: 530}, "newer-a", "newer-b")
	if j.validCompaction(&Compaction{Version: 2, From: j.chain()[0].ID, Through: old[0], Model: "fake/model", Text: "summary"}) {
		t.Fatal("accepted a cut within a tool batch")
	}
	var summaries int
	client := fakeClient(func(_ context.Context, req model.Request) (model.Result, error) {
		summaries++
		data := transcript(req.Messages)
		if !strings.Contains(data, "original task") || !strings.Contains(data, "older-b") || strings.Contains(data, "newer-a") {
			t.Fatalf("wrong summary input: %s", data)
		}
		return assistant("Task and earlier tool findings"), nil
	})
	c := Context{Window: 600, ModelName: "fake/model", Selection: model.Selection{Client: client}, Service: s}
	req := model.Request{ModelID: "fake", OutputTokens: 40}
	raw := req
	raw.Messages = j.Messages()
	if Estimate(raw) >= c.budget(req.OutputTokens) {
		t.Fatal("fixture must exceed the budget only when provider usage is used")
	}
	prepared, err := c.Prepare(t.Context(), req)
	must(t, err)
	if summaries != 1 || j.nodes[j.head].Compaction.Through != old[1] || len(prepared.Messages) != 4 {
		t.Fatalf("expected a summary and the complete newest tool batch: %+v", prepared.Messages)
	}
	latest := prepared.Messages[1:]
	if len(latest[0].Blocks) != 2 || latest[1].Outcome.ID != "newer-a" || latest[2].Outcome.ID != "newer-b" {
		t.Fatalf("latest batch is incomplete: %+v", latest)
	}
	expected := transcript(prepared.Messages)
	answer := assistant("done").Message
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &answer}))
	must(t, s.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}))
	id := j.Header.ID
	must(t, j.Close())
	reopened, err := Open(dir, id)
	must(t, err)
	defer reopened.Close()
	if got := transcript(reopened.Messages()); !strings.HasPrefix(got, expected) || strings.Contains(got, "older-a") {
		t.Fatalf("wrong context after reopen: %s", got)
	}
	if !strings.Contains(transcript(project(reopened.ConversationRecords(), nil)), "older-a") {
		t.Fatal("original tool result missing from conversation history")
	}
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
		var events []agent.Event
		ctx, _ := agent.WithEventStream(t.Context(), j.Header.ID, func(_ context.Context, event agent.Event) error {
			events = append(events, event)
			if event.Type == agent.CompactionFinished && event.Status == agent.Succeeded && j.nodes[j.head].Kind != Summary {
				t.Fatal("compaction completion was published before summary persistence")
			}
			return nil
		})
		prepared, err := c.Prepare(ctx, req)
		if n != 1 {
			t.Fatalf("number of summary requests = %d, error = %v", n, err)
		}
		if len(events) != 2 || events[0].Type != agent.CompactionStarted || events[0].Compaction.Reason != "threshold" ||
			events[1].Type != agent.CompactionFinished || events[1].Status != agent.StatusForError(err) {
			t.Fatalf("unexpected compaction events: %+v", events)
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

func TestCompactionKeepsRecentTextByTokenBudget(t *testing.T) {
	for _, tc := range []struct {
		name       string
		keep       int
		keepMiddle bool
	}{
		{name: "retain two recent turns", keep: 1050, keepMiddle: true},
		{name: "retain one recent turn", keep: 650},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := NewMemory(t.TempDir())
			old := complete(t, j, "OLDEST "+strings.Repeat("o", 3900), "first reply")
			middle := complete(t, j, "MIDDLE "+strings.Repeat("m", 1400), "second reply")
			complete(t, j, "NEWEST "+strings.Repeat("n", 1200), "third reply")
			client := fakeClient(func(_ context.Context, request model.Request) (model.Result, error) {
				if request.OutputTokens <= 768 || request.OutputTokens > 4096 {
					t.Fatalf("summary budget should follow the model: %d", request.OutputTokens)
				}
				if system := request.Messages[0].Blocks[0].Value; !strings.Contains(system, "Files read or changed") || !strings.Contains(system, "Verification and open issues") {
					t.Fatalf("missing structured summary instructions: %s", system)
				}
				history := transcript(request.Messages[1:])
				if !strings.Contains(history, "OLDEST") || strings.Contains(history, "NEWEST") || strings.Contains(history, "MIDDLE") == tc.keepMiddle {
					t.Fatalf("wrong messages selected for summarization")
				}
				return assistant("## Goal and constraints\nKeep working on the original task."), nil
			})
			c := Context{
				Window: 16000, KeepRecentTokens: tc.keep, ModelName: "fake/model", Service: Service{Journal: j},
				Selection: model.Selection{Client: client, Model: model.Metadata{MaxOutputTokens: 4096}},
			}
			must(t, c.Compact(t.Context(), model.Request{ModelID: "fake", OutputTokens: 200}))
			want := middle
			if tc.keepMiddle {
				want = old
			}
			if summary := j.nodes[j.Head()].Compaction; summary == nil || summary.Through != want {
				t.Fatalf("summary = %+v, want compression through %s", summary, want)
			}
		})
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
