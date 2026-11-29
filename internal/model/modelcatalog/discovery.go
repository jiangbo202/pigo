package modelcatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
)

type Kind string

const (
	Compatible Kind = "compatible"
	OpenAI     Kind = "openai"
	DeepSeek   Kind = "deepseek"
	Anthropic  Kind = "anthropic"
	Google     Kind = "google"
	Groq       Kind = "groq"
	Mistral    Kind = "mistral"
	OpenRouter Kind = "openrouter"
)

type Source struct {
	Client   *http.Client
	Endpoint string
	Kind     Kind
}

type Discovery interface {
	CatalogSource() Source
}

// ForEndpoint derives the catalog URL from the inference endpoint. Custom
// services receive requests on the same origin as their configured endpoint.
func ForEndpoint(client *http.Client, endpoint, suffix string, kind Kind) Source {
	u, err := url.Parse(endpoint)
	if err != nil || u.RawPath != "" || !strings.HasSuffix(u.Path, suffix) {
		return Source{}
	}
	u.Path = strings.TrimSuffix(u.Path, suffix) + "/models"
	if u.Scheme == "https" && u.Port() == "" {
		switch u.Hostname() {
		case "api.openai.com":
			kind = OpenAI
		case "api.deepseek.com":
			kind = DeepSeek
			u.Path = "/models"
		case "api.groq.com":
			kind = Groq
		case "api.mistral.ai":
			kind = Mistral
			u.Path = "/v1/models"
		case "openrouter.ai":
			kind = OpenRouter
			u.Path = "/api/v1/models/user"
		case "generativelanguage.googleapis.com":
			kind = Google
			u.Path = "/v1beta/models"
		}
	}
	return Source{Client: client, Endpoint: u.String(), Kind: kind}
}

type apiModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Methods       []string `json:"supportedGenerationMethods"`
	InputLimit    int      `json:"inputTokenLimit"`
	OutputLimit   int      `json:"outputTokenLimit"`
	Context       int      `json:"context_window"`
	ContextLength int      `json:"context_length"`
	MaxContext    int      `json:"max_context_length"`
	MaxInput      int      `json:"max_input_tokens"`
	MaxOutput     int      `json:"max_output_tokens"`
	MaxCompletion int      `json:"max_completion_tokens"`
	MaxTokens     int      `json:"max_tokens"`
	Active        *bool    `json:"active"`
	Internal      bool     `json:"internal"`
	Archived      bool     `json:"archived"`
	Input         []string `json:"input_modalities"`
	Output        []string `json:"output_modalities"`
	Parameters    []string `json:"supported_parameters"`
	Pricing       struct {
		Input  string `json:"prompt"`
		Output string `json:"completion"`
		Read   string `json:"input_cache_read"`
		Write  string `json:"input_cache_write"`
	} `json:"pricing"`
	Architecture struct {
		Input  []string `json:"input_modalities"`
		Output []string `json:"output_modalities"`
	} `json:"architecture"`
	TopProvider struct {
		Context int `json:"context_length"`
		Output  int `json:"max_completion_tokens"`
	} `json:"top_provider"`
	Capabilities *struct {
		Chat   bool `json:"completion_chat"`
		Tools  bool `json:"function_calling"`
		Vision bool `json:"vision"`
	} `json:"capabilities"`
	Effort struct {
		Levels  []model.Thinking `json:"supported_levels"`
		Default model.Thinking   `json:"default_level"`
	} `json:"effort"`
}

type page struct {
	Data     []apiModel `json:"data"`
	Models   []apiModel `json:"models"`
	HasMore  bool       `json:"has_more"`
	LastID   string     `json:"last_id"`
	NextPage string     `json:"nextPageToken"`
}

func (s Source) Fetch(ctx context.Context, key string) ([]model.Metadata, error) {
	endpoint, err := url.Parse(s.Endpoint)
	if err != nil {
		return nil, errors.New("invalid model catalog endpoint")
	}
	var result []model.Metadata
	seen := map[string]bool{}
	for range 16 {
		body, err := s.fetchPage(ctx, endpoint.String(), key)
		if err != nil {
			return nil, err
		}
		var reply page
		body = bytes.TrimSpace(body)
		if s.Kind == Mistral && len(body) != 0 && body[0] == '[' {
			err = json.Unmarshal(body, &reply.Data)
		} else {
			err = json.Unmarshal(body, &reply)
		}
		if err != nil || (s.Kind == Google && reply.Models == nil) || (s.Kind != Google && reply.Data == nil) {
			return nil, errors.New("invalid model catalog response")
		}
		items := reply.Data
		param, cursor := "", ""
		switch s.Kind {
		case Google:
			items = reply.Models
			param, cursor = "pageToken", reply.NextPage
		case Anthropic:
			if reply.HasMore {
				param, cursor = "after_id", reply.LastID
				if cursor == "" {
					return nil, errors.New("model catalog is missing a page cursor")
				}
			}
		}
		for _, item := range items {
			entry, ok := s.metadata(item)
			if !ok || seen[entry.ID] {
				continue
			}
			seen[entry.ID] = true
			result = append(result, entry)
			if len(result) > 4096 {
				return nil, errors.New("model catalog contains too many models")
			}
		}
		if cursor == "" {
			return result, nil
		}
		query := endpoint.Query()
		if cursor == query.Get(param) {
			return nil, errors.New("model catalog repeated a page cursor")
		}
		query.Set(param, cursor)
		endpoint.RawQuery = query.Encode()
	}
	return nil, errors.New("model catalog has too many pages")
}

func (s Source) fetchPage(ctx context.Context, endpoint, key string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid model catalog request")
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		switch s.Kind {
		case Anthropic:
			req.Header.Set("X-Api-Key", key)
			req.Header.Set("Anthropic-Version", "2023-06-01")
		case Google:
			req.Header.Set("X-Goog-Api-Key", key)
		default:
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	response, err := s.Client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot reach model catalog")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("model catalog returned HTTP %d", response.StatusCode)
	}
	const maxBytes = 8 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, errors.New("cannot read model catalog response")
	}
	return data, nil
}

var modelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/:+@-]{0,199}$`)
var openAIReasoner = regexp.MustCompile(`^o[1-9]([.-]|$)`)

func (s Source) metadata(m apiModel) (model.Metadata, bool) {
	id := m.ID
	if s.Kind == Google {
		id = strings.TrimPrefix(m.Name, "models/")
		if !strings.HasPrefix(id, "gemini-") || !slices.Contains(m.Methods, "generateContent") {
			return model.Metadata{}, false
		}
	}
	if !modelID.MatchString(id) || m.Internal || m.Archived || (m.Active != nil && !*m.Active) {
		return model.Metadata{}, false
	}
	for _, word := range []string{"embedding", "whisper", "orpheus", "tts", "audio", "realtime", "transcribe", "moderation", "prompt-guard", "safeguard", "llama-guard", "imagegen", "native-audio"} {
		if strings.Contains(strings.ToLower(id), word) {
			return model.Metadata{}, false
		}
	}
	contextTokens := firstPositive(m.Context, m.ContextLength, m.TopProvider.Context, m.MaxContext, m.MaxInput, m.InputLimit)
	outputTokens := firstPositive(m.MaxOutput, m.MaxCompletion, m.TopProvider.Output, m.MaxTokens, m.OutputLimit)
	entry := model.Metadata{ID: id}
	output := m.Output
	switch s.Kind {
	case OpenAI:
		if !strings.HasPrefix(id, "gpt-") && !strings.HasPrefix(id, "chatgpt-") && !openAIReasoner.MatchString(id) {
			return entry, false
		}
		if strings.Contains(id, "gpt-image") || strings.Contains(id, "-codex") || strings.Contains(id, "-search-") {
			return entry, false
		}
	case DeepSeek:
		entry.Pricing = model.DeepSeekPricing(id)
		entry.SupportsTools = true
		entry.SupportsImages = slices.Contains(m.Input, "image")
		if len(m.Effort.Levels) != 0 {
			levels := []model.Thinking{model.ThinkingOff}
			for _, level := range m.Effort.Levels {
				if (level == model.ThinkingLow || level == model.ThinkingHigh || level == model.ThinkingMax) && !slices.Contains(levels, level) {
					levels = append(levels, level)
				}
			}
			if len(levels) > 1 {
				entry.Capabilities = &model.Capabilities{ThinkingLevels: levels, DefaultThinking: model.ThinkingOff}
			}
		}
	case Anthropic:
		entry.SupportsTools, entry.SupportsImages = true, true
	case Mistral:
		if m.Capabilities == nil || !m.Capabilities.Chat {
			return entry, false
		}
		entry.SupportsTools, entry.SupportsImages = m.Capabilities.Tools, m.Capabilities.Vision
	case OpenRouter:
		output = m.Architecture.Output
		entry.SupportsImages = slices.Contains(m.Architecture.Input, "image")
		entry.SupportsTools = slices.Contains(m.Parameters, "tools")
		in, inOK := usdPerMillion(m.Pricing.Input)
		out, outOK := usdPerMillion(m.Pricing.Output)
		if inOK && outOK {
			rate := model.TokenRates{Input: in, Output: out}
			if read, ok := usdPerMillion(m.Pricing.Read); ok {
				rate.CacheRead = &read
			}
			if write, ok := usdPerMillion(m.Pricing.Write); ok {
				rate.CacheWrite = &write
			}
			entry.Pricing = &model.TokenPricing{Standard: rate}
		}
	}
	if len(output) != 0 && !slices.Contains(output, "text") {
		return entry, false
	}
	// Some listing APIs only give model IDs. These conservative limits can
	// be overridden with a manual model definition.
	if contextTokens == 0 {
		contextTokens = 8192
	}
	contextTokens = max(32, min(contextTokens, 16_777_216))
	if outputTokens == 0 {
		outputTokens = min(2048, contextTokens/4)
	}
	entry.ContextTokens, entry.MaxOutputTokens = contextTokens, min(outputTokens, contextTokens-1)
	return entry, true
}

func firstPositive(values ...int) int {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func usdPerMillion(value string) (float64, bool) {
	amount, err := strconv.ParseFloat(value, 64)
	return amount * 1_000_000, err == nil && amount >= 0 && amount <= 1 && !math.IsNaN(amount)
}
