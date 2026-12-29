package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

func TestTranscriptShowsCommittedCompactionInLiveAndRestoredHistory(t *testing.T) {
	var output bytes.Buffer
	view := transcript{out: &output}
	send := func(event agent.Event) {
		t.Helper()
		if err := view.event(event, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, reason := range []string{"manual", "threshold", "overflow"} {
		for _, status := range []agent.RunStatus{agent.Canceled, agent.Failed, agent.Succeeded} {
			output.Reset()
			send(agent.Event{Type: agent.CompactionStarted, Compaction: &agent.CompactionInfo{Reason: reason}})
			send(agent.Event{Type: agent.CompactionFinished, Status: status, Compaction: &agent.CompactionInfo{Reason: reason}})
			if got := strings.Contains(output.String(), compactedNotice); got != (status == agent.Succeeded) {
				t.Fatalf("%s compaction with status %s: %q", reason, status, &output)
			}
		}
	}
	output.Reset()
	view.savedRecord(session.Record{Kind: session.Summary, Compaction: &session.Compaction{Text: "model context summary"}})
	if got := output.String(); got != compactedNotice+"\n" {
		t.Fatalf("restored compaction notice: %q", got)
	}
}

func TestTranscriptShowsReviewOnceAndOutputOnFailure(t *testing.T) {
	var output bytes.Buffer
	view := transcript{out: &output}
	send := func(event agent.Event) {
		t.Helper()
		if err := view.event(event, []string{"private-key"}); err != nil {
			t.Fatal(err)
		}
	}
	send(agent.Event{Type: agent.RunStarted})
	send(agent.Event{Type: agent.TurnStarted})
	preview := "--- /dev/null\n+++ b/aaa.txt\n+test\n"
	view.confirm("write-1", "write", preview)
	send(agent.Event{Type: agent.ToolStarted, ToolCallID: "write-1", ToolName: "write", Text: preview})
	send(agent.Event{Type: agent.ToolFinished, Outcome: &model.Outcome{Name: "write", Status: model.ToolOK, Output: "saved aaa.txt"}})
	exit := 1
	send(agent.Event{Type: agent.ToolFinished, Outcome: &model.Outcome{Name: "bash", Status: model.ToolFailed, ExitCode: &exit, Output: "unknown option \x1b[2J private-key"}})
	send(agent.Event{Type: agent.TurnStarted})
	send(agent.Event{Type: agent.TextDelta, Text: "已写入。"})
	send(agent.Event{Type: agent.RunFinished, Status: agent.Succeeded})
	text := output.String()
	if strings.Count(text, "+++ b/aaa.txt") != 1 || strings.Count(text, "已写入。") != 1 ||
		!strings.Contains(text, "Review  write") || !strings.Contains(text, "✓ write · saved aaa.txt") ||
		!strings.Contains(text, "× bash · failed · exit 1") || !strings.Contains(text, "unknown option") ||
		strings.Contains(text, "private-key") || strings.Contains(text, "\x1b[2J") {
		t.Fatalf("incorrect terminal output: %q", text)
	}
}

func TestEditorSupportsUnicodeCursorAndPrivateHistory(t *testing.T) {
	var e editor
	for _, b := range []byte("甲乙\x1b[D中\x1b[3~\r") {
		_, event := e.feed(b)
		if event.submitted && event.line != "甲中" {
			t.Fatalf("edited line = %q", event.line)
		}
	}
	e.remember("first")
	e.remember("!!printf private")
	for _, b := range []byte("草稿\x1b[A") {
		e.feed(b)
	}
	if string(e.text) != "first" {
		t.Fatalf("recall=%q", e.text)
	}
	for _, b := range []byte("\x1b[B") {
		e.feed(b)
	}
	if string(e.text) != "草稿" {
		t.Fatalf("restored draft=%q", e.text)
	}
	raw := []byte("这是很长一段中文文本 and a suffix")
	for _, width := range []int{1, 4, 8, 20} {
		for _, pos := range []int{0, len("这是很长"), len(raw)} {
			text, back := inputViewport(raw, pos, width)
			if cols := textColumns(text); cols > width || back > cols {
				t.Errorf("width=%d text=%q back=%d", width, text, back)
			}
		}
	}
}
