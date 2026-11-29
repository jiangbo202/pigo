package chatgpt

import (
	"encoding/json"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestResponsesEncodeUserImage(t *testing.T) {
	body, err := encodeRequest(model.Request{ModelID: "fixture", Messages: []model.Message{{Role: model.User, Blocks: []model.Block{
		{Value: "Look at the screenshot"}, {Image: &model.Image{MediaType: "image/jpeg", Data: []byte{1, 2, 3}}},
	}}}}, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Input []struct{ Content []map[string]string } `json:"input"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Input) != 1 || len(payload.Input[0].Content) != 2 ||
		payload.Input[0].Content[1]["image_url"] != "data:image/jpeg;base64,AQID" {
		t.Fatal("incorrect Responses image content")
	}
}
