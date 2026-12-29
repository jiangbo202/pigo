package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/config"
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
