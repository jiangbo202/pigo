package config

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jiangbo202/pigo/internal/model"
)

const modelOverridesFile = "model-overrides.json"

type ModelOverride struct {
	ThinkingLevels  *[]model.Thinking `json:"thinkingLevels,omitempty"`
	DefaultThinking *model.Thinking   `json:"defaultThinking,omitempty"`
	FastMode        *bool             `json:"fastMode,omitempty"`
}

func readModelOverrides(dir string) (map[string]json.RawMessage, error) {
	data, err := configFile(dir, modelOverridesFile)
	if err != nil || data == "" {
		return make(map[string]json.RawMessage), err
	}
	return object([]byte(data))
}

func LoadModelOverrides(dir string) (map[string]ModelOverride, error) {
	entries, err := readModelOverrides(dir)
	if err != nil {
		return nil, err
	}
	result := make(map[string]ModelOverride, len(entries))
	for name, raw := range entries {
		var entry ModelOverride
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, fmt.Errorf("%s: invalid override for %q", modelOverridesFile, name)
		}
		result[name] = entry
	}
	return result, nil
}

func (o ModelOverride) Apply(name string, base model.Selection) (model.Capabilities, error) {
	controls := base.Model.Controls()
	if base.Protocol != "openai-chat-completions" {
		return controls, fmt.Errorf("%s uses a protocol without editable model capabilities", name)
	}
	if o.ThinkingLevels != nil {
		controls.ThinkingLevels = *o.ThinkingLevels
		if !slices.Contains(controls.ThinkingLevels, controls.DefaultThinking) {
			controls.DefaultThinking = ""
		}
	}
	if o.DefaultThinking != nil {
		controls.DefaultThinking = *o.DefaultThinking
	}
	if o.FastMode != nil {
		controls.FastMode = *o.FastMode
	}
	if err := controls.Validate(); err != nil {
		return controls, fmt.Errorf("%s: %w", name, err)
	}
	if validator, ok := base.Client.(interface {
		ValidateCapabilities(model.Capabilities) error
	}); ok {
		if err := validator.ValidateCapabilities(controls); err != nil {
			return controls, fmt.Errorf("%s: %w", name, err)
		}
	}
	return controls, nil
}

func SaveModelOverride(dir, name string, base model.Selection, patch *ModelOverride) error {
	var validationErr error
	err := changeUserJSON(dir, modelOverridesFile, readModelOverrides, func(entries map[string]json.RawMessage) bool {
		raw, exists := entries[name]
		if patch == nil {
			delete(entries, name)
			return exists
		}
		var current ModelOverride
		if exists && json.Unmarshal(raw, &current) != nil {
			validationErr = fmt.Errorf("invalid override for %q", name)
			return false
		}
		if patch.ThinkingLevels != nil {
			current.ThinkingLevels = patch.ThinkingLevels
			if current.DefaultThinking != nil && !slices.Contains(*patch.ThinkingLevels, *current.DefaultThinking) {
				current.DefaultThinking = nil
			}
		}
		if patch.DefaultThinking != nil {
			current.DefaultThinking = patch.DefaultThinking
		}
		if patch.FastMode != nil {
			current.FastMode = patch.FastMode
		}
		if _, validationErr = current.Apply(name, base); validationErr != nil {
			return false
		}
		entries[name], _ = json.Marshal(current)
		return true
	})
	if err != nil {
		return err
	}
	return validationErr
}
