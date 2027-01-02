package extensions

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/tools"
)

func extensionFixture(t testing.TB, version int, handshake, call string) resources.Item {
	t.Helper()
	user := t.TempDir()
	dir := filepath.Join(user, "extensions", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m := Manifest{ID: "fixture", Version: "1.0.0", ProtocolMin: version, ProtocolMax: version, Entry: "script",
		Tools: []tools.ExtensionTool{{Name: "listen", Description: "fixture command", Permission: tools.Read, Fields: []tools.Field{{Name: "text", Type: "string", Required: true, Max: 20}}}},
	}
	data, _ := json.Marshal(m)
	handshake = "printf '%s\\n' '" + handshake + "'"
	script := fmt.Sprintf("#!/bin/sh\nIFS= read -r line\n%s\nIFS= read -r line\n%s\n", handshake, call)
	for name, data := range map[string][]byte{"extension.json": data, "script": []byte(script)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	cat, err := resources.Discover(user, "")
	if err != nil {
		t.Fatal(err)
	}
	item, err := cat.Find("extensions", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	return item
}

const handshake = `{"id":1,"result":{"protocol_version":1,"extension_id":"fixture"}}`

func BenchmarkExtensionHandshake(b *testing.B) {
	e, err := Load(extensionFixture(b, Version, handshake, "exit 0"))
	if err != nil {
		b.Fatal(err)
	}
	for _, count := range []int{1, 4} {
		b.Run(fmt.Sprintf("%d-extensions", count), func(b *testing.B) {
			for b.Loop() {
				for range count {
					if err := e.Probe(b.Context()); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

func TestExtensionSuccessProtocolFailureAndCancel(t *testing.T) {
	for _, test := range []struct {
		name, script string
		status       model.ToolStatus
		needle       string
	}{
		{"ok", `printf '%s\n' '{"id":2,"result":{"status":"ok","output":"good"}}'`, model.ToolOK, "good"},
		{"crash", "exit 91", model.ToolFailed, "extension exited"},
		{"protocol", `printf '%s\n' '{"id":99,"result":{}}'`, model.ToolFailed, "mismatched"},
		{"timeout", "sleep 20", model.ToolInterrupted, "deadline"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, err := Load(extensionFixture(t, 1, handshake, test.script))
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Probe(t.Context()); err != nil {
				t.Fatal(err)
			}
			registry, err := tools.Open(t.TempDir(), tools.Policy{})
			if err != nil {
				t.Fatal(err)
			}
			defer registry.Close()
			if err := e.Register(registry); err != nil {
				t.Fatal(err)
			}
			action, out := registry.Prepare(t.Context(), model.ToolCall{Name: "fixture__listen", Arguments: json.RawMessage(`{"text":"check"}`)})
			if action.Apply == nil {
				t.Fatalf("missing tool: %+v", out)
			}
			ctx := context.Background()
			if test.name == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
			}
			result := action.Apply(ctx)
			if result.Status != test.status || !strings.Contains(result.Output, test.needle) {
				t.Fatalf("unexpected result: %+v", result)
			}
		})
	}
}

func TestExtensionVersionMismatch(t *testing.T) {
	if _, err := Load(extensionFixture(t, 2, handshake, "exit 0")); err == nil || !strings.Contains(err.Error(), "incompatible") {
		t.Fatalf("bad manifest accepted: %v", err)
	}
	e, err := Load(extensionFixture(t, 1, strings.Replace(handshake, "fixture", "different", 1), "exit 0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Probe(t.Context()); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("bad handshake accepted: %v", err)
	}
}

func TestExtensionReturnsImagesAndDetails(t *testing.T) {
	// Exercise a response larger than the old text-only frame limit.
	var data bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(&data, image.NewRGBA(image.Rect(0, 0, 240, 240))); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`printf '%%s
' '{"id":2,"result":{"status":"ok","output":"captured","images":[{"media_type":"image/png","data":"%s"}],"details":{"width":640}}}'`,
		base64.StdEncoding.EncodeToString(data.Bytes()))
	e, err := Load(extensionFixture(t, 1, handshake, script))
	if err != nil {
		t.Fatal(err)
	}
	out := e.call(t.Context(), "listen", json.RawMessage(`{"text":"check"}`))
	if out.Status != model.ToolOK || !out.ValidPayload() || len(out.Images) != 1 ||
		!bytes.Equal(out.Images[0].Data, data.Bytes()) || string(out.Details) != `{"width":640}` {
		t.Fatalf("unexpected extension result status=%s output=%q images=%d details=%s", out.Status, out.Output, len(out.Images), out.Details)
	}
}

func TestExtensionHostContextOptIn(t *testing.T) {
	for _, optedIn := range []bool{false, true} {
		t.Run(fmt.Sprintf("opt_in_%t", optedIn), func(t *testing.T) {
			script := `case "$line" in
  *'"host":{"workspace":"/workspace","model":"fake/model","session_id":"session-1","capabilities":["tool_progress","child_session_rpc"]}'*) value=present ;;
  *) value=absent ;;
esac
printf '{"id":2,"result":{"status":"ok","output":"%s"}}\n' "$value"`
			item := extensionFixture(t, 1, handshake, script)
			e, err := Load(item)
			if err != nil {
				t.Fatal(err)
			}
			e.HostContext = optedIn
			ctx := WithHostContext(t.Context(), HostContext{Workspace: "/workspace", Model: "fake/model", SessionID: "session-1"})
			result := e.call(ctx, "listen", json.RawMessage(`{"text":"ping"}`))
			want := "absent"
			if optedIn {
				want = "present"
			}
			if result.Status != model.ToolOK || result.Output != want {
				t.Fatalf("output=%+v want=%q", result, want)
			}
		})
	}
}

func TestExtensionProgressIsBoundToToolCall(t *testing.T) {
	for _, test := range []struct {
		name string
		host bool
		id   int
		ok   bool
	}{
		{"supported", true, 2, true},
		{"wrong call", true, 1, false},
		{"unnegotiated", false, 2, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			script := fmt.Sprintf(`printf '%%s\n' '{"method":"tool/progress","params":{"request_id":%d,"text":"working"}}' '{"id":2,"result":{"status":"ok","output":"done"}}'`, test.id)
			e, err := Load(extensionFixture(t, 1, handshake, script))
			if err != nil {
				t.Fatal(err)
			}
			e.HostContext = test.host
			ctx := WithHostContext(t.Context(), HostContext{SessionID: "parent"})
			var updates []string
			ctx = tools.WithProgress(ctx, func(_ context.Context, text string) error {
				updates = append(updates, text)
				return nil
			})
			out := e.call(ctx, "listen", json.RawMessage(`{"text":"test"}`))
			if test.ok {
				if out.Status != model.ToolOK || out.Output != "done" || len(updates) != 1 || updates[0] != "working" {
					t.Fatalf("out=%+v updates=%v", out, updates)
				}
			} else if out.Status != model.ToolFailed || len(updates) != 0 {
				t.Fatalf("unexpected progress: out=%+v updates=%v", out, updates)
			}
		})
	}
}

func TestExtensionTaskInspectionRequiresActivation(t *testing.T) {
	script := `case "$line" in
  *'"method":"task/inspect","params":{"session_id":"parent","task_id":"TASK1"}'*) printf '%s\n' '{"id":2,"result":{"text":"finished"}}' ;;
  *) exit 1 ;;
esac`
	e, err := Load(extensionFixture(t, 1, handshake, script))
	if err != nil {
		t.Fatal(err)
	}
	e.TaskInspector = true
	if _, err := e.InspectTask(t.Context(), "parent", "TASK1"); err == nil {
		t.Fatal("inactive extension was allowed to inspect a task")
	}
	e.Item.AutoStart = true
	if detail, err := e.InspectTask(t.Context(), "parent", "TASK1"); err != nil || detail != "finished" {
		t.Fatalf("inspection = %q, %v", detail, err)
	}
}

func TestBackgroundWorkerRequiresApprovedUserPackage(t *testing.T) {
	e, err := Load(extensionFixture(t, 1, handshake, "exit 1"))
	if err != nil {
		t.Fatal(err)
	}
	e.TaskInspector, e.TaskMessages = true, true
	e.Item.Origin = "package demo@1.0.0"
	if e.backgroundWorker() {
		t.Fatal("inactive package")
	}
	e.Item.AutoStart = true
	e.Item.Origin = "project package demo@1.0.0"
	if e.backgroundWorker() {
		t.Fatal("project package")
	}
	e.Item.Origin = "package demo@1.0.0"
	if !e.backgroundWorker() {
		t.Fatal("user package missing capability")
	}
	if _, err := e.start(t.Context()); err != resources.ErrPackageInactive {
		t.Fatalf("missing activation accepted: %v", err)
	}
}
