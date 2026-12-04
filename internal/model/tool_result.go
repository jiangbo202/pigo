package model

import (
	"bytes"
	"encoding/json"
	"image"
)

// ValidPayload bounds the binary and structured parts of a single tool result.
func (o Outcome) ValidPayload() bool {
	if !o.ValidPayloadSize() {
		return false
	}
	for _, img := range o.Images {
		conf, format, err := image.DecodeConfig(bytes.NewReader(img.Data))
		if err != nil || "image/"+format != img.MediaType || conf.Width <= 0 || conf.Height <= 0 ||
			conf.Width > 16000 || conf.Height > 16000 || int64(conf.Width)*int64(conf.Height) > 32_000_000 {
			return false
		}
		if _, _, err := image.Decode(bytes.NewReader(img.Data)); err != nil {
			return false
		}
	}
	return true
}

// ValidPayloadSize validates historical data without decoding every stored image.
func (o Outcome) ValidPayloadSize() bool {
	bytes := 0
	for _, image := range o.Images {
		bytes += len(image.Data)
		if !image.Valid() || bytes > 1<<20 || len(o.Images) > 4 {
			return false
		}
	}
	return len(o.Details) == 0 || (len(o.Details) <= 64<<10 && json.Valid(o.Details))
}

// WireText encodes the legacy tool result. Image content has its own
// provider-specific encoding, and details are available to event consumers.
func (o Outcome) WireText() (string, error) {
	o.Images, o.Details = nil, nil
	data, err := json.Marshal(o)
	return string(data), err
}

func (o Outcome) Clone() Outcome {
	if o.ExitCode != nil {
		code := *o.ExitCode
		o.ExitCode = &code
	}
	o.Images = append([]Image(nil), o.Images...)
	for i := range o.Images {
		o.Images[i].Data = append([]byte(nil), o.Images[i].Data...)
	}
	o.Details = append(json.RawMessage(nil), o.Details...)
	return o
}
