package chatcompletions

import (
	"net/http"

	"github.com/jiangbo202/pigo/internal/model"
)

type Compatibility struct {
	LegacyMaxTokens bool
	OmitStreamUsage bool
}

func NewCompatibleClient(client *http.Client, endpoint string, options Compatibility) *Client {
	compatible := NewClient(client, endpoint, false)
	compatible.compat = options
	return compatible
}

// CompatibleProviders registers starter models on services that accept Chat
// Completions. Their full catalogs can also be configured by the user.
func CompatibleProviders(client *http.Client) []model.Provider {
	legacy := Compatibility{LegacyMaxTokens: true, OmitStreamUsage: true}
	providers := []struct {
		id, endpoint, env string
		options           Compatibility
		models            []model.Metadata
	}{
		{
			id: "google", endpoint: "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", env: "GEMINI_API_KEY",
			options: legacy,
			models:  []model.Metadata{{ID: "gemini-4-hydrogen", ContextTokens: 1_048_576, MaxOutputTokens: 65_536, SupportsImages: true}},
		},
		{
			id: "groq", endpoint: "https://api.groq.com/openai/v1/chat/completions", env: "GROQ_API_KEY",
			options: Compatibility{OmitStreamUsage: true},
			models: []model.Metadata{{ID: "openai/gpt-oss-120b", Pricing: &model.TokenPricing{Standard: model.Rates(.15, .60, .075, .15)}, ContextTokens: 131_072, MaxOutputTokens: 65_536, SupportsTools: true,
				Capabilities: &model.Capabilities{ThinkingLevels: []model.Thinking{model.ThinkingLow, "medium", model.ThinkingHigh}, DefaultThinking: "medium"}}},
		},
		{
			id: "mistral", endpoint: "https://api.mistral.ai/openai/v1/chat/completions", env: "MISTRAL_API_KEY",
			options: legacy,
			models:  []model.Metadata{{ID: "mistral-small-2603", Pricing: &model.TokenPricing{Standard: model.Rates(.15, .60, .015, .15)}, ContextTokens: 256_000, MaxOutputTokens: 32_768, SupportsTools: true, SupportsImages: true}},
		},
		{
			id: "openrouter", endpoint: "https://openrouter.ai/api/v1/chat/completions", env: "OPENROUTER_API_KEY",
			models: []model.Metadata{{ID: "openai/gpt-oss-120b", ContextTokens: 131_072, MaxOutputTokens: 32_768, SupportsTools: true}},
		},
	}
	result := make([]model.Provider, 0, len(providers))
	for _, p := range providers {
		result = append(result, model.Provider{ID: p.id, Protocol: "openai-chat-completions", Credential: p.env,
			Models: p.models, Client: NewCompatibleClient(client, p.endpoint, p.options)})
	}
	return result
}
