// This offline example registers a provider, a read-only tool, and an observer.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/jiangbo202/pigo/sdk"
)

type localModel struct{}

func (localModel) Stream(_ context.Context, _ string, request sdk.Request, text func(string) error) (sdk.Result, error) {
	last := request.Messages[len(request.Messages)-1]
	if last.Outcome == nil {
		call := &sdk.ToolCall{ID: "words-1", Name: "count_words", Arguments: json.RawMessage(`{"text":"Pigo SDK"}`)}
		return sdk.Result{Stop: sdk.StopTools, Message: sdk.Message{Role: sdk.Assistant, Blocks: []sdk.Block{{Call: call}}}}, nil
	}
	answer := "Tool result: " + last.Outcome.Output
	if err := text(answer); err != nil {
		return sdk.Result{}, err
	}
	return sdk.Result{Stop: sdk.StopCompleted, Message: sdk.Message{Role: sdk.Assistant, Blocks: []sdk.Block{{Value: answer}}}}, nil
}

func main() {
	client, err := sdk.Open(sdk.Options{
		Model: "example/local", NoSession: true,
		Env: func(name string) string {
			if name == "EXAMPLE_KEY" {
				return "offline-placeholder"
			}
			return ""
		},
		Providers: []sdk.Provider{{
			ID: "example", Protocol: "local", Credential: "EXAMPLE_KEY", Client: localModel{},
			Models: []sdk.Metadata{{ID: "local", ContextTokens: 16000, MaxOutputTokens: 256, SupportsTools: true}},
		}},
		Tools: []sdk.Tool{{
			Name: "count_words", Description: "Count words in text", Permission: sdk.Read,
			Fields: []sdk.Field{{Name: "text", Type: "string", Required: true, Max: 64}},
			Run: func(_ context.Context, args json.RawMessage) sdk.Outcome {
				var input struct{ Text string }
				_ = json.Unmarshal(args, &input)
				return sdk.Outcome{Status: sdk.ToolOK, Output: fmt.Sprintf("%d words", len(strings.Fields(input.Text)))}
			},
		}},
		Observe: func(event sdk.Event) {
			if event.Type == sdk.ToolFinished {
				fmt.Println("observed tool:", event.Outcome.Name)
			}
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()
	answer, err := client.Prompt(context.Background(), "Count these words")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(answer)
}
