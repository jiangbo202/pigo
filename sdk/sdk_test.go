package sdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

type streamFunc func(context.Context, sdk.Request) (sdk.Result, error)

func (f streamFunc) Stream(ctx context.Context, _ string, req sdk.Request, _ func(string) error) (sdk.Result, error) {
	return f(ctx, req)
}

func queuedSDKOptions(t *testing.T, client sdk.Client) sdk.Options {
	return sdk.Options{
		Workspace: t.TempDir(), AgentDir: t.TempDir(), Model: "fixture/model", NoSession: true,
		Env: func(string) string { return "" },
		Providers: []sdk.Provider{{ID: "fixture", Protocol: "go", NoAuth: true, Client: client,
			Models: []sdk.Metadata{{ID: "model", ContextTokens: 8192, MaxOutputTokens: 512}}}},
	}
}

func latestUserText(req sdk.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if msg := req.Messages[i]; msg.Role == sdk.User && len(msg.Blocks) > 0 {
			return msg.Blocks[0].Value
		}
	}
	return ""
}

func answer(text string) sdk.Result {
	return sdk.Result{Stop: sdk.StopCompleted, Message: sdk.Message{Role: sdk.Assistant, Blocks: []sdk.Block{{Value: text}}}}
}

func TestSDKPromptQueue(t *testing.T) {
	for _, mode := range []string{"one-at-a-time", "all"} {
		t.Run(mode, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			requests := make(chan string)
			release := make(chan struct{})
			client := streamFunc(func(ctx context.Context, req sdk.Request) (sdk.Result, error) {
				input := latestUserText(req)
				select {
				case requests <- input:
				case <-ctx.Done():
					return sdk.Result{}, ctx.Err()
				}
				select {
				case <-release:
					return answer("answered " + input), nil
				case <-ctx.Done():
					return sdk.Result{}, ctx.Err()
				}
			})
			opts := queuedSDKOptions(t, client)
			if err := os.WriteFile(filepath.Join(opts.AgentDir, "settings.json"),
				[]byte(fmt.Sprintf(`{"followUpMode":%q}`, mode)), 0o600); err != nil {
				t.Fatal(err)
			}
			var s *sdk.Session
			var runs []string
			var steered, followUpReply string
			var lateSteering, callbackFollowUp error
			opts.Observe = func(event sdk.Event) {
				switch event.Type {
				case sdk.RunStarted:
					runs = append(runs, event.RunID)
				case sdk.Steered:
					steered = event.Message.Blocks[0].Value
				case sdk.RunFinished:
					if len(runs) == 1 {
						lateSteering = s.Steer("too late")
						callbackFollowUp = s.FollowUp("follow two")
					}
				case sdk.TurnFinished:
					if len(runs) > 1 {
						followUpReply = event.Message.Blocks[0].Value
					}
				}
			}
			var err error
			s, err = sdk.Open(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if s.Steer("idle") == nil || s.FollowUp("idle") == nil {
				t.Fatal("idle session accepted queued input")
			}
			type promptResult struct {
				reply string
				err   error
			}
			done := make(chan promptResult, 1)
			go func() {
				reply, err := s.Prompt(ctx, "initial")
				done <- promptResult{reply, err}
			}()
			expectRequest := func(want string) {
				t.Helper()
				select {
				case got := <-requests:
					if got != want {
						t.Fatalf("received %q, want %q", got, want)
					}
				case <-ctx.Done():
					t.Fatalf("timed out waiting for %q", want)
				}
			}
			resume := func() {
				t.Helper()
				select {
				case release <- struct{}{}:
				case <-ctx.Done():
					t.Fatal("timed out releasing model")
				}
			}
			expectRequest("initial")
			initial := s.Snapshot()
			if err := s.Steer("补充指令"); err != nil {
				t.Fatal(err)
			}
			if err := s.FollowUp("follow one"); err != nil {
				t.Fatal(err)
			}
			if s.FollowUp(" ") == nil {
				t.Fatal("queue accepted blank text")
			}
			resume()
			expectRequest("补充指令")
			resume()
			lastFollowUp := "follow two"
			wantRuns := 3
			if mode == "all" {
				lastFollowUp = "follow one\n\nfollow two"
				wantRuns = 2
			} else {
				expectRequest("follow one")
				resume()
			}
			expectRequest(lastFollowUp)
			followUp := s.Snapshot()
			if !followUp.Busy || followUp.SessionID != initial.SessionID || followUp.RunID == initial.RunID {
				t.Fatalf("follow-up snapshot: %+v, initial: %+v", followUp, initial)
			}
			wait, expire := context.WithTimeout(ctx, 15*time.Millisecond)
			err = s.WaitIdle(wait)
			expire()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("WaitIdle ended while a follow-up was active: %v", err)
			}
			resume()
			if err := s.WaitIdle(ctx); err != nil {
				t.Fatal(err)
			}
			if got := <-done; got.err != nil || got.reply != "answered 补充指令\n" {
				t.Fatalf("Prompt result: %+v", got)
			}
			if s.Snapshot().Busy || len(runs) != wantRuns || steered != "补充指令" ||
				followUpReply != "answered "+lastFollowUp || lateSteering == nil || callbackFollowUp != nil {
				t.Fatalf("runs=%v steering=%q follow-up=%q late steering error=%v callback error=%v",
					runs, steered, followUpReply, lateSteering, callbackFollowUp)
			}
		})
	}
}

func TestSDKPromptQueueStops(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancel), func(t *testing.T) {
			var inputs []string
			opts := queuedSDKOptions(t, streamFunc(func(_ context.Context, req sdk.Request) (sdk.Result, error) {
				input := latestUserText(req)
				inputs = append(inputs, input)
				if input == "fails" {
					return sdk.Result{}, errors.New("model failed")
				}
				return answer("ok"), nil
			}))
			var s *sdk.Session
			var submitted bool
			opts.Observe = func(event sdk.Event) {
				if event.Type != sdk.RunFinished || submitted {
					return
				}
				submitted = true
				for _, prompt := range []string{"fails", "discarded"} {
					if err := s.FollowUp(prompt); err != nil {
						t.Errorf("queue %q: %v", prompt, err)
					}
				}
				if cancel {
					s.Cancel()
				}
			}
			var err error
			s, err = sdk.Open(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			reply, err := s.Prompt(t.Context(), "initial")
			var runErr *sdk.RunError
			if reply != "ok\n" || cancel && !errors.Is(err, context.Canceled) || !cancel && !errors.As(err, &runErr) {
				t.Fatalf("Prompt returned %q, %v", reply, err)
			}
			if _, err := s.Prompt(t.Context(), "independent"); err != nil {
				t.Fatal(err)
			}
			want := "initial,independent"
			if !cancel {
				want = "initial,fails,independent"
			}
			if got := strings.Join(inputs, ","); got != want {
				t.Fatalf("model inputs: %q, want %q", got, want)
			}
		})
	}
}

type blockingModel struct {
	started  chan struct{}
	canceled chan struct{}
	release  chan struct{}
}

func (m blockingModel) Stream(ctx context.Context, _ string, _ sdk.Request, _ func(string) error) (sdk.Result, error) {
	close(m.started)
	<-ctx.Done()
	close(m.canceled)
	<-m.release
	return sdk.Result{}, ctx.Err()
}

func TestSessionSnapshotAndWaitIdle(t *testing.T) {
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(release)
	model := blockingModel{started: started, canceled: canceled, release: release}
	snapshots := make(chan sdk.SessionSnapshot, 2)
	var s *sdk.Session
	var err error
	s, err = sdk.Open(sdk.Options{
		Workspace: t.TempDir(), AgentDir: t.TempDir(), Model: "fixture/model", NoSession: true,
		Env: func(string) string { return "" },
		Providers: []sdk.Provider{{ID: "fixture", Protocol: "go", NoAuth: true, Client: model,
			Models: []sdk.Metadata{{ID: "model", ContextTokens: 8192, MaxOutputTokens: 512}}}},
		Observe: func(event sdk.Event) {
			if event.Type == sdk.RunStarted || event.Type == sdk.RunFinished {
				snapshots <- s.Snapshot()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := s.Snapshot(); got.Busy || got.Closed || got.Model != "fixture/model" || got.SessionID != "" || got.RunID != "" {
		t.Fatalf("initial snapshot: %+v", got)
	}
	if err := s.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	promptDone := make(chan error, 1)
	go func() {
		_, err := s.Prompt(t.Context(), "wait for cancellation")
		promptDone <- err
	}()
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("model did not start")
	}
	active := <-snapshots
	if !active.Busy || active.Closed || active.SessionID == "" || active.RunID == "" || active.Model != "fixture/model" {
		t.Fatalf("running snapshot: %+v", active)
	}
	s.Cancel()
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("model did not receive cancellation")
	}
	expiring, expire := context.WithTimeout(ctx, 20*time.Millisecond)
	err = s.WaitIdle(expiring)
	expire()
	if !errors.Is(err, context.DeadlineExceeded) || !s.Snapshot().Busy {
		t.Fatalf("wait returned before the model finished: %v", err)
	}
	release <- struct{}{}
	if err := s.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-snapshots; got != active {
		t.Fatalf("run finished event should still see active cleanup: %+v", got)
	}
	if got := s.Snapshot(); got.Busy || got.Closed || got.SessionID != active.SessionID || got.RunID != active.RunID {
		t.Fatalf("idle snapshot: %+v", got)
	}
	if _, err := s.Prompt(ctx, ""); err == nil || !strings.Contains(err.Error(), "non-empty") {
		t.Fatalf("wait did not release the run lock: %v", err)
	}
	if err := <-promptDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("prompt returned %v", err)
	}
}

func TestSnapshotUsesResumedModel(t *testing.T) {
	opts := sdk.Options{
		Workspace: t.TempDir(), AgentDir: t.TempDir(), Model: "fixture/saved",
		Env: func(string) string { return "" },
		Providers: []sdk.Provider{{ID: "fixture", Protocol: "go", NoAuth: true, Client: fake{},
			Models: []sdk.Metadata{{ID: "saved", ContextTokens: 8192, MaxOutputTokens: 512}}}},
	}
	s, err := sdk.Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Prompt(t.Context(), "set up history"); err != nil {
		t.Fatal(err)
	}
	previous := s.Snapshot()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	opts.Model = ""
	s, err = sdk.Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Resume(previous.SessionID); err != nil {
		t.Fatal(err)
	}
	if got := s.Snapshot(); got.Busy || got.Closed || got.SessionID != previous.SessionID || got.Model != "fixture/saved" || got.RunID != "" {
		t.Fatalf("resumed snapshot: %+v", got)
	}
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
	if err := s.WaitIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.Snapshot(); !got.Closed || got.Busy || got.SessionID != "" || got.RunID != "" {
		t.Fatalf("snapshot after close: %+v", got)
	}
	if _, err := s.Prompt(t.Context(), "closed"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("expected closed session, got %v", err)
	}
}
