package messages

import (
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestMessagesEncodeUserImage(t *testing.T) {
	payload, err := encode(model.Request{ModelID: "fixture", Messages: []model.Message{{Role: model.User, Blocks: []model.Block{
		{Value: "Look at the screenshot"}, {Image: &model.Image{MediaType: "image/png", Data: []byte{1, 2, 3}}},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 1 || len(payload.Messages[0].Content) != 2 {
		t.Fatal("text and image were not preserved")
	}
	image := payload.Messages[0].Content[1]
	if image.Type != "image" || image.Source == nil || image.Source.Type != "base64" || image.Source.MediaType != "image/png" {
		t.Fatal("incorrect Messages image content")
	}
}
