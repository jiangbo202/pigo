package config

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
)

type ProviderSpec struct {
	ID              string      `json:"id"`
	Protocol        string      `json:"protocol"`
	Endpoint        string      `json:"endpoint"`
	CredentialEnv   string      `json:"credentialEnv,omitempty"`
	NoAuth          bool        `json:"noAuth,omitempty"`
	MaxTokensField  string      `json:"maxTokensField,omitempty"`
	OmitStreamUsage bool        `json:"omitStreamUsage,omitempty"`
	Flavor          string      `json:"flavor,omitempty"`
	Models          []ModelSpec `json:"models"`
}

type ModelSpec struct {
	ID              string              `json:"id"`
	ContextTokens   int                 `json:"contextTokens"`
	MaxOutputTokens int                 `json:"maxOutputTokens"`
	Tools           bool                `json:"tools"`
	Images          bool                `json:"images"`
	ThinkingLevels  []model.Thinking    `json:"thinkingLevels,omitempty"`
	DefaultThinking model.Thinking      `json:"defaultThinking,omitempty"`
	Pricing         *model.TokenPricing `json:"pricing,omitempty"`
	FastMode        bool                `json:"fastMode,omitempty"`
}

func (s ProviderSpec) Metadata() []model.Metadata {
	entries := make([]model.Metadata, 0, len(s.Models))
	for _, m := range s.Models {
		levels := m.ThinkingLevels
		if levels == nil && s.Flavor == "deepseek" {
			levels = []model.Thinking{model.ThinkingOff, model.ThinkingLow, model.ThinkingHigh, model.ThinkingMax}
		}
		entries = append(entries, model.Metadata{
			ID: m.ID, ContextTokens: m.ContextTokens, MaxOutputTokens: m.MaxOutputTokens, SupportsTools: m.Tools,
			SupportsImages: m.Images, Pricing: m.Pricing, Capabilities: &model.Capabilities{ThinkingLevels: levels, DefaultThinking: m.DefaultThinking, FastMode: m.FastMode},
		})
	}
	return entries
}

var providerID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
var credentialEnv = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func LoadCatalog(agentDir string) ([]ProviderSpec, []string, error) {
	text, err := configFile(agentDir, "models.json")
	if err != nil || text == "" {
		return nil, nil, err
	}
	return parseCatalog([]byte(text), filepath.Join(agentDir, "models.json"))
}

func parseCatalog(text []byte, path string) ([]ProviderSpec, []string, error) {
	var config struct {
		Providers []ProviderSpec `json:"providers"`
	}
	if err := json.Unmarshal(text, &config); err != nil || config.Providers == nil {
		return nil, nil, fmt.Errorf("%s: expected providers with valid model definitions", path)
	}
	generic, _ := object(text)
	var warnings []string
	if err := inspectCatalogFields(generic, path, []string{"providers"}, &warnings); err != nil {
		return nil, warnings, err
	}
	var rawEntries []map[string]json.RawMessage
	_ = json.Unmarshal(generic["providers"], &rawEntries)
	for i, entry := range rawEntries {
		prefix := fmt.Sprintf("%s: providers[%d]", path, i)
		if err := inspectCatalogFields(entry, prefix, []string{"id", "protocol", "endpoint", "credentialEnv", "noAuth", "maxTokensField", "omitStreamUsage", "flavor", "models"}, &warnings); err != nil {
			return nil, warnings, err
		}
		var rawModels []map[string]json.RawMessage
		_ = json.Unmarshal(entry["models"], &rawModels)
		for n, m := range rawModels {
			if err := inspectCatalogFields(m, fmt.Sprintf("%s.models[%d]", prefix, n),
				[]string{"id", "contextTokens", "maxOutputTokens", "tools", "images", "thinkingLevels", "defaultThinking", "fastMode", "pricing"}, &warnings); err != nil {
				return nil, warnings, err
			}
		}
	}
	for i, p := range config.Providers {
		field := fmt.Sprintf("%s: providers[%d]", path, i)
		if !providerID.MatchString(p.ID) || len(p.Models) == 0 || (p.NoAuth && p.CredentialEnv != "") || (!p.NoAuth && !credentialEnv.MatchString(p.CredentialEnv)) {
			return nil, warnings, fmt.Errorf("%s: invalid id, credentials or models", field)
		}
		if p.Protocol != "openai-chat-completions" && p.Protocol != "anthropic-messages" {
			return nil, warnings, fmt.Errorf("%s: unsupported protocol", field)
		}
		if p.Flavor != "" && (p.Protocol != "openai-chat-completions" || p.Flavor != "deepseek") {
			return nil, warnings, fmt.Errorf("%s: unsupported flavor", field)
		}
		endpoint, err := url.Parse(p.Endpoint)
		if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" || endpoint.RawQuery != "" ||
			(endpoint.Scheme != "https" && (endpoint.Scheme != "http" || !loopback(endpoint.Hostname()))) {
			return nil, warnings, fmt.Errorf("%s: endpoint must use HTTPS or loopback HTTP, without credentials, query or fragment", field)
		}
		if p.NoAuth && (p.Protocol != "openai-chat-completions" || !loopback(endpoint.Hostname())) {
			return nil, warnings, fmt.Errorf("%s: noAuth requires a loopback Chat Completions endpoint", field)
		}
		if (p.MaxTokensField != "" || p.OmitStreamUsage) && (p.Protocol != "openai-chat-completions" || p.Flavor != "") {
			return nil, warnings, fmt.Errorf("%s: compatibility options require generic Chat Completions", field)
		}
		if p.MaxTokensField != "" && p.MaxTokensField != "max_tokens" && p.MaxTokensField != "max_completion_tokens" {
			return nil, warnings, fmt.Errorf("%s: invalid maxTokensField", field)
		}
		for _, m := range p.Models {
			if (len(m.ThinkingLevels) != 0 || m.FastMode) && p.Protocol != "openai-chat-completions" {
				return nil, warnings, fmt.Errorf("%s: thinkingLevels and fastMode require Chat Completions", field)
			}
			if p.Flavor == "deepseek" {
				for _, level := range m.ThinkingLevels {
					switch level {
					case model.ThinkingOff, model.ThinkingLow, model.ThinkingHigh, model.ThinkingMax:
					default:
						return nil, warnings, fmt.Errorf("%s: invalid DeepSeek thinking level %q", field, level)
					}
				}
			}
			if strings.TrimSpace(m.ID) == "" || strings.ContainsAny(m.ID, "\r\n\t ") || m.ContextTokens < 32 ||
				m.MaxOutputTokens < 1 || m.MaxOutputTokens >= m.ContextTokens {
				return nil, warnings, fmt.Errorf("%s: invalid model id or token limits", field)
			}
		}
	}
	return config.Providers, warnings, nil
}

func inspectCatalogFields(values map[string]json.RawMessage, source string, allowed []string, warnings *[]string) error {
	var sorted []string
	for key := range values {
		sorted = append(sorted, key)
	}
	slices.Sort(sorted)
	for _, key := range sorted {
		if !slices.Contains(allowed, key) {
			*warnings = append(*warnings, fmt.Sprintf("%s: unknown field %s", source, key))
		} else if strings.TrimSpace(string(values[key])) == "null" {
			return fmt.Errorf("%s: %s cannot be null", source, key)
		}
	}
	return nil
}

func loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}
