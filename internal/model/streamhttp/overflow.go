package streamhttp

import (
	"encoding/json"
	"strings"
)

func ContextOverflowError(raw json.RawMessage) bool {
	var failure struct {
		Code    string
		Type    string
		Message string
	}
	return json.Unmarshal(raw, &failure) == nil && (IsContextOverflow(failure.Code, failure.Message) || IsContextOverflow(failure.Type, ""))
}

func IsContextOverflow(code, message string) bool {
	switch code {
	case "context_length_exceeded", "context_window_exceeded", "model_context_window_exceeded":
		return true
	}
	message = strings.ToLower(message)
	for _, phrase := range []string{
		"prompt is too long", "prompt too long", "exceeds the context window", "maximum context length",
		"context window exceeded", "context window exceeds limit", "exceeds the available context size",
	} {
		if strings.Contains(message, phrase) {
			return true
		}
	}
	return false
}
