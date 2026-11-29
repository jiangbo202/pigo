package cli

import (
	"bytes"
	"encoding/base64"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/jiangbo202/pigo/internal/resources"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/image/bmp"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestAdditionalImageFormatsThroughPrompt(t *testing.T) {
	// A lossless 3×2 WebP with a transparent rightmost column.
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4TBUAAAAvAkAAEA8Q8x/zHwyFAAKgoInofzwA")
	if err != nil {
		t.Fatal(err)
	}
	canvas := image.Rect(0, 0, 3, 2)
	red := color.RGBA{R: 255, A: 255}
	first := image.NewPaletted(image.Rect(1, 0, 3, 2), color.Palette{red})
	second := image.NewPaletted(canvas, color.Palette{color.Black})
	var animated, bitmap bytes.Buffer
	if err := gif.EncodeAll(&animated, &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{1, 1}, Config: image.Config{Width: 3, Height: 2}}); err != nil {
		t.Fatal(err)
	}
	if err := bmp.Encode(&bitmap, first); err != nil {
		t.Fatal(err)
	}
	workspace, downloads := t.TempDir(), t.TempDir()
	for _, tc := range []struct {
		name  string
		data  []byte
		width int
	}{
		{"鸽 子.WeBP", webp, 3},
		{"鸽 子.gif", animated.Bytes(), 3},
		{"鸽 子.bmp", bitmap.Bytes(), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(downloads, tc.name)
			if err := os.WriteFile(path, tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			prompt := path + " 这是啥"
			if !startsWithImagePath(prompt) {
				t.Fatal("absolute image path was interpreted as a command")
			}
			blocks, err := promptAttachments(workspace, prompt, true, nil)
			if err != nil || len(blocks) != 2 || blocks[1].Image == nil || blocks[1].Attachment != path {
				t.Fatalf("expected a snapshot of the image, got %v, %v", blocks, err)
			}
			img := blocks[1].Image
			if img.MediaType != "image/png" || !img.Valid() {
				t.Fatalf("invalid converted attachment: %s", img.MediaType)
			}
			decoded, err := png.Decode(bytes.NewReader(img.Data))
			if err != nil || decoded.Bounds() != image.Rect(0, 0, tc.width, 2) {
				t.Fatalf("unexpected converted PNG: %v, %v", decoded, err)
			}
			r, _, _, _ := decoded.At(1, 0).RGBA()
			if r != 0xffff {
				t.Fatal("the red pixels in the first frame were lost")
			}
			if filepath.Ext(tc.name) == ".gif" {
				if _, _, _, a := decoded.At(0, 0).RGBA(); a != 0 {
					t.Fatal("the first GIF frame lost its original position")
				}
			}
			if filepath.Ext(tc.name) == ".WeBP" {
				if _, _, _, a := decoded.At(2, 0).RGBA(); a != 0 {
					t.Fatal("the WebP lost its transparency")
				}
			}
		})
	}
}

func TestImagePathPromptAndAttachment(t *testing.T) {
	workspace, downloads := t.TempDir(), t.TempDir()
	path := filepath.Join(downloads, "狗 子.JPEG")
	img := image.NewRGBA(image.Rect(0, 0, 2, 3))
	img.Set(0, 0, color.RGBA{R: 250, A: 255})
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, draft := range []string{
		path + " 这是啥",
		strings.ReplaceAll(path, " ", "\\ ") + " 这是啥",
		"\"" + path + "\" 这是啥",
		"@'" + path + "' 这是啥",
		"看看 " + path,
	} {
		if strings.HasPrefix(draft, "/") && !startsWithImagePath(draft) {
			t.Errorf("absolute path was not recognized: %q", draft)
		}
		blocks, err := promptAttachments(workspace, draft, true, nil)
		if err != nil || len(blocks) != 2 || blocks[1].Image == nil || blocks[1].Attachment != path {
			t.Errorf("image was not attached for %q: %v", draft, err)
		}
	}
	if _, err := promptAttachments(workspace, path, false, nil); err == nil || !strings.Contains(err.Error(), "does not accept images") {
		t.Fatalf("expected a vision-model error, got %v", err)
	}
	if startsWithImagePath("/help") {
		t.Fatal("a slash command was recognized as an image")
	}
	if paths := promptFileReferences("Read https://example.com/dog.jpg"); len(paths) != 0 {
		t.Fatal("a remote URL was interpreted as a local file")
	}
}

func TestTerminalImagePreviewAndFallback(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3)), nil); err != nil {
		t.Fatal(err)
	}
	input := &model.Image{MediaType: "image/jpeg", Data: buf.Bytes()}
	for _, terminal := range []string{"iTerm.app", "WezTerm"} {
		t.Run(terminal, func(t *testing.T) {
			env := map[string]string{"TERM_PROGRAM": terminal, "TERM": "xterm-kitty"}
			mode := terminalPreviewMode(func(key string) string { return env[key] })
			preview := terminalImagePreview(input, 60, mode)
			if mode != itermViewportPreview || !strings.Contains(preview, ";48;2;") || strings.Contains(preview, "\x1b]1337;File=") {
				t.Fatal("expected colored preview without terminal file display")
			}
		})
	}
	if preview := terminalImagePreview(input, 60, kittyImagePreview); !strings.Contains(preview, "\x1b_Ga=T,f=100,q=2,U=1") || !strings.ContainsRune(preview, '\U0010EEEE') {
		t.Fatal("Kitty image sequence or placeholder missing")
	}
	if preview := terminalImagePreview(input, 60, colorImagePreview); !strings.Contains(preview, "\x1b[38;2;") || !strings.Contains(preview, ";48;2;") {
		t.Fatal("ANSI preview missing")
	}
}

func TestITermHistorySendsOneCompleteInlineSnapshot(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 484, 634))); err != nil {
		t.Fatal(err)
	}
	input := &model.Image{MediaType: "image/png", Data: buf.Bytes()}
	env := map[string]string{"TERM_PROGRAM": "iTerm.app"}
	lookup := func(key string) string { return env[key] }
	if terminalPreviewMode(lookup) != itermViewportPreview || terminalHistoryPreviewMode(lookup) != itermImagePreview {
		t.Fatal("incorrect live/history image routing")
	}
	preview := terminalImagePreview(input, 112, terminalHistoryPreviewMode(lookup))
	if strings.Count(preview, "\x1b]1337;File=") != 1 || !strings.Contains(preview, "inline=1;") ||
		!strings.Contains(preview, base64.StdEncoding.EncodeToString(buf.Bytes())) {
		t.Fatal("history must send one inline image with the complete snapshot")
	}
	env["TMUX"] = "fixture"
	if terminalHistoryPreviewMode(lookup) != colorImagePreview {
		t.Fatal("multiplexer fallback was lost")
	}
}

func TestColorPreviewResolvesLeftAndRightWithinCell(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for y := 0; y < 2; y++ {
		img.SetNRGBA(0, y, color.NRGBA{R: 255, A: 255})
		img.SetNRGBA(1, y, color.NRGBA{B: 255, A: 255})
	}
	if got := ansi.Strip(renderColorRows(img, 1, 1)); got != "▌\n" {
		t.Fatalf("expected a left-half foreground, got %q", got)
	}
}

func TestColorPreviewUsesMoreDetailWithoutStretchingSmallImages(t *testing.T) {
	for _, test := range []struct{ width, height, available, cols, rows int }{
		{222, 148, 112, 108, 36},
		{222, 148, 41, 40, 13},
		{4, 3, 112, 2, 1},
	} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, test.width, test.height)), nil); err != nil {
			t.Fatal(err)
		}
		img := &model.Image{MediaType: "image/jpeg", Data: buf.Bytes()}
		preview := terminalImagePreview(img, test.available, colorImagePreview)
		lines := strings.Split(strings.TrimSuffix(preview, "\n"), "\n")
		if len(lines) != test.rows || ansi.StringWidth(lines[0]) != test.cols {
			t.Errorf("%dx%d image at %d columns used %dx%d cells, want %dx%d", test.width, test.height,
				test.available, ansi.StringWidth(lines[0]), len(lines), test.cols, test.rows)
		}
	}
}

func TestLiveITermImageCropsWithViewport(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 484, 634))); err != nil {
		t.Fatal(err)
	}
	run := invocation{App: App{Env: func(key string) string {
		if key == "TERM_PROGRAM" {
			return "iTerm.app"
		}
		return ""
	}}}
	m := newScreen(t.Context(), run, nil, resources.Theme{})
	m.log.append(imageOutput(model.Block{Attachment: "鸽子.webp", Image: &model.Image{MediaType: "image/png", Data: encoded.Bytes()}}))
	m.resize(114, 30)
	m.refresh(true)
	for _, key := range []tea.KeyType{tea.KeyPgUp, tea.KeyCtrlEnd} {
		m.Update(tea.KeyMsg{Type: key})
		view := m.View()
		if strings.Count(view, "\x1b]1337;File=inline=1;") != 1 || strings.Contains(view, "pigo-image=") || strings.Contains(view, ";48;2;") {
			t.Fatal("live view did not produce one native bitmap")
		}
	}
	m.resize(62, 12)
	view := m.View()
	if strings.Count(view, "\x1b]1337;File=inline=1;") != 1 || strings.Contains(view, "pigo-image=") {
		t.Fatal("cropped native bitmap missing after resize")
	}
}
