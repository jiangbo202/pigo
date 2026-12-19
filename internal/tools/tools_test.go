package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
)

func openTestRegistry(t *testing.T, policy Policy) (*Registry, string) {
	t.Helper()
	dir := t.TempDir()
	registry, err := Open(dir, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { registry.Close() })
	return registry, dir
}

func prepare(r *Registry, ctx context.Context, name, args string) (Action, model.Outcome) {
	return r.Prepare(ctx, model.ToolCall{Name: name, Arguments: json.RawMessage(args)})
}

func invoke(r *Registry, ctx context.Context, name, args string) model.Outcome {
	action, result := prepare(r, ctx, name, args)
	if action.Apply != nil {
		return action.Apply(ctx)
	}
	return result
}

func put(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func TestRead(t *testing.T) {
	r, dir := openTestRegistry(t, Policy{})
	put(t, filepath.Join(dir, "notes"), "first\n中文 🐷\nthird\n", 0600)
	put(t, filepath.Join(dir, "binary"), "\x00\xff", 0600)
	put(t, filepath.Join(dir, "large"), strings.Repeat("中文", maxReadBytes), 0600)
	put(t, filepath.Join(dir, "huge"), strings.Repeat("x", maxFileBytes+1), 0600)
	external := filepath.Join(t.TempDir(), "external")
	put(t, external, "outside", 0600)
	if err := os.Symlink(external, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("notes", filepath.Join(dir, "inside")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args      string
		status    model.ToolStatus
		output    string
		truncated bool
	}{
		{args: `{"path":"./inside","start_line":2,"end_line":2}`, status: model.ToolOK, output: "中文 🐷\n"},
		{args: `{"path":"notes","start_line":4}`, status: model.ToolFailed, output: "line range"},
		{args: `{"path":"missing"}`, status: model.ToolFailed},
		{args: `{"path":"binary"}`, status: model.ToolFailed, output: "not UTF-8 text"},
		{args: `{"path":"large"}`, status: model.ToolOK, output: "[output truncated]", truncated: true},
		{args: `{"path":"huge"}`, status: model.ToolFailed, output: "1 MiB"},
		{args: `{"path":"escape"}`, status: model.ToolFailed},
		{args: `{"path":"../outside"}`, status: model.ToolFailed, output: "workspace-relative"},
		{args: `{"path":"notes","path":"inside"}`, status: model.ToolInvalid, output: "duplicate"},
		{args: `{"path":"notes","start_line":null}`, status: model.ToolInvalid, output: "null"},
		{args: `{"path":"notes","start_line":1.1}`, status: model.ToolInvalid, output: "integer"},
	} {
		got := invoke(r, context.Background(), "read", tc.args)
		if got.Status != tc.status || got.Truncated != tc.truncated || !strings.Contains(got.Output, tc.output) {
			t.Errorf("read(%s) = %+v", tc.args, got)
		}
	}
}

func TestReadProjectImagesWithResolvedNames(t *testing.T) {
	r, dir := openTestRegistry(t, Policy{})
	if err := os.Mkdir(filepath.Join(dir, "项目 图像"), 0700); err != nil {
		t.Fatal(err)
	}
	const pngName = "项目 图像/截图 甲.png"
	const gifName = "项目 图像/截图 乙"
	var pngBytes, gifBytes bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&pngBytes, img); err != nil {
		t.Fatal(err)
	}
	img.Set(0, 0, color.RGBA{B: 255, A: 255})
	if err := gif.Encode(&gifBytes, img, nil); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, pngName), pngBytes.String(), 0600)
	put(t, filepath.Join(dir, gifName), gifBytes.String(), 0600)
	first := invoke(r, t.Context(), "read", `{"path":"项目　图像/截图 甲.png"}`)
	second := invoke(r, t.Context(), "read", `{"path":"项目 图像/截图 乙","start_line":2}`)
	for _, tc := range []struct {
		result model.Outcome
		path   string
	}{
		{first, pngName}, {second, gifName},
	} {
		if tc.result.Status != model.ToolOK || tc.result.Output != "Read image file "+tc.path+" [image/png]" ||
			len(tc.result.Images) != 1 || !tc.result.ValidPayload() {
			t.Fatalf("incorrect image result for %s: %s %s", tc.path, tc.result.Status, tc.result.Output)
		}
	}
	if bytes.Equal(first.Images[0].Data, second.Images[0].Data) {
		t.Fatal("distinct image reads returned identical data")
	}
	put(t, filepath.Join(dir, "伪装.png"), "BM 普通文本\n第二行\n", 0600)
	if got := invoke(r, t.Context(), "read", `{"path":"伪装.png","start_line":2}`); got.Status != model.ToolOK || got.Output != "第二行\n" || len(got.Images) != 0 {
		t.Fatalf("image detection changed text reads: %+v", got)
	}
	put(t, filepath.Join(dir, "损坏的图片.png"), pngBytes.String()[:12], 0600)
	if got := invoke(r, t.Context(), "read", `{"path":"损坏的图片.png"}`); got.Status != model.ToolFailed || !strings.Contains(got.Output, "损坏的图片.png") || len(got.Images) != 0 {
		t.Fatalf("invalid image should report its path without a payload: %+v", got)
	}
	outside := filepath.Join(t.TempDir(), "outside.png")
	put(t, outside, pngBytes.String(), 0600)
	if err := os.Symlink(outside, filepath.Join(dir, "逃逸 PNG.png")); err != nil {
		t.Fatal(err)
	}
	if got := invoke(r, t.Context(), "read", `{"path":"逃逸 PNG.png"}`); got.Status != model.ToolFailed || len(got.Images) != 0 {
		t.Fatalf("out-of-workspace image was read: %+v", got)
	}
}

func TestFileToolPathSpellings(t *testing.T) {
	ctx := t.Context()
	r, dir := openTestRegistry(t, Policy{Write: true})
	put(t, filepath.Join(dir, "中文　说明.txt"), "fullwidth", 0600)
	put(t, filepath.Join(dir, "中文 说明.txt"), "ascii", 0600)
	put(t, filepath.Join(dir, "截图 下午 1.00.00\u202fPM.txt"), "screenshot", 0600)
	put(t, filepath.Join(dir, "Capture d’e\u0301cran.txt"), "accent", 0600)
	put(t, filepath.Join(dir, "已有 文档.txt"), "old text", 0600)
	for _, tc := range []struct{ path, text string }{
		{"中文　说明.txt", "fullwidth"}, {"中文 说明.txt", "ascii"},
		{"截图 下午 1.00.00 PM.txt", "screenshot"}, {"Capture d'écran.txt", "accent"},
		{"已有　文档.txt", "old text"},
	} {
		args, _ := json.Marshal(map[string]string{"path": tc.path})
		if got := invoke(r, ctx, "read", string(args)); got.Status != model.ToolOK || got.Output != tc.text {
			t.Errorf("read %q = %+v", tc.path, got)
		}
	}
	edit, result := prepare(r, ctx, "edit", `{"path":"已有　文档.txt","old_text":"old","new_text":"new"}`)
	if edit.Change == nil || edit.Change.Path != "已有 文档.txt" {
		t.Fatalf("edit did not preview the resolved path: %+v %+v", edit.Change, result)
	}
	if got := edit.Apply(ctx); got.Status != model.ToolOK {
		t.Fatalf("edit failed: %+v", got)
	}
	assertFile(t, filepath.Join(dir, "已有 文档.txt"), "new text", 0600)
	if got := invoke(r, ctx, "write", `{"path":"已有　文档.txt","content":"new file"}`); got.Status != model.ToolOK {
		t.Fatalf("write exact spelling: %+v", got)
	}
	assertFile(t, filepath.Join(dir, "已有　文档.txt"), "new file", 0600)
	assertFile(t, filepath.Join(dir, "已有 文档.txt"), "new text", 0600)
	if err := os.Symlink("does-not-exist", filepath.Join(dir, "broken　name")); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "broken name"), "different file", 0600)
	if got := invoke(r, ctx, "read", `{"path":"broken　name"}`); got.Status != model.ToolFailed {
		t.Fatalf("read fell back from an existing dangling link: %+v", got)
	}
}

func TestEditAndWrite(t *testing.T) {
	ctx := context.Background()
	r, dir := openTestRegistry(t, Policy{Write: true})
	path := filepath.Join(dir, "target")
	put(t, path, "start unique end", 0750)
	for _, args := range []string{
		`{"path":"target","old_text":"missing","new_text":"x"}`,
		`{"path":"target","old_text":"t","new_text":"x"}`,
	} {
		if out := invoke(r, ctx, "edit", args); out.Status != model.ToolFailed {
			t.Fatalf("unexpected edit result: %+v", out)
		}
	}
	const edit = `{"path":"target","old_text":"unique","new_text":"modified"}`
	action, result := prepare(r, ctx, "edit", edit)
	if action.Apply == nil || !strings.Contains(action.Preview, "+start modified end") {
		t.Fatalf("preview missing, result = %+v", result)
	}
	put(t, path, "external change", 0750)
	if out := action.Apply(ctx); out.Status != model.ToolFailed || !strings.Contains(out.Output, "changed after preview") {
		t.Fatalf("edit did not detect conflict: %+v", out)
	}
	assertFile(t, path, "external change", 0750)
	put(t, path, "start unique end", 0750)
	if out := invoke(r, ctx, "edit", edit); out.Status != model.ToolOK {
		t.Fatalf("edit failed: %+v", out)
	}
	assertFile(t, path, "start modified end", 0750)
	if out := invoke(r, ctx, "edit", edit); out.Status != model.ToolFailed {
		t.Fatalf("unexpected repeat edit: %+v", out)
	}

	const overwrite = `{"path":"target","content":"replacement","overwrite":true}`
	if out := invoke(r, ctx, "write", overwrite); out.Status != model.ToolDenied {
		t.Fatalf("unexpected overwrite: %+v", out)
	}
	if out := invoke(r, ctx, "write", `{"path":"target","content":"replacement"}`); out.Status != model.ToolFailed {
		t.Fatalf("unexpected clobber: %+v", out)
	}

	newPath := filepath.Join(dir, "fresh")
	const create = `{"path":"fresh","content":"created"}`
	action, result = prepare(r, ctx, "write", create)
	if action.Apply == nil {
		t.Fatalf("cannot prepare creation: %+v", result)
	}
	put(t, newPath, "racing writer", 0600)
	if out := action.Apply(ctx); out.Status != model.ToolFailed {
		t.Fatalf("did not reject concurrent creation: %+v", out)
	}
	assertFile(t, newPath, "racing writer", 0600)
	if err := os.Remove(newPath); err != nil {
		t.Fatal(err)
	}
	if out := invoke(r, ctx, "write", create); out.Status != model.ToolOK {
		t.Fatalf("creation failed: %+v", out)
	}
	assertFile(t, newPath, "created", 0600)

	replacer, err := Open(dir, Policy{Write: true, Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	defer replacer.Close()
	if out := invoke(replacer, ctx, "write", overwrite); out.Status != model.ToolOK {
		t.Fatalf("overwrite failed: %+v", out)
	}
	assertFile(t, path, "replacement", 0750)
	for _, entry := range mustReadDir(t, dir) {
		if strings.HasPrefix(entry.Name(), ".pigo-") {
			t.Fatalf("leaked temporary file %s", entry.Name())
		}
	}
}

func TestWriteDirectorySwap(t *testing.T) {
	r, dir := openTestRegistry(t, Policy{Write: true})
	parent := filepath.Join(dir, "sub")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	action, result := prepare(r, context.Background(), "write", `{"path":"sub/file","content":"payload"}`)
	if action.Apply == nil {
		t.Fatalf("cannot prepare creation: %+v", result)
	}
	if err := os.Rename(parent, parent+"-old"); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, parent); err != nil {
		t.Fatal(err)
	}
	if out := action.Apply(context.Background()); out.Status != model.ToolFailed {
		t.Fatalf("escaped workspace: %+v", out)
	}
	if len(mustReadDir(t, outside)) != 0 || len(mustReadDir(t, parent+"-old")) != 0 {
		t.Fatal("unexpected file after directory swap")
	}
}

func TestShell(t *testing.T) {
	r, dir := openTestRegistry(t, Policy{Shell: true})
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "test secret")
	ctx := context.Background()
	out := invoke(r, ctx, "bash", `{"cwd":"sub","command":"printf '%s\\n' \"${PWD##*/}\"; printf 'err\\n' >&2; test -z \"$DEEPSEEK_API_KEY\" && (exit 7) | cat"}`)
	if out.Status != model.ToolFailed || out.ExitCode == nil || *out.ExitCode != 7 ||
		!strings.Contains(out.Output, "sub\n") || !strings.Contains(out.Output, "err\n") {
		t.Fatalf("unexpected shell result: %+v", out)
	}
	out = invoke(r, ctx, "bash", `{"command":"printf '%0300d' 0; exit 3","output_limit":100}`)
	if out.Status != model.ToolFailed || out.ExitCode == nil || *out.ExitCode != 3 ||
		!out.Truncated || len(out.Output) > 100 || !strings.Contains(out.Output, "[output truncated]") {
		t.Fatalf("unexpected truncated shell result: %+v", out)
	}
	out = invoke(r, ctx, "bash", `{"command":"(sleep 2; touch timed-out) & wait","timeout_seconds":1}`)
	if out.Status != model.ToolInterrupted || out.ExitCode == nil || !strings.Contains(out.Output, "deadline exceeded") {
		t.Fatalf("unexpected timeout result: %+v", out)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	canceled := make(chan model.Outcome, 1)
	go func() {
		canceled <- invoke(r, cancelCtx, "bash", `{"command":"(sleep 2; touch canceled) & touch running; wait"}`)
	}()
	t.Cleanup(cancel)
	timer := time.After(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "running")); err == nil {
			break
		}
		select {
		case <-timer:
			t.Fatal("command never started")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case out := <-canceled:
		if out.Status != model.ToolInterrupted || out.ExitCode == nil {
			t.Fatalf("unexpected cancel result: %+v", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("process group did not stop")
	}
	time.Sleep(2 * time.Second)
	for _, name := range []string{"timed-out", "canceled"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("descendant of %s command survived: %v", name, err)
		}
	}
}

func assertFile(t *testing.T, path, want string, mode os.FileMode) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("%s = %q, err = %v, want %q", filepath.Base(path), data, err, want)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != mode {
		t.Fatalf("stat %s = %v, err = %v, want mode %s", filepath.Base(path), info, err, mode)
	}
}

func mustReadDir(t *testing.T, path string) []os.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}
