package streamhttp

import (
	"encoding/json"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
)

func ClassifyStreamError(raw json.RawMessage) error {
	var failure struct {
		Code    string
		Type    string
		Message string
	}
	if json.Unmarshal(raw, &failure) != nil {
		return nil
	}
	if err := ClassifyProviderError(failure.Code, failure.Message); err != nil {
		return err
	}
	return ClassifyProviderError(failure.Type, "")
}

func ClassifyProviderError(code, message string) error {
	switch code {
	case "context_length_exceeded", "context_window_exceeded", "model_context_window_exceeded":
		return model.ErrContextOverflow
	case "rate_limit_exceeded", "rate_limit_error", "too_many_requests":
		return model.ErrRateLimit
	case "insufficient_quota", "usage_limit_reached", "billing_hard_limit_reached":
		return model.ErrQuota
	case "overloaded_error", "server_error", "api_error", "service_unavailable", "timeout":
		return model.ErrTransient
	}
	message = strings.ToLower(message)
	for _, phrase := range []string{
		"prompt is too long", "prompt too long", "exceeds the context window", "maximum context length",
		"context window exceeded", "context window exceeds limit", "exceeds the available context size",
	} {
		if strings.Contains(message, phrase) {
			return model.ErrContextOverflow
		}
	}
	return nil
}
