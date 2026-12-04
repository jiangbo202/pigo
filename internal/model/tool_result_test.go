package model

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestToolResultRejectsCorruptOrMislabeledImages(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	pngBytes := pngData.Bytes()
	for _, tc := range []struct {
		img  Image
		want bool
	}{
		{Image{MediaType: "image/png", Data: pngBytes}, true},
		{Image{MediaType: "image/png", Data: []byte("not an image")}, false},
		{Image{MediaType: "image/jpeg", Data: pngBytes}, false},
		{Image{MediaType: "image/png", Data: pngBytes[:len(pngBytes)/2]}, false},
	} {
		result := Outcome{Images: []Image{tc.img}}
		if got := result.ValidPayload(); got != tc.want {
			t.Errorf("%s, %d bytes: valid = %t, want %t", tc.img.MediaType, len(tc.img.Data), got, tc.want)
		}
	}
}
