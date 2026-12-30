package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
)

type oauthFixtureTransport struct {
	endpoint  *url.URL
	transport http.RoundTripper
}

func (f oauthFixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	local := request.Clone(request.Context())
	local.URL.Scheme, local.URL.Host = f.endpoint.Scheme, f.endpoint.Host
	return f.transport.RoundTrip(local)
}

func TestChatGPTRefreshPersistsRotatedTokenAfterCatalogCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	requests := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path
		if r.URL.Path != "/api/accounts/oauth/token" || r.FormValue("refresh_token") != "old-refresh" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		// The provider consumes the old token before the new credentials arrive.
		cancel()
		io.WriteString(w, `{"access_token":"new-access","refresh_token":"new-refresh","token_type":"Bearer","expires_in":3600}`)
	}))
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	previous := http.DefaultClient
	client := server.Client()
	http.DefaultClient = &http.Client{Transport: oauthFixtureTransport{endpoint, client.Transport}}
	t.Cleanup(func() { http.DefaultClient = previous })

	run := invocation{agentDir: t.TempDir(), chatGPTAccountID: "test-account"}
	err = config.UpdateChatGPTAuth(run.agentDir, func(auth *config.ChatGPTAuth) (bool, error) {
		auth.Active = run.chatGPTAccountID
		auth.Accounts[auth.Active] = chatgpt.Account{ClientID: auth.Active, Subject: "test-subject", Tokens: chatgpt.Tokens{
			Access: "old-access", Refresh: "old-refresh", ID: "verified-id",
			Scope: "chatgpt.tokens.use.direct", Expires: time.Now().Add(-time.Hour),
		}}
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	before, stop := context.WithCancel(t.Context())
	stop()
	if _, err := run.chatGPTToken(before); !errors.Is(err, context.Canceled) || len(requests) != 0 {
		t.Fatal("an already canceled caller started a refresh")
	}
	_, err = run.refreshCatalog(ctx, catalogRefresh{chatGPT: true})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("catalog refresh should stop after cancellation, got %v", err)
	}
	auth, err := config.LoadChatGPTAuth(run.agentDir)
	if err != nil {
		t.Fatal(err)
	}
	stored := auth.Accounts[run.chatGPTAccountID]
	if stored.Refresh != "new-refresh" || stored.Access != "new-access" || stored.ID != "verified-id" {
		t.Fatal("rotated credentials and verified identity were not saved")
	}
	if tokens, err := run.chatGPTToken(t.Context()); err != nil || tokens.Refresh != "new-refresh" {
		t.Fatal("the next invocation could not use the saved credentials")
	}
	if len(requests) != 1 || !strings.HasSuffix(<-requests, "/oauth/token") {
		t.Fatal("expected just the original token refresh request")
	}
}

func TestSharedChatGPTRefresh(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 || r.FormValue("refresh_token") != "old-refresh" {
			http.Error(w, "unexpected refresh", 400)
			return
		}
		io.WriteString(w, `{"access_token":"new-access","refresh_token":"new-refresh","token_type":"Bearer","expires_in":3600}`)
	}))
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	previous := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: oauthFixtureTransport{endpoint, server.Client().Transport}}
	defer func() { http.DefaultClient = previous }()
	parent := invocation{agentDir: t.TempDir()}
	child := invocation{agentDir: t.TempDir(), modelProfile: parent.agentDir}
	if err := config.UpdateChatGPTAuth(parent.agentDir, func(auth *config.ChatGPTAuth) (bool, error) {
		auth.Active = "fixture"
		auth.Accounts[auth.Active] = chatgpt.Account{ClientID: auth.Active, Subject: "test-subject", Models: []chatgpt.Model{{Slug: "fixture"}}, Tokens: chatgpt.Tokens{
			Access: "old-access", Refresh: "old-refresh", ID: "verified-id", Scope: "chatgpt.tokens.use.direct", Expires: time.Now().Add(-time.Hour),
		}}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	done := make(chan bool, 2)
	for _, run := range []invocation{parent, child} {
		run.Models, _ = model.NewRegistry()
		run.Diagnostics = io.Discard
		if err := run.loadCatalog(); err != nil {
			t.Fatal(err)
		}
		name := chatgpt.Provider + "/fixture"
		sel, err := run.Models.Lookup(name)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			key, _, err := run.modelCredentials(t.Context(), name, sel)
			done <- err == nil && key == "new-access"
		}()
	}
	close(start)
	first, second := <-done, <-done
	auth, err := config.LoadChatGPTAuth(parent.agentDir)
	if !first || !second || err != nil || calls.Load() != 1 || auth.Accounts[auth.Active].Refresh != "new-refresh" {
		t.Fatal("expected a single shared refresh and persistence in parent")
	}
	if entries, err := os.ReadDir(child.agentDir); err != nil || len(entries) != 0 {
		t.Fatal("child profile should remain empty")
	}
}
