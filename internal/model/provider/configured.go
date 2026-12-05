package provider

import (
	"fmt"
	"net/http"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatcompletions"
	"github.com/jiangbo202/pigo/internal/model/messages"
)

// ConfiguredClient builds the protocol client for a validated models.json provider.
func ConfiguredClient(httpClient *http.Client, spec config.ProviderSpec) (model.Client, error) {
	switch spec.Protocol {
	case "openai-chat-completions":
		if spec.Flavor == "deepseek" {
			return chatcompletions.NewClient(httpClient, spec.Endpoint, true), nil
		}
		return chatcompletions.NewCompatibleClient(httpClient, spec.Endpoint, chatcompletions.Compatibility{
			LegacyMaxTokens: spec.MaxTokensField == "max_tokens",
			OmitStreamUsage: spec.OmitStreamUsage,
		}), nil
	case messages.Protocol:
		return messages.NewClient(httpClient, spec.Endpoint), nil
	default:
		return nil, fmt.Errorf("unsupported protocol %q", spec.Protocol)
	}
}
