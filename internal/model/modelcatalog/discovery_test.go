package modelcatalog

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProviderCatalogMetadata(t *testing.T) {
	for _, test := range []struct {
		kind                               Kind
		payload, authHeader, authValue, id string
		window, output                     int
		tools, images                      bool
		levels                             int
	}{
		{DeepSeek, `{"data":[{"id":"deepseek-next","context_window":1048576,"max_output_tokens":262144,"input_modalities":["text","image"],"effort":{"supported_levels":["low","high","other"]}},{"id":"unavailable","active":false}]}`,
			"Authorization", "Bearer fixture-key", "deepseek-next", 1048576, 262144, true, true, 3},
		{Google, `{"models":[{"name":"models/gemini-new","supportedGenerationMethods":["generateContent"],"inputTokenLimit":128000,"outputTokenLimit":4096},{"name":"models/gemini-embedding","supportedGenerationMethods":["embedContent"]}]}`,
			"X-Goog-Api-Key", "fixture-key", "gemini-new", 128000, 4096, false, false, 0},
		{OpenRouter, `{"data":[{"id":"org/new","context_length":128000,"top_provider":{"max_completion_tokens":16384},"architecture":{"input_modalities":["text","image"],"output_modalities":["text"]},"supported_parameters":["tools"]},{"id":"image-only","architecture":{"output_modalities":["image"]}}]}`,
			"Authorization", "Bearer fixture-key", "org/new", 128000, 16384, true, true, 0},
		{Mistral, `[{"id":"model-new","max_context_length":64000,"capabilities":{"completion_chat":true,"function_calling":true}},{"id":"some-model","capabilities":{"completion_chat":false}}]`,
			"Authorization", "Bearer fixture-key", "model-new", 64000, 2048, true, false, 0},
	} {
		t.Run(string(test.kind), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodGet || request.Header.Get(test.authHeader) != test.authValue {
					t.Error("catalog request did not use the expected authorization")
				}
				fmt.Fprint(w, test.payload)
			}))
			defer server.Close()
			source := Source{Client: server.Client(), Endpoint: server.URL, Kind: test.kind}
			entries, err := source.Fetch(t.Context(), "fixture-key")
			if err != nil || len(entries) != 1 {
				t.Fatalf("got %d entries, error %v", len(entries), err)
			}
			got := entries[0]
			if got.ID != test.id || got.ContextTokens != test.window || got.MaxOutputTokens != test.output ||
				got.SupportsTools != test.tools || got.SupportsImages != test.images || len(got.Controls().ThinkingLevels) != test.levels {
				t.Errorf("unexpected metadata: %+v", got)
			}
		})
	}
}

func TestAnthropicCatalogFollowsPagination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-Api-Key") != "fixture-key" || request.Header.Get("Anthropic-Version") == "" {
			t.Error("missing Anthropic authorization headers")
		}
		switch request.URL.Query().Get("after_id") {
		case "":
			fmt.Fprint(w, `{"data":[{"id":"claude-first"}],"has_more":true,"last_id":"claude-first"}`)
		case "claude-first":
			fmt.Fprint(w, `{"data":[{"id":"claude-next","max_input_tokens":120000,"max_tokens":4096}]}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	source := Source{Client: server.Client(), Endpoint: server.URL, Kind: Anthropic}
	got, err := source.Fetch(t.Context(), "fixture-key")
	if err != nil || len(got) != 2 || got[1].ID != "claude-next" || got[1].MaxOutputTokens != 4096 {
		t.Fatalf("unexpected paginated catalog: %+v, %v", got, err)
	}
}
