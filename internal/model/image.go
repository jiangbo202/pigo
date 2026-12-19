package model

import (
	"bytes"
	"errors"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"slices"
)

// MaxImageInputBytes bounds the raw bytes read for a local image attachment.
const MaxImageInputBytes = 16 << 20

func NormalizeImage(raw []byte) (*Image, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || !slices.Contains([]string{"png", "jpeg", "webp", "gif", "bmp"}, format) || cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > 16000 || cfg.Height > 16000 || int64(cfg.Width)*int64(cfg.Height) > 32_000_000 {
		return nil, errors.New("invalid, unsupported, or oversized image")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("cannot decode the image")
	}
	if format == "gif" {
		canvas := image.Rect(0, 0, cfg.Width, cfg.Height)
		if img.Bounds() != canvas {
			frame := image.NewNRGBA(canvas)
			draw.Draw(frame, img.Bounds(), img, img.Bounds().Min, draw.Src)
			img = frame
		}
	}
	mime := "image/" + format
	// Keep attachment snapshots in the two formats supported by the model adapters.
	if format != "png" && format != "jpeg" && max(cfg.Width, cfg.Height) <= 2048 {
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, img); err != nil {
			return nil, errors.New("cannot convert the image to PNG")
		}
		raw, mime = encoded.Bytes(), "image/png"
	}
	const maxSide = 1600
	if len(raw) > 1<<20 || max(cfg.Width, cfg.Height) > 2048 {
		size := max(cfg.Width, cfg.Height)
		w, h := max(1, cfg.Width*maxSide/max(size, maxSide)), max(1, cfg.Height*maxSide/max(size, maxSide))
		resized := image.NewRGBA(image.Rect(0, 0, w, h))
		origin := img.Bounds().Min
		for y := range h {
			for x := range w {
				resized.Set(x, y, img.At(origin.X+x*cfg.Width/w, origin.Y+y*cfg.Height/h))
			}
		}
		var compressed bytes.Buffer
		if err := jpeg.Encode(&compressed, resized, &jpeg.Options{Quality: 75}); err != nil {
			return nil, errors.New("cannot resize the image")
		}
		raw, mime = compressed.Bytes(), "image/jpeg"
	}
	result := Image{MediaType: mime, Data: raw}
	if !result.Valid() {
		return nil, errors.New("image exceeds the encoded attachment limit")
	}
	return &result, nil
}
