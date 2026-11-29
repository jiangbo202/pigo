package chatgpt

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/streamhttp"
)

const (
	issuer        = "https://auth.openai.com"
	resource      = "https://api.openai.com/v1"
	dynamicClient = "dynamic_agent_client"
	directScope   = "chatgpt.tokens.use.direct"
	callbackPath  = "/auth/callback"
)

type Client struct {
	authURL, apiURL string
	http            *http.Client
}

func New() *Client {
	return &Client{authURL: issuer, apiURL: resource, http: streamhttp.ClientWithoutRedirect(http.DefaultClient)}
}

type Account struct {
	ClientID string `json:"client_id"`
	Subject  string `json:"subject"`
	Email    string `json:"email,omitempty"`
	Tokens
	Models        []Model   `json:"models,omitempty"`
	ModelsUpdated time.Time `json:"models_updated_at,omitzero"`
}

type Tokens struct {
	Access  string    `json:"access_token,omitempty"`
	Refresh string    `json:"refresh_token,omitempty"`
	ID      string    `json:"id_token,omitempty"`
	Scope   string    `json:"scope,omitempty"`
	Expires time.Time `json:"expires_at,omitzero"`
}

func (c *Client) Login(ctx context.Context, host string, account Account, open func(string) error) (Account, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return Account{}, errors.New("cannot start ChatGPT sign-in callback on 127.0.0.1")
	}
	defer listener.Close()
	redirect := "http://" + listener.Addr().String() + callbackPath
	state, nonce, verifier := rand.Text(), rand.Text(), rand.Text()+rand.Text()
	challenge := sha256.Sum256([]byte(verifier))
	clientID := account.ClientID
	if clientID == "" {
		clientID = dynamicClient
	}
	query := url.Values{
		"client_id": {clientID}, "ext_agent_host_id": {host},
		"response_type": {"code"}, "redirect_uri": {redirect}, "resource": {resource},
		"scope": {"openid profile email offline_access resource.invoke " + directScope},
		"state": {state}, "nonce": {nonce}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])},
	}
	if clientID == dynamicClient {
		query.Set("agent_name_hint", "Pigo")
	}
	callbacks := make(chan url.Values, 1)
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != callbackPath || r.Method != http.MethodGet || r.Host != listener.Addr().String() {
			http.NotFound(w, r)
			return
		}
		result := r.URL.Query()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if subtle.ConstantTimeCompare([]byte(result.Get("state")), []byte(state)) != 1 {
			http.Error(w, "Invalid sign-in state.", http.StatusBadRequest)
			return
		}
		fmt.Fprintln(w, "Return to Pigo to see the sign-in result.")
		select {
		case callbacks <- result:
		default:
		}
	})
	go server.Serve(listener)
	defer server.Close()
	if err := open(c.authURL + "/api/accounts/authorize?" + query.Encode()); err != nil {
		return Account{}, err
	}
	select {
	case <-ctx.Done():
		if ctx.Err() == context.DeadlineExceeded {
			return Account{}, errors.New("ChatGPT sign-in timed out")
		}
		return Account{}, ctx.Err()
	case result := <-callbacks:
		if result.Get("error") != "" {
			return Account{}, errors.New("ChatGPT sign-in was declined or permission to use the plan was unavailable")
		}
		issued := result.Get("client_id")
		if clientID == dynamicClient {
			if !validIdentifier(issued) || issued == dynamicClient {
				return Account{}, errors.New("ChatGPT did not return an issued client ID")
			}
			clientID = issued
		} else if issued != "" && issued != clientID {
			return Account{}, errors.New("ChatGPT returned a different client ID")
		}
		code := result.Get("code")
		if code == "" {
			return Account{}, errors.New("ChatGPT did not return an authorization code")
		}
		tokens, err := c.token(ctx, url.Values{
			"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code},
			"code_verifier": {verifier}, "redirect_uri": {redirect},
		}, "")
		if err != nil {
			return Account{}, err
		}
		identity, err := c.verifyIdentity(ctx, tokens.ID, clientID, nonce)
		if err != nil {
			return Account{}, err
		}
		if account.Subject != "" && identity.Subject != account.Subject {
			return Account{}, errors.New("select the original ChatGPT account, or add a new account")
		}
		return Account{ClientID: clientID, Subject: identity.Subject, Email: identity.Email, Tokens: tokens}, nil
	}
}

func (c *Client) Refresh(ctx context.Context, account Account) (Tokens, error) {
	return c.token(ctx, url.Values{
		"grant_type": {"refresh_token"}, "client_id": {account.ClientID}, "refresh_token": {account.Refresh},
	}, account.Scope)
}

func (c *Client) token(ctx context.Context, form url.Values, previousScope string) (Tokens, error) {
	form.Set("resource", resource)
	var result struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		ID      string `json:"id_token"`
		Type    string `json:"token_type"`
		Scope   string `json:"scope"`
		Seconds int64  `json:"expires_in"`
	}
	err := c.request(ctx, c.authURL+"/api/accounts/oauth/token", "", form, &result)
	if err != nil {
		return Tokens{}, fmt.Errorf("ChatGPT token request: %w", err)
	}
	if result.Scope == "" {
		result.Scope = previousScope
	}
	if !slices.Contains(strings.Fields(result.Scope), directScope) {
		return Tokens{}, errors.New("ChatGPT plan usage was not granted")
	}
	if result.Access == "" || result.Refresh == "" || result.Seconds <= 0 || result.Seconds > 365*24*3600 ||
		!strings.EqualFold(result.Type, "Bearer") || strings.ContainsAny(result.Access, " \r\n\t") {
		return Tokens{}, errors.New("ChatGPT returned incomplete credentials")
	}
	return Tokens{Access: result.Access, Refresh: result.Refresh, ID: result.ID, Scope: result.Scope,
		Expires: time.Now().Add(time.Duration(result.Seconds) * time.Second)}, nil
}

type statusError int

func (e statusError) Error() string { return fmt.Sprintf("HTTP %d", e) }

func (c *Client) Revoke(ctx context.Context, account Account) error {
	form := url.Values{"token": {account.Refresh}, "client_id": {account.ClientID}, "token_type_hint": {"refresh_token"}}
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		err = c.request(ctx, c.authURL+"/api/accounts/oauth/revoke", "", form, nil)
		if err == nil || ctx.Err() != nil {
			return err
		}
		var status statusError
		if errors.As(err, &status) && status < 500 {
			return err
		}
		if attempt == 0 {
			select {
			case <-time.After(250 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return err
}

func (c *Client) request(ctx context.Context, endpoint, access string, form url.Values, target any) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	method := http.MethodGet
	var body io.Reader
	if form != nil {
		method, body = http.MethodPost, strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return errors.New("cannot prepare ChatGPT request")
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if access != "" {
		req.Header.Set("Authorization", "Bearer "+access)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("cannot reach ChatGPT")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusError(resp.StatusCode)
	}
	if target == nil {
		return nil
	}
	const maxBytes = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(data) > maxBytes || json.Unmarshal(data, target) != nil {
		return model.ErrProtocol
	}
	return nil
}

func validIdentifier(value string) bool {
	return value != "" && len(value) <= 128 && strings.Trim(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-") == ""
}
