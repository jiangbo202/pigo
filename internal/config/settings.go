package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Settings struct {
	SteeringMode        string
	FollowUpMode        string
	TUIMode             string
	ImagePreview        string
	ImageWidth          int
	AutoCompact         bool
	KeepRecentTokens    int
	Theme               string
	WheelLines          int
	Scrollbar           bool
	EditorPadding       int
	OutputPadding       int
	AutocompleteItems   int
	ModelThinkingLevels map[string]string

	Model                  string
	Stream                 bool
	HideThinkingBlock      bool
	OutputTokens           int
	MaxTurns               int
	MaxToolCalls           int
	MaxOutputBytes         int
	Timeout                time.Duration
	HTTPIdleTimeout        time.Duration
	RetryEnabled           bool
	MaxRetries             int
	RetryBaseDelay         time.Duration
	LogLevel               string
	Write, Overwrite, Bash bool
	AppendInstructions     []string
	EnabledModels          []string
	Sources                map[string]string
}

func LoadSettings(agentDir string, workspace Workspace, env func(string) string, defaultModel string) (Settings, []string, error) {
	s := Settings{
		SteeringMode: "all", FollowUpMode: "one-at-a-time", TUIMode: "fullscreen", ImagePreview: "auto", ImageWidth: 80, AutoCompact: true, Theme: "default", WheelLines: 3, AutocompleteItems: 4,
		Model: defaultModel, MaxToolCalls: 24, KeepRecentTokens: 20000,
		Bash:           true,
		MaxOutputBytes: 512 << 10, HTTPIdleTimeout: 5 * time.Minute,
		RetryEnabled: true, MaxRetries: 3, RetryBaseDelay: 2 * time.Second,
		LogLevel: "off", Sources: make(map[string]string),
	}
	var warnings []string
	load := func(dir, file string, project bool) error {
		data, err := configFile(dir, file)
		if err != nil || len(data) == 0 {
			return err
		}
		return s.apply(data, filepath.Join(dir, file), project, &warnings)
	}
	if err := load(agentDir, "settings.json", false); err != nil {
		return s, warnings, err
	}
	trusted, err := workspace.Trusted(agentDir)
	if err != nil {
		return s, warnings, err
	}
	if trusted {
		for _, dir := range workspace.ProjectDirs() {
			if err := load(dir, ".pigo/settings.json", true); err != nil {
				return s, warnings, err
			}
		}
	} else if hasProjectResources(workspace) {
		warnings = append(warnings, "workspace settings and AGENTS.md skipped; use --trust-workspace to review them")
	}
	for _, entry := range [][2]string{{"model", ModelEnv}, {"stream", "PIGO_STREAM"}, {"outputTokens", "PIGO_MAX_OUTPUT_TOKENS"}, {"logLevel", "PIGO_LOG_LEVEL"}} {
		key, variable := entry[0], entry[1]
		value := env(variable)
		if value == "" {
			continue
		}
		if key == "model" || key == "logLevel" {
			quoted, _ := json.Marshal(value)
			value = string(quoted)
		}
		if err := s.set(key, json.RawMessage(value), variable); err != nil {
			return s, warnings, err
		}
	}
	return s, warnings, nil
}

func hasProjectResources(w Workspace) bool {
	for _, dir := range w.ProjectDirs() {
		for _, entry := range []string{"settings.json", "skills", "templates", "themes", "extensions"} {
			if _, err := os.Lstat(filepath.Join(dir, ".pigo", entry)); err == nil {
				return true
			}
		}
	}
	for dir := w.CWD; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, "AGENTS.md")); err == nil {
			return true
		}
		if dir == w.Root || dir == filepath.Dir(dir) {
			return false
		}
	}
}

func configFile(dir, file string) (string, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	text, err := instructionFile(root, file)
	if err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Join(dir, file), err)
	}
	if text == "" {
		if _, err := root.Lstat(file); err == nil {
			return "", fmt.Errorf("%s: expected a JSON object", filepath.Join(dir, file))
		}
	}
	return text, nil
}

func object(data []byte) (map[string]json.RawMessage, error) {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil || entries == nil {
		return nil, errors.New("expected a JSON object")
	}
	return entries, nil
}

func (s *Settings) apply(data string, source string, project bool, warnings *[]string) error {
	entries, err := object([]byte(data))
	if err != nil {
		return fmt.Errorf("%s: %w", source, err)
	}
	provider, hasProvider := entries["defaultProvider"]
	model, hasModel := entries["defaultModel"]
	if hasProvider || hasModel {
		base := s.Model
		if raw, exists := entries["model"]; exists {
			if err := s.set("model", raw, source); err != nil {
				return err
			}
			base = s.Model
		}
		p, m, _ := strings.Cut(base, "/")
		if hasProvider && (json.Unmarshal(provider, &p) != nil || string(provider) == "null" || p == "" ||
			strings.Contains(p, "/") || strings.TrimSpace(p) != p) {
			return fmt.Errorf("%s: defaultProvider: invalid provider", source)
		}
		if hasModel && (json.Unmarshal(model, &m) != nil || string(model) == "null" || m == "" || strings.TrimSpace(m) != m) {
			return fmt.Errorf("%s: defaultModel: invalid model ID", source)
		}
		entries["model"], _ = json.Marshal(p + "/" + m)
		delete(entries, "defaultProvider")
		delete(entries, "defaultModel")
	}
	unknown := func(field string) {
		*warnings = append(*warnings, fmt.Sprintf("%s: unknown field %s", source, field))
	}
	keys := func(entries map[string]json.RawMessage) []string {
		result := make([]string, 0, len(entries))
		for key := range entries {
			result = append(result, key)
		}
		slices.Sort(result)
		return result
	}
	for _, field := range keys(entries) {
		value := entries[field]
		switch field {
		case "enabledModels":
			if project {
				*warnings = append(*warnings, fmt.Sprintf("%s: enabledModels is managed in user settings", source))
				continue
			}
			if err := s.set(field, value, source); err != nil {
				return err
			}
		case "limits", "permissions", "retry", "compaction":
			if project && field == "permissions" {
				*warnings = append(*warnings, fmt.Sprintf("%s: project permissions ignored", source))
				continue
			}
			children, err := object(value)
			if err != nil {
				return fmt.Errorf("%s: %s: %w", source, field, err)
			}
			for _, name := range keys(children) {
				key := field + "." + name
				if err := s.set(key, children[name], source); errors.Is(err, errUnknown) {
					unknown(key)
				} else if err != nil {
					return err
				}
			}
		default:
			if err := s.set(field, value, source); errors.Is(err, errUnknown) {
				unknown(field)
			} else if err != nil {
				return err
			}
		}
	}
	return nil
}

var errUnknown = errors.New("unknown setting")

func (s *Settings) set(field string, data json.RawMessage, source string) error {
	var value any
	switch field {
	case "steeringMode":
		value = &s.SteeringMode
	case "followUpMode":
		value = &s.FollowUpMode
	case "tuiMode":
		value = &s.TUIMode
	case "imagePreview":
		value = &s.ImagePreview
	case "imageWidth":
		value = &s.ImageWidth
	case "autoCompact":
		value = &s.AutoCompact
	case "compaction.keepRecentTokens":
		value = &s.KeepRecentTokens
	case "theme":
		value = &s.Theme
	case "wheelLines":
		value = &s.WheelLines
	case "scrollbar":
		value = &s.Scrollbar
	case "editorPadding":
		value = &s.EditorPadding
	case "outputPadding":
		value = &s.OutputPadding
	case "autocompleteItems":
		value = &s.AutocompleteItems
	case "modelThinkingLevels":
		value = &s.ModelThinkingLevels
	case "model":
		value = &s.Model
	case "stream":
		value = &s.Stream
	case "enabledModels":
		value = &s.EnabledModels
	case "hideThinkingBlock":
		value = &s.HideThinkingBlock
	case "outputTokens":
		value = &s.OutputTokens
	case "limits.turns":
		value = &s.MaxTurns
	case "limits.toolCalls":
		value = &s.MaxToolCalls
	case "limits.outputBytes":
		value = &s.MaxOutputBytes
	case "limits.seconds", "httpIdleTimeoutMs", "retry.baseDelayMs":
		value = new(int)
	case "retry.enabled":
		value = &s.RetryEnabled
	case "retry.maxRetries":
		value = &s.MaxRetries
	case "logLevel":
		value = &s.LogLevel
	case "appendInstructions":
		value = &s.AppendInstructions
	case "permissions.write":
		value = &s.Write
	case "permissions.overwrite":
		value = &s.Overwrite
	case "permissions.bash":
		value = &s.Bash
	default:
		return errUnknown
	}
	invalid := func(description string) error { return fmt.Errorf("%s: %s: %s", source, field, description) }
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) || json.Unmarshal(data, value) != nil {
		return invalid("invalid value")
	}
	switch field {
	case "steeringMode", "followUpMode":
		if !slices.Contains([]string{"all", "one-at-a-time"}, *value.(*string)) {
			return invalid("expected all or one-at-a-time")
		}
	case "tuiMode":
		if !slices.Contains([]string{"regular", "fullscreen"}, s.TUIMode) {
			return invalid("expected regular or fullscreen")
		}
	case "imagePreview":
		if !slices.Contains([]string{"auto", "color", "off"}, s.ImagePreview) {
			return invalid("expected auto, color or off")
		}
	case "theme":
		if s.Theme != "default" && !providerID.MatchString(s.Theme) {
			return invalid("invalid theme name")
		}
	case "imageWidth", "wheelLines", "editorPadding", "outputPadding", "autocompleteItems":
		bounds := map[string][2]int{"imageWidth": {20, 160}, "wheelLines": {1, 20}, "editorPadding": {0, 3}, "outputPadding": {0, 3}, "autocompleteItems": {3, 20}}
		n := *value.(*int)
		if n < bounds[field][0] || n > bounds[field][1] {
			return invalid("out of range")
		}
	case "modelThinkingLevels":
		for name, level := range s.ModelThinkingLevels {
			provider, id, ok := strings.Cut(name, "/")
			if !ok || provider == "" || id == "" || !slices.Contains([]string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}, level) {
				return invalid("invalid model thinking level")
			}
		}
	case "model":
		if provider, id, ok := strings.Cut(s.Model, "/"); !ok || provider == "" || id == "" {
			return invalid("expected provider/model-id")
		}
	case "enabledModels":
		seen := make(map[string]bool)
		for _, name := range s.EnabledModels {
			provider, id, ok := strings.Cut(name, "/")
			if !ok || provider == "" || id == "" || strings.ContainsAny(name, " \t\r\n") || seen[name] {
				return invalid("expected unique provider/model-id entries")
			}
			seen[name] = true
		}
	case "logLevel":
		if s.LogLevel != "off" && s.LogLevel != "debug" {
			return invalid("expected off or debug")
		}
	case "appendInstructions":
		var items []json.RawMessage
		_ = json.Unmarshal(data, &items)
		for _, item := range items {
			if bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
				return invalid("array entries cannot be null")
			}
		}
		for _, item := range s.AppendInstructions {
			if len(item) > maxInstructionBytes {
				return invalid("entry exceeds 16 KiB")
			}
		}
	case "outputTokens", "limits.turns", "limits.toolCalls", "limits.outputBytes", "limits.seconds",
		"httpIdleTimeoutMs", "retry.maxRetries", "retry.baseDelayMs", "compaction.keepRecentTokens":
		bounds := map[string]int{"outputTokens": 1 << 20, "limits.turns": 64, "limits.toolCalls": 128, "limits.outputBytes": 4 << 20,
			"limits.seconds": 1800, "httpIdleTimeoutMs": 1800000, "retry.maxRetries": 10, "retry.baseDelayMs": 60000, "compaction.keepRecentTokens": 1 << 20}
		minimum := 1
		switch field {
		case "limits.seconds", "httpIdleTimeoutMs", "retry.maxRetries", "retry.baseDelayMs":
			minimum = 0
		}
		number := *value.(*int)
		if number < minimum || number > bounds[field] {
			return invalid("out of range " + strconv.Itoa(minimum) + "–" + strconv.Itoa(bounds[field]))
		}
		switch field {
		case "limits.seconds":
			s.Timeout = time.Duration(number) * time.Second
		case "httpIdleTimeoutMs":
			s.HTTPIdleTimeout = time.Duration(number) * time.Millisecond
		case "retry.baseDelayMs":
			s.RetryBaseDelay = time.Duration(number) * time.Millisecond
		}
	}
	s.Sources[field] = source
	return nil
}
