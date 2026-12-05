package sdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/sdk"
)

type fake struct{}

func (fake) Stream(_ context.Context, _ string, req sdk.Request, text func(string) error) (sdk.Result, error) {
	value := "answered by " + req.ModelID
	if err := text(value); err != nil {
		return sdk.Result{}, err
	}
	return sdk.Result{Stop: sdk.StopCompleted, Message: sdk.Message{Role: sdk.Assistant, Blocks: []sdk.Block{{Value: value}}}}, nil
}

type authenticationFailure struct{}

func (authenticationFailure) Stream(_ context.Context, key string, _ sdk.Request, _ func(string) error) (sdk.Result, error) {
	return sdk.Result{}, fmt.Errorf("%w: %s", model.ErrAuthentication, key)
}

func TestRunErrorKeepsCategoryAndRedactsCredentials(t *testing.T) {
	const secret = "fixture-secret"
	s, err := sdk.Open(sdk.Options{
		Workspace: t.TempDir(), AgentDir: t.TempDir(), Model: "failure/model", NoSession: true,
		Env: func(name string) string {
			if name == "FIXTURE_KEY" {
				return secret
			}
			return ""
		},
		Providers: []sdk.Provider{{
			ID: "failure", Protocol: "go", Credential: "FIXTURE_KEY", Client: authenticationFailure{},
			Models: []sdk.Metadata{{ID: "model", ContextTokens: 8192, MaxOutputTokens: 512}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.Prompt(t.Context(), "fixture")
	var runError *sdk.RunError
	if !errors.As(err, &runError) || runError.Category != "authentication" || strings.Contains(runError.Message, secret) {
		t.Fatal("expected a redacted, categorized authentication error")
	}
}

func TestConfiguredEndpointRequestOptions(t *testing.T) {
	for _, tc := range []struct {
		name, configuredField, wantField string
		omitStreamUsage                  bool
	}{
		{name: "default", wantField: "max_completion_tokens"},
		{name: "legacy endpoint", configuredField: "max_tokens", wantField: "max_tokens", omitStreamUsage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					MaxTokens           *int `json:"max_tokens"`
					MaxCompletionTokens *int `json:"max_completion_tokens"`
					StreamOptions       *struct {
						IncludeUsage bool `json:"include_usage"`
					} `json:"stream_options"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				want, other := request.MaxCompletionTokens, request.MaxTokens
				if tc.wantField == "max_tokens" {
					want, other = other, want
				}
				if want == nil || *want != 512 || other != nil {
					t.Errorf("expected only %s=512 in the request", tc.wantField)
				}
				if tc.omitStreamUsage && request.StreamOptions != nil ||
					!tc.omitStreamUsage && (request.StreamOptions == nil || !request.StreamOptions.IncludeUsage) {
					t.Errorf("unexpected stream_options: %+v", request.StreamOptions)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"fixture\"}}]}\n\n"+
					"data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n"+
					"data: [DONE]\n\n")
			}))
			defer server.Close()

			dir := t.TempDir()
			err := config.AddCatalogModel(dir, config.ProviderSpec{
				ID: "fixture", Protocol: "openai-chat-completions", Endpoint: server.URL + "/v1/chat/completions",
				NoAuth: true, MaxTokensField: tc.configuredField, OmitStreamUsage: tc.omitStreamUsage,
			}, config.ModelSpec{ID: "model", ContextTokens: 8192, MaxOutputTokens: 512})
			if err != nil {
				t.Fatal(err)
			}
			s, err := sdk.Open(sdk.Options{
				Workspace: t.TempDir(), AgentDir: dir, Model: "fixture/model", NoSession: true,
				Env: func(string) string { return "" },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if reply, err := s.Prompt(t.Context(), "fixture prompt"); err != nil || reply != "fixture\n" {
				t.Fatalf("reply = %q, error = %v", reply, err)
			}
		})
	}
}

func TestDiscoveryRefreshAndOfflineRestart(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	metadata := func(id string) sdk.Metadata { return sdk.Metadata{ID: id, ContextTokens: 10000, MaxOutputTokens: 100} }
	provider := sdk.Provider{ID: "demo", Protocol: "go", Credential: "DEMO_KEY", Client: fake{}, Models: []sdk.Metadata{metadata("static")}}
	var mode string
	opts := sdk.Options{Workspace: work, AgentDir: dir, Model: "demo/discovered", NoSession: true,
		Env: func(k string) string {
			if k == "DEMO_KEY" {
				return "test-key"
			}
			return ""
		},
		Discovery: []sdk.Discovery{{Provider: provider, Scope: "endpoint/account-A", Discover: func(context.Context) ([]sdk.Metadata, error) {
			switch mode {
			case "invalid":
				return []sdk.Metadata{{ID: "bad"}}, nil
			case "error":
				return nil, errors.New("offline")
			case "empty":
				return nil, nil
			}
			return []sdk.Metadata{metadata("discovered")}, nil
		}}},
		Commands: map[string]sdk.Command{"echo": func(_ context.Context, text string) (string, error) { return text, nil }},
		Observe: func(e sdk.Event) {
			if e.Type == sdk.TurnFinished {
				e.Message.Blocks[0].Value = "MUTATED BY OBSERVER"
			}
		},
	}
	open := func(opts sdk.Options) *sdk.Session {
		t.Helper()
		client, err := sdk.Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		return client
	}
	client := open(opts)
	run := func(client *sdk.Session, want bool) {
		t.Helper()
		text, err := client.Prompt(t.Context(), "hello")
		if want && (err != nil || text != "answered by discovered\n") || !want && (err == nil || !strings.Contains(err.Error(), "unknown model")) {
			t.Fatalf("reply=%q, err=%v, want ready=%t", text, err, want)
		}
	}
	run(client, false)
	if err := client.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	run(client, true)
	for _, next := range []string{"invalid", "error"} {
		mode = next
		if err := client.Refresh(t.Context()); err == nil {
			t.Fatalf("accepted %s discovery", mode)
		}
		run(client, true)
	}
	restarted := open(opts)
	run(restarted, true)
	different := opts
	different.Discovery = append([]sdk.Discovery(nil), opts.Discovery...)
	different.Discovery[0].Scope = "endpoint/account-B"
	run(open(different), false)
	if text, err := client.Command(t.Context(), "echo", "host command"); err != nil || text != "host command" {
		t.Fatalf("host command returned %q, %v", text, err)
	}
	mode = "empty"
	if err := client.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	run(client, false)
	run(open(opts), false)
	staticOpts := opts
	staticOpts.Model = "demo/static"
	if text, err := open(staticOpts).Prompt(t.Context(), "hello"); err != nil || text != "answered by static\n" {
		t.Fatalf("static model not preserved: %q, %v", text, err)
	}
}

func TestObserverCanCloseSession(t *testing.T) {
	var s *sdk.Session
	closeErr := make(chan error, 1)
	var err error
	s, err = sdk.Open(sdk.Options{
		Workspace: t.TempDir(), AgentDir: t.TempDir(), Model: "demo/fixture",
		Providers: []sdk.Provider{{ID: "demo", Protocol: "go", NoAuth: true, Client: fake{},
			Models: []sdk.Metadata{{ID: "fixture", ContextTokens: 8192, MaxOutputTokens: 500}}}},
		Observe: func(event sdk.Event) {
			if event.Type == sdk.RunStarted {
				closeErr <- s.Close()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Prompt(t.Context(), "close while observing")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled run, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("closing from a synchronous observer blocked the run")
	}
	if err := <-closeErr; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(t.Context(), "closed"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("expected closed session, got %v", err)
	}
}
