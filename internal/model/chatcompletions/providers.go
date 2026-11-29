package chatcompletions

import (
	"net/http"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/streamhttp"
)

func OpenAI(client *http.Client) model.Provider {
	longSol := model.Rates(8, 30, .80, 10)
	return model.Provider{
		ID:         "openai",
		Protocol:   "openai-chat-completions",
		Credential: "OPENAI_API_KEY",
		Models: []model.Metadata{
			{ID: "gpt-4.1-mini", Pricing: &model.TokenPricing{Standard: model.Rates(.40, 1.60, .10, .40)}, ContextTokens: 1047576, MaxOutputTokens: 32768, SupportsTools: true, SupportsImages: true},
			{
				ID: "gpt-5.6-sol", Pricing: &model.TokenPricing{Standard: model.Rates(4, 20, .40, 5), LongInputThreshold: 272000, Long: &longSol, ValidUntil: time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)}, ContextTokens: 1050000, MaxOutputTokens: 128000, SupportsTools: true, SupportsImages: true,
				Capabilities: &model.Capabilities{
					ThinkingLevels:  []model.Thinking{"off", "low", "medium", "high", "xhigh", "max"},
					DefaultThinking: "medium", FastMode: true,
				},
			},
		},
		Client: NewClient(client, "https://api.openai.com/v1/chat/completions", false),
	}
}

func DeepSeek(client *http.Client) model.Provider {
	levels := []model.Thinking{model.ThinkingOff, model.ThinkingLow, model.ThinkingHigh, model.ThinkingMax}
	return model.Provider{
		ID:         "deepseek",
		Protocol:   "openai-chat-completions",
		Credential: "DEEPSEEK_API_KEY",
		Models: []model.Metadata{
			{ID: "deepseek-flash", Pricing: model.DeepSeekPricing("deepseek-flash"), ContextTokens: 1048576, MaxOutputTokens: 393216, SupportsTools: true, Capabilities: &model.Capabilities{ThinkingLevels: levels}, SupportsImages: true},
			{ID: "deepseek-v4-pro", Pricing: model.DeepSeekPricing("deepseek-v4-pro"), ContextTokens: 1048576, MaxOutputTokens: 393216, SupportsTools: true, Capabilities: &model.Capabilities{ThinkingLevels: levels}},
		},
		Client: NewClient(client, "https://api.deepseek.com/chat/completions", true),
	}
}

func NewClient(client *http.Client, endpoint string, deepSeek bool) *Client {
	return &Client{http: streamhttp.ClientWithoutRedirect(client), endpoint: endpoint, deepSeek: deepSeek}
}
