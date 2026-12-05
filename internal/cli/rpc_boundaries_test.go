package cli

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

func TestRPCSnapshotRecoversRunTextBeyondEventWindow(t *testing.T) {
	t.Chdir(t.TempDir())
	release := make(chan struct{})
	var want strings.Builder
	for i := range 100 {
		fmt.Fprintf(&want, "片段 %03d ", i)
	}
	app := stage4App(t, modeClient(func(ctx context.Context, _ model.Request, text func(string) error) (model.Result, error) {
		for i := range 100 {
			if err := text(fmt.Sprintf("片段 %03d ", i)); err != nil {
				return model.Result{}, err
			}
		}
		select {
		case <-ctx.Done():
			return model.Result{}, ctx.Err()
		case <-release:
		}
		return textReply(want.String(), func(string) error { return nil })
	}), "", &bytes.Buffer{}, &bytes.Buffer{})
	p := newPeer(t, app, "--agent-dir", t.TempDir(), "--no-session")
	p.write(1, "initialize", map[string]int{"protocol_version": 1})
	p.response(1)
	p.write(2, "prompt", map[string]string{"text": "snapshot test"})
	p.response(2)
	for p.notification("run/event")["event"].(map[string]any)["text"] != "片段 099 " {
	}
	p.write(3, "session/snapshot", nil)
	legacy := p.response(3)["result"].(map[string]any)
	if _, ok := legacy["run_text"]; ok {
		t.Fatal("legacy snapshot unexpectedly includes the new payload")
	}
	p.write(4, "session/snapshot", map[string]bool{"include_run_text": true})
	state := p.response(4)["result"].(map[string]any)
	turn := state["run_text"].([]any)[0].(map[string]any)
	if state["first_event_seq"].(float64) <= 1 || len(state["events"].([]any)) != 64 ||
		turn["text"] != want.String() || turn["completed"] != false {
		t.Fatalf("incomplete recovery snapshot: %+v", turn)
	}
	close(release)
	p.terminal()
	p.write(5, "session/snapshot", map[string]bool{"include_run_text": true})
	state = p.response(5)["result"].(map[string]any)
	turn = state["run_text"].([]any)[0].(map[string]any)
	if turn["text"] != want.String() || turn["completed"] != true {
		t.Fatal("finished turn should contain the final reply exactly once")
	}
	p.write(6, "shutdown", nil)
	p.response(6)
	<-p.done
}

func TestRPCForkClearsOldRunEvents(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	app := stage4App(t, modeClient(func(_ context.Context, _ model.Request, text func(string) error) (model.Result, error) {
		return textReply("answer from old session", text)
	}), "", &out, &diag)
	p := newPeer(t, app, "--agent-dir", t.TempDir())
	p.write(1, "initialize", map[string]int{"protocol_version": 1})
	p.response(1)
	p.write(2, "prompt", map[string]string{"text": "old session"})
	p.response(2)
	run := p.terminal()
	p.write(3, "session/tree", map[string]string{"filter": "user"})
	id := p.response(3)["result"].([]any)[0].(map[string]any)["id"].(string)
	p.write(4, "session/fork", map[string]string{"id": id})
	fork := p.response(4)["result"].(map[string]any)
	p.write(5, "session/snapshot", nil)
	snapshot := p.response(5)["result"].(map[string]any)
	p.write(6, "shutdown", nil)
	p.response(6)
	<-p.done
	if snapshot["session_id"] != fork["session_id"] || snapshot["session_id"] == run["session_id"] ||
		snapshot["run_id"] != "" || snapshot["events"] != nil {
		t.Fatalf("fork snapshot mixes sessions: %+v", snapshot)
	}
}

func TestRPCCanceledQueueIsIsolatedAcrossFork(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	calls := 0
	routed := make(chan string, 8)
	app := stage4App(t, modeClient(func(ctx context.Context, req model.Request, text func(string) error) (model.Result, error) {
		calls++
		value := contextText(req)
		routed <- value
		if calls == 2 {
			<-ctx.Done()
			return model.Result{}, ctx.Err()
		}
		return textReply("done", text)
	}), "", &out, &diag)
	p := newPeer(t, app, "--agent-dir", t.TempDir())
	p.write(1, "initialize", map[string]int{"protocol_version": 1})
	p.response(1)
	p.write(2, "prompt", map[string]string{"text": "old session"})
	p.response(2)
	oldSessionID := p.terminal()["session_id"]
	<-routed
	p.write(3, "session/tree", map[string]string{"filter": "user"})
	id := p.response(3)["result"].([]any)[0].(map[string]any)["id"].(string)
	p.write(4, "prompt", map[string]string{"text": "pending task"})
	p.response(4)
	<-routed
	p.write(5, "steer", map[string]string{"text": "OLD SESSION QUEUED STEERING"})
	p.response(5)
	p.write(6, "cancel", nil)
	p.response(6)
	p.terminal()
	p.write(7, "session/fork", map[string]string{"id": id})
	p.response(7)
	p.write(8, "prompt", map[string]string{"text": "new session"})
	p.response(8)
	p.terminal()
	p.write(9, "session/resume", map[string]any{"session_id": oldSessionID})
	p.response(9)
	p.write(10, "queue/list", nil)
	queued := p.response(10)["result"].([]any)
	if len(queued) != 1 || queued[0].(map[string]any)["text"] != "OLD SESSION QUEUED STEERING" {
		t.Fatalf("old queue was not retained: %+v", queued)
	}
	p.write(11, "shutdown", nil)
	p.response(11)
	<-p.done
	close(routed)
	for value := range routed {
		if strings.Contains(value, "new session") && strings.Contains(value, "OLD SESSION QUEUED STEERING") {
			t.Fatal("steering from canceled run reaches a different session")
		}
	}
}

func TestRPCSnapshotKeepsEventHistoryWhileQueued(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	tail := make(chan struct{})
	sent := make(chan struct{})
	app := stage4App(t, modeClient(func(_ context.Context, _ model.Request, text func(string) error) (model.Result, error) {
		for range 70 {
			if err := text("x"); err != nil {
				return model.Result{}, err
			}
		}
		<-tail
		for range 5 {
			if err := text("y"); err != nil {
				return model.Result{}, err
			}
		}
		close(sent)
		return textReply("done", text)
	}), "", &out, &diag)
	p := newPeer(t, app, "--agent-dir", t.TempDir())
	p.write(1, "initialize", map[string]int{"protocol_version": 1})
	p.response(1)
	p.write(2, "prompt", map[string]string{"text": "snapshot test"})
	p.response(2)
	for i := 0; i < 70; i++ {
		p.notification("run/event")
	}
	p.write(3, "queue/list", nil)
	p.write(4, "session/snapshot", nil)
	p.write(5, "queue/list", nil)
	p.write(6, "queue/list", nil)
	close(tail)
	<-sent
	time.Sleep(35 * time.Millisecond)
	r := p.response(4)["result"].(map[string]any)
	p.terminal()
	p.write(7, "shutdown", nil)
	p.response(7)
	<-p.done
	history := r["events"].([]any)
	for i, v := range history {
		want := r["seq"].(float64) - float64(len(history)-i-1)
		if got := v.(map[string]any)["seq"]; got != want {
			t.Fatalf("snapshot event sequence changed after capture: event %v, want %v", got, want)
		}
	}
}

func TestRPCForkResubmitsImageDraft(t *testing.T) {
	t.Chdir(t.TempDir())
	workspace, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workspace, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store := session.Store{Dir: filepath.Join(dir, "sessions")}
	j, err := store.Create(workspace)
	if err != nil {
		t.Fatal(err)
	}
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	svc := session.Service{Journal: j}
	msg := model.Block{Attachment: "picture", Image: &model.Image{MediaType: "image/png", Data: imageData.Bytes()}}
	if err := svc.BeginBlocks([]model.Block{msg}, workspace); err != nil {
		t.Fatal(err)
	}
	user, sessionID := j.Head(), j.Header.ID
	if _, err := j.Recover(); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	found := make(chan bool, 1)
	client := modeClient(func(_ context.Context, req model.Request, out func(string) error) (model.Result, error) {
		last := req.Messages[len(req.Messages)-1]
		got := false
		for _, block := range last.Blocks {
			got = got || (block.Image != nil && bytes.Equal(block.Image.Data, imageData.Bytes()))
		}
		found <- got
		return textReply("done", out)
	})
	var out, diag bytes.Buffer
	app := stage4App(t, client, "", &out, &diag)
	app.Models, err = model.NewRegistry(model.Provider{ID: "fake", NoAuth: true, Protocol: "test", Client: client,
		Models: []model.Metadata{{ID: "model", ContextTokens: 8192, MaxOutputTokens: 500, SupportsImages: true}}})
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, app, "--agent-dir", dir)
	p.write(1, "initialize", map[string]int{"protocol_version": 1})
	p.response(1)
	p.write(2, "session/resume", map[string]string{"session_id": sessionID})
	if response := p.response(2); errorCode(response) != nil {
		t.Fatal(response)
	}
	p.write(3, "session/fork", map[string]string{"id": user})
	fork := p.response(3)["result"].(map[string]any)
	if fork["draft"] != "" || fork["draft_image_count"] != float64(1) {
		t.Fatal(fork)
	}
	p.write(4, "prompt", map[string]bool{"use_draft_images": true})
	if response := p.response(4); errorCode(response) != nil {
		t.Fatal(response)
	}
	if terminal := p.terminal(); terminal["status"] != "succeeded" {
		t.Fatal(terminal)
	}
	if !<-found {
		t.Fatal("restored image did not reach the provider")
	}
	p.write(5, "shutdown", nil)
	p.response(5)
	<-p.done
}
