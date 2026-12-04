package sdk_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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
