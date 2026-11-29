package cli

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/image/draw"

	"github.com/jiangbo202/pigo/internal/model"
)

type imagePreviewMode uint8

const (
	colorImagePreview imagePreviewMode = iota
	kittyImagePreview
	itermImagePreview
	itermViewportPreview
)

// iTerm2 placements cannot be cropped or deleted during viewport scrolling.
// Use its inline protocol only for the final, append-only primary-screen history.
func terminalHistoryPreviewMode(env func(string) string) imagePreviewMode {
	if env != nil && env("TMUX") == "" && env("STY") == "" {
		switch strings.ToLower(env("TERM_PROGRAM")) {
		case "iterm.app", "wezterm":
			return itermImagePreview
		}
	}
	return terminalPreviewMode(env)
}

func terminalPreviewMode(env func(string) string) imagePreviewMode {
	if env == nil || env("TMUX") != "" || env("STY") != "" {
		return colorImagePreview
	}
	switch env("TERM_PROGRAM") {
	case "iTerm.app", "WezTerm":
		return itermViewportPreview
	case "ghostty":
		return kittyImagePreview
	}
	switch env("TERM") {
	case "xterm-kitty", "xterm-ghostty":
		return kittyImagePreview
	default:
		return colorImagePreview
	}
}

func terminalImagePreview(input *model.Image, available int, mode imagePreviewMode) string {
	if input == nil || !input.Valid() || available < 4 {
		return ""
	}
	img, _, err := image.Decode(bytes.NewReader(input.Data))
	if err != nil {
		return ""
	}
	bounds := img.Bounds()
	if bounds.Empty() {
		return ""
	}
	if mode == itermImagePreview {
		cols := min(160, available-1)
		// Send the complete encoded snapshot once. inline=1 is essential:
		// omitting it invokes the terminal's file-download flow.
		return fmt.Sprintf("\x1b]1337;File=inline=1;size=%d;width=%d;height=auto;preserveAspectRatio=1:%s\a\n",
			len(input.Data), cols, base64.StdEncoding.EncodeToString(input.Data))
	}
	maxCols, maxRows := min(120, (bounds.Dx()+1)/2), min(36, (bounds.Dy()+1)/2)
	if mode == kittyImagePreview {
		maxCols, maxRows = 58, 16
	}
	cols := min(maxCols, available-1)
	rows := max(1, (cols*bounds.Dy()+bounds.Dx())/(2*bounds.Dx()))
	if rows > maxRows {
		cols = min(cols, max(1, (2*maxRows*bounds.Dx()+bounds.Dy()/2)/bounds.Dy()))
		rows = maxRows
	}
	if mode == kittyImagePreview {
		return renderKittyRows(img, cols, rows)
	}
	return renderColorRows(img, cols, rows)
}

func scalePreview(img image.Image, width, height int) *image.NRGBA {
	pixels := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(pixels, pixels.Bounds(), img, img.Bounds(), draw.Src, nil)
	return pixels
}

func renderColorRows(img image.Image, cols, rows int) string {
	scaled := scalePreview(img, 2*cols, 2*rows)
	var out strings.Builder
	for row := range rows {
		for col := range cols {
			var pixels [4]color.NRGBA
			for i := range pixels {
				pixels[i] = scaled.NRGBAAt(2*col+i%2, 2*row+i/2)
			}
			mask, fg, bg := previewQuadrant(pixels)
			fmt.Fprintf(&out, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm%c", fg.R, fg.G, fg.B, bg.R, bg.G, bg.B, quadrantGlyphs[mask])
		}
		out.WriteString("\x1b[0m\n")
	}
	return out.String()
}

// Each bit marks a foreground quadrant, starting at the top left.
var quadrantGlyphs = []rune(" ▘▝▀▖▌▞▛▗▚▐▜▄▙▟█")

func previewQuadrant(pixels [4]color.NRGBA) (int, color.NRGBA, color.NRGBA) {
	if pixels[0] == pixels[1] && pixels[0] == pixels[2] && pixels[0] == pixels[3] {
		return 0, color.NRGBA{}, pixels[0]
	}
	// Find the two colors that best represent the four samples. Masks 8–14
	// are equivalent to 7–1 with the foreground and background swapped.
	bestError := 4*3*255*255 + 1
	var bestMask int
	var foreground, background color.NRGBA
	for mask := 1; mask < 8; mask++ {
		var sums [2][3]int
		var counts [2]int
		for i, pixel := range pixels {
			group := (mask >> i) & 1
			sums[group][0] += int(pixel.R)
			sums[group][1] += int(pixel.G)
			sums[group][2] += int(pixel.B)
			counts[group]++
		}
		var colors [2]color.NRGBA
		for group, sum := range sums {
			n := counts[group]
			colors[group] = color.NRGBA{R: uint8((sum[0] + n/2) / n), G: uint8((sum[1] + n/2) / n), B: uint8((sum[2] + n/2) / n), A: 255}
		}
		var difference int
		for i, pixel := range pixels {
			difference += previewDistance(pixel, colors[(mask>>i)&1])
		}
		if difference < bestError {
			bestError, bestMask = difference, mask
			background, foreground = colors[0], colors[1]
		}
	}
	return bestMask, foreground, background
}

func previewDistance(a, b color.NRGBA) int {
	r, g, bDiff := int(a.R)-int(b.R), int(a.G)-int(b.G), int(a.B)-int(b.B)
	return r*r + g*g + bDiff*bDiff
}

func renderKittyRows(img image.Image, cols, rows int) string {
	// Each row owns one strip of pixels, so scrolling or resizing with
	// Bubble Tea's line renderer can paint and clip the preview normally.
	const cellWidth, cellHeight = 16, 32
	width := min(cols*cellWidth, img.Bounds().Dx())
	stripHeight := min(cellHeight, max(1, (img.Bounds().Dy()+rows/2)/rows))
	height := rows * stripHeight
	pixels := scalePreview(img, width, height)
	var out strings.Builder
	var imageBytes bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	for row := range rows {
		top := row * stripHeight
		imageBytes.Reset()
		if err := encoder.Encode(&imageBytes, pixels.SubImage(image.Rect(0, top, width, top+stripHeight))); err != nil {
			return renderColorRows(img, cols, rows)
		}
		encoded := base64.StdEncoding.EncodeToString(imageBytes.Bytes())
		renderKittyRow(&out, cols, encoded)
	}
	return out.String()
}

func renderKittyRow(out *strings.Builder, cols int, encoded string) {
	id := (rand.Uint32() & 0xffffff) | 1
	params := fmt.Sprintf("a=T,f=100,q=2,U=1,i=%d,c=%d,r=1,", id, cols)
	for len(encoded) != 0 {
		n := min(4096, len(encoded))
		more := 0
		if n < len(encoded) {
			more = 1
		}
		fmt.Fprintf(out, "\x1b_G%sm=%d;%s\x1b\\", params, more, encoded[:n])
		params, encoded = "", encoded[n:]
	}
	// The first cell selects tile row zero and column zero. Later cells
	// inherit the row and advance the column in the terminal.
	fmt.Fprintf(out, "\x1b[38;2;%d;%d;%dm\U0010EEEE\u0305\u0305", id>>16, (id>>8)&255, id&255)
	out.WriteString(strings.Repeat("\U0010EEEE", cols-1))
	out.WriteString("\x1b[0m\n")
}

var viewportImageMarker = regexp.MustCompile("\x1b\\]777;pigo-image=([0-9]+),([0-9]+)\a")

// Place a single cropped bitmap after its reserved rows have been painted.
// This keeps the renderer's later row clears from erasing the image above it.
func (m *screen) renderViewportImages(view string) string {
	if m.log.imageMode != itermViewportPreview {
		return view
	}
	lines := strings.Split(view, "\n")
	for start := 0; start < len(lines); start++ {
		match := viewportImageMarker.FindStringSubmatch(lines[start])
		if match == nil {
			continue
		}
		index, _ := strconv.Atoi(match[1])
		firstRow, _ := strconv.Atoi(match[2])
		end := start
		for end+1 < len(lines) {
			next := viewportImageMarker.FindStringSubmatch(lines[end+1])
			if next == nil || next[1] != match[1] {
				break
			}
			end++
		}
		for row := start; row <= end; row++ {
			lines[row] = viewportImageMarker.ReplaceAllString(lines[row], "")
		}
		if index < len(m.log.chunks) && m.log.chunks[index].image != nil {
			input := m.log.chunks[index].image
			img, _, err := image.Decode(bytes.NewReader(input.Data))
			if err == nil {
				bounds := img.Bounds()
				cols, rows := viewportImageSize(input, m.pager.Width, m.log.previewWidth)
				top := bounds.Min.Y + firstRow*bounds.Dy()/rows
				bottom := bounds.Min.Y + min(rows, firstRow+end-start+1)*bounds.Dy()/rows
				crop := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bottom-top))
				draw.Copy(crop, image.Point{}, img, image.Rect(bounds.Min.X, top, bounds.Max.X, bottom), draw.Src, nil)
				var encoded bytes.Buffer
				if png.Encode(&encoded, crop) == nil {

					up := ""
					if end > start {
						up = fmt.Sprintf("\x1b[%dA", end-start)
					}
					lines[end] += fmt.Sprintf("\x1b7\r%s\x1b]1337;File=inline=1;size=%d;width=%d;height=%d;preserveAspectRatio=0:%s\a\x1b8",
						up, encoded.Len(), cols, end-start+1, base64.StdEncoding.EncodeToString(encoded.Bytes()))
				}
			}
		}
		start = end
	}
	return strings.Join(lines, "\n")
}

func previewAvailable(width, preferred int) int {
	if preferred <= 0 {
		return width
	}
	return min(width, preferred+1)
}

// Reserve cell rows with a 1:2 cell aspect ratio, matching the fallback renderer.
func viewportImageSize(input *model.Image, width, preferred int) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(input.Data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return 1, 1
	}
	if preferred <= 0 {
		preferred = 80
	}
	cols := max(1, min(preferred, width-1))
	rows := max(1, (cols*cfg.Height+cfg.Width)/(2*cfg.Width))
	if rows > 36 {
		rows = 36
		cols = max(1, min(cols, 72*cfg.Width/cfg.Height))
	}
	return cols, rows
}
