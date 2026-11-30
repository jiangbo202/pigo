package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
)

type peer struct {
	in   *io.PipeWriter
	out  *bufio.Scanner
	done chan int
	t    *testing.T
}

func newPeer(t *testing.T, app App, args ...string) *peer {
	t.Helper()
	ir, iw := io.Pipe()
	or, ow := io.Pipe()
	app.Input, app.Output = ir, ow
	p := &peer{in: iw, out: bufio.NewScanner(or), done: make(chan int, 1), t: t}
	p.out.Buffer(make([]byte, 4096), 2<<20)
	go func() {
		code := app.Run(t.Context(), append([]string{"--mode", "rpc"}, args...))
		ow.Close()
		ir.Close()
		p.done <- code
	}()
	t.Cleanup(func() { iw.Close(); or.Close() })
	return p
}

func (p *peer) write(id int, method string, params any) {
	p.t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	if err := json.NewEncoder(p.in).Encode(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		p.t.Fatal(err)
	}
}

func (p *peer) next() map[string]any {
	p.t.Helper()
	if !p.out.Scan() {
		p.t.Fatalf("RPC connection closed: %v", p.out.Err())
	}
	var message map[string]any
	if err := json.Unmarshal(p.out.Bytes(), &message); err != nil {
		p.t.Fatal(err)
	}
	return message
}

func (p *peer) response(id int) map[string]any {
	p.t.Helper()
	for {
		frame := p.next()
		if frame["id"] == float64(id) {
			return frame
		}
	}
}

func (p *peer) notification(method string) map[string]any {
	p.t.Helper()
	for {
		frame := p.next()
		if frame["method"] == method {
			return frame["params"].(map[string]any)
		}
	}
}

func (p *peer) terminal() map[string]any {
	p.t.Helper()
	for {
		frame := p.notification("run/event")
		event := frame["event"].(map[string]any)
		if event["type"] == "run_finished" {
			return event
		}
	}
}

func errorCode(frame map[string]any) any {
	if rpcErr, ok := frame["error"].(map[string]any); ok {
		return rpcErr["code"]
	}
	return nil
}

func TestRPCApprovalResumeAndCancellation(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	var diagnostics bytes.Buffer
	app := stage4App(t, modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Outcome != nil {
			return textReply(string(last.Outcome.Status), onText)
		}
		file := last.Blocks[0].Value
		call := &model.ToolCall{ID: "write", Name: "write", Arguments: json.RawMessage(fmt.Sprintf(`{"path":%q,"content":"set"}`, file))}
		return model.Result{Stop: model.StopTools, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: call}}}}, nil
	}), "", &bytes.Buffer{}, &diagnostics)
	p := newPeer(t, app, "--agent-dir", dir)
	p.write(1, "initialize", map[string]int{"protocol_version": 99})
	if errorCode(p.response(1)) != "incompatible_version" {
		t.Fatal("accepted an incompatible protocol")
	}
	p.write(2, "initialize", map[string]int{"protocol_version": 1})
	if p.response(2)["result"] == nil {
		t.Fatal("handshake failed")
	}
	p.write(3, "prompt", map[string]string{"text": "approved.txt"})
	if p.response(3)["result"] == nil {
		t.Fatal("prompt not accepted")
	}
	wait := p.notification("tool/confirmation")
	approval := wait["approval_id"].(string)
	p.write(4, "session/snapshot", nil)
	snapshot := p.response(4)["result"].(map[string]any)
	id := snapshot["session_id"].(string)
	if snapshot["busy"] != true || snapshot["approval"].(map[string]any)["approval_id"] != approval || id == "" {
		t.Fatalf("wrong pending snapshot: %+v", snapshot)
	}
	if _, err := os.Stat("approved.txt"); !os.IsNotExist(err) {
		t.Fatal("tool ran before approval")
	}
	p.write(5, "prompt", map[string]string{"text": "too-soon"})
	if errorCode(p.response(5)) != "busy" {
		t.Fatal("second prompt was not rejected")
	}
	p.write(6, "tool/approve", map[string]string{"approval_id": approval})
	if p.response(6)["result"] == nil {
		t.Fatal("approval failed")
	}
	if end := p.terminal(); end["status"] != "succeeded" {
		t.Fatalf("terminal: %+v", end)
	}
	if bytes, err := os.ReadFile("approved.txt"); err != nil || string(bytes) != "set" {
		t.Fatal("approved tool did not run")
	}
	p.write(7, "tool/approve", map[string]string{"approval_id": approval})
	if errorCode(p.response(7)) != "stale_approval" {
		t.Fatal("duplicate approval accepted")
	}

	var otherErr bytes.Buffer
	other := app
	other.Diagnostics = &otherErr
	other.Output = io.Discard
	if exit := other.Run(t.Context(), []string{"--agent-dir", dir, "--resume", id, "-p", "edit"}); exit != exitUsage ||
		!strings.Contains(otherErr.String(), "in use") {
		t.Fatalf("session writer lock: %d, %s", exit, otherErr.String())
	}
	p.write(8, "session/list", nil)
	if rows := p.response(8)["result"].([]any); len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}

	p.write(9, "prompt", map[string]string{"text": "canceled.txt"})
	p.response(9)
	wait = p.notification("tool/confirmation")
	p.write(10, "cancel", nil)
	if p.response(10)["result"] == nil {
		t.Fatal("cancel not acknowledged")
	}
	if end := p.terminal(); end["status"] != "canceled" {
		t.Fatalf("terminal: %+v", end)
	}
	p.write(11, "tool/approve", map[string]string{"approval_id": wait["approval_id"].(string)})
	if errorCode(p.response(11)) != "stale_approval" {
		t.Fatal("approval after cancellation accepted")
	}
	if _, err := os.Stat("canceled.txt"); !os.IsNotExist(err) {
		t.Fatal("canceled mutation ran")
	}
	p.write(12, "shutdown", nil)
	p.response(12)
	select {
	case code := <-p.done:
		if code != 0 {
			t.Fatalf("shutdown code = %d", code)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("RPC did not shut down")
	}

	resumed := newPeer(t, app, "--agent-dir", dir)
	resumed.write(13, "initialize", map[string]int{"protocol_version": 1})
	resumed.response(13)
	resumed.write(14, "session/resume", map[string]string{"session_id": id})
	if resumed.response(14)["result"] == nil {
		t.Fatal("resume failed")
	}
	resumed.write(15, "session/snapshot", nil)
	snapshot = resumed.response(15)["result"].(map[string]any)
	if snapshot["session_id"] != id || len(snapshot["messages"].([]any)) < 5 {
		t.Fatalf("wrong restored snapshot: %+v", snapshot)
	}
	resumed.write(16, "prompt", map[string]string{"text": "disconnect.txt"})
	resumed.response(16)
	resumed.notification("tool/confirmation")
	resumed.in.Close()
	select {
	case <-resumed.done:
	case <-time.After(4 * time.Second):
		t.Fatal("RPC did not cancel on stdin close")
	}
	if _, err := os.Stat("disconnect.txt"); !os.IsNotExist(err) {
		t.Fatal("disconnected mutation ran")
	}
}

func TestBashApprovalPackage(t *testing.T) {
	example, err := filepath.Abs("../../examples/bash-approval")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	var out, diag bytes.Buffer
	app := stage4App(t, modeClient(func(_ context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Outcome != nil {
			return textReply(string(last.Outcome.Status), onText)
		}
		command := last.Blocks[0].Value
		call := &model.ToolCall{ID: "bash_1", Name: "bash", Arguments: json.RawMessage(fmt.Sprintf(`{"command":%q}`, command))}
		return model.Result{Stop: model.StopTools, Message: model.Message{Role: model.Assistant, Blocks: []model.Block{{Call: call}}}}, nil
	}), "", &out, &diag)
	if code := app.Run(t.Context(), []string{"--agent-dir", dir, "package", "install", example}); code != exitOK {
		t.Fatalf("install exit = %d, diagnostics = %s", code, &diag)
	}

	checkFile := func(file string, exists bool) {
		t.Helper()
		if _, err := os.Stat(file); (exists && err != nil) || (!exists && !os.IsNotExist(err)) {
			t.Fatalf("stat %s = %v, want exists %v", file, err, exists)
		}
	}
	for _, tc := range []struct {
		command string
		want    string
		flags   []string
	}{
		{command: "printf ok > ordinary", want: "ok\n"},
		{command: "printf ok > gated # sudo", want: "denied\n"},
		{command: "printf ok > disabled", want: "denied\n", flags: []string{"--allow-bash=false"}},
	} {
		out.Reset()
		args := append([]string{"--agent-dir", dir, "--no-session", "-p", tc.command}, tc.flags...)
		if code := app.Run(t.Context(), args); code != exitOK || out.String() != tc.want {
			t.Fatalf("command %q: exit = %d, output = %q, diagnostics = %s", tc.command, code, out.String(), &diag)
		}
	}
	checkFile("ordinary", true)
	checkFile("gated", false)
	checkFile("disabled", false)

	p := newPeer(t, app, "--agent-dir", dir)
	p.write(1, "initialize", map[string]int{"protocol_version": 1})
	p.response(1)
	for _, tc := range []struct {
		id     int
		file   string
		method string
	}{
		{id: 2, file: "allowed", method: "tool/approve"},
		{id: 4, file: "declined", method: "tool/deny"},
	} {
		command := "printf ok > " + tc.file + " # sudo"
		p.write(tc.id, "prompt", map[string]string{"text": command})
		p.response(tc.id)
		wait := p.notification("tool/confirmation")
		if !strings.Contains(wait["preview"].(string), command) {
			t.Fatalf("missing command preview: %+v", wait)
		}
		checkFile(tc.file, false)
		p.write(tc.id+1, tc.method, map[string]string{"approval_id": wait["approval_id"].(string)})
		if response := p.response(tc.id + 1); response["result"] == nil {
			t.Fatalf("confirmation reply failed: %+v", response)
		}
		if end := p.terminal(); end["status"] != "succeeded" {
			t.Fatalf("terminal: %+v", end)
		}
		checkFile(tc.file, tc.method == "tool/approve")
	}
}

func TestRPCQueueModelAndMessageTreeOperations(t *testing.T) {
	t.Chdir(t.TempDir())
	entered := make(chan struct{})
	release := make(chan struct{})
	calls := 0
	client := modeClient(func(ctx context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		calls++
		if calls == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return model.Result{}, ctx.Err()
			}
		}
		return textReply("completed", onText)
	})
	var diagnostics bytes.Buffer
	app := stage4App(t, client, "", &bytes.Buffer{}, &diagnostics)
	p := newPeer(t, app, "--agent-dir", t.TempDir())
	p.write(1, "initialize", map[string]int{"protocol_version": 1})
	p.response(1)
	p.write(20, "model/list", nil)
	if rows := p.response(20)["result"].([]any); len(rows) != 1 || rows[0].(map[string]any)["model"] != "fake/model" {
		t.Fatal("invalid public model list")
	}
	p.write(2, "model/set", map[string]string{"model": "fake/model"})
	if errorCode(p.response(2)) != nil {
		t.Fatal("model selection failed")
	}
	p.write(3, "prompt", map[string]string{"text": "initial"})
	p.response(3)
	<-entered
	p.write(4, "steer", map[string]string{"text": "first steering"})
	result := p.response(4)["result"].(map[string]any)
	id := result["id"].(string)
	p.write(5, "queue/update", map[string]string{"id": id, "text": "edited steering"})
	if errorCode(p.response(5)) != nil {
		t.Fatal("queue edit failed")
	}
	p.write(6, "follow_up", map[string]string{"text": "remove this"})
	followID := p.response(6)["result"].(map[string]any)["id"].(string)
	p.write(7, "queue/delete", map[string]string{"id": followID})
	if errorCode(p.response(7)) != nil {
		t.Fatal("queue delete failed")
	}
	p.write(8, "queue/list", nil)
	queued := p.response(8)["result"].([]any)
	if len(queued) != 1 || queued[0].(map[string]any)["text"] != "edited steering" {
		t.Fatal("wrong pending queue")
	}
	close(release)
	if event := p.terminal(); event["status"] != "succeeded" {
		t.Fatal(event)
	}
	p.write(9, "session/tree", map[string]string{"filter": "user"})
	tree := p.response(9)["result"].([]any)
	if len(tree) != 2 {
		t.Fatalf("steering was not delivered: %+v", tree)
	}
	userID := tree[0].(map[string]any)["id"].(string)
	p.write(10, "session/label", map[string]string{"id": userID, "label": "start"})
	if errorCode(p.response(10)) != nil {
		t.Fatal("label failed")
	}
	p.write(11, "session/branch", map[string]any{"id": "root", "summary": true})
	if errorCode(p.response(11)) != nil {
		t.Fatal("summary branch was rejected")
	}
	operation := p.notification("session/operation")
	if operation["completed"] != true {
		t.Fatalf("summary failed: %+v", operation)
	}
	p.write(12, "session/tree", map[string]string{"filter": "labeled"})
	labeled := p.response(12)["result"].([]any)
	if len(labeled) != 1 {
		t.Fatal("branch label lost")
	}
	p.write(13, "session/fork", map[string]string{"id": userID})
	if errorCode(p.response(13)) != nil {
		t.Fatal("message fork failed")
	}
	p.write(14, "shutdown", nil)
	p.response(14)
	if code := <-p.done; code != exitOK {
		t.Fatalf("RPC exit %d", code)
	}
}

func TestRPCFollowUpAllDelivery(t *testing.T) {
	t.Chdir(t.TempDir())
	entered := make(chan struct{})
	release := make(chan struct{})
	received := make(chan string, 3)
	calls := 0
	client := modeClient(func(ctx context.Context, req model.Request, onText func(string) error) (model.Result, error) {
		calls++
		received <- req.Messages[len(req.Messages)-1].Blocks[0].Value
		if calls == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return model.Result{}, ctx.Err()
			}
		}
		return textReply("done", onText)
	})
	app := stage4App(t, client, "", &bytes.Buffer{}, &bytes.Buffer{})
	p := newPeer(t, app, "--agent-dir", t.TempDir())
	p.write(1, "initialize", map[string]int{"protocol_version": 1})
	p.response(1)
	p.write(2, "queue/mode", map[string]string{"follow_up": "all", "steering": "one-at-a-time"})
	if errorCode(p.response(2)) != nil {
		t.Fatal("queue mode failed")
	}
	p.write(3, "prompt", map[string]string{"text": "initial"})
	p.response(3)
	<-entered
	for id, text := range []string{"next one", "next two"} {
		p.write(id+4, "follow_up", map[string]string{"text": text})
		if errorCode(p.response(id+4)) != nil {
			t.Fatal("follow-up rejected")
		}
	}
	close(release)
	p.terminal()
	p.terminal()
	if <-received != "initial" || <-received != "next one\n\nnext two" {
		t.Fatal("follow-up merging failed")
	}
	p.write(6, "shutdown", nil)
	p.response(6)
	if code := <-p.done; code != exitOK {
		t.Fatal(code)
	}
}
