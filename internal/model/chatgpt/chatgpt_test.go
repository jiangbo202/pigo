package chatgpt

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/streamhttp"
)

func TestOAuthRegistrationRefreshAndRevoke(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const clientID = "oaiapp_test"
	var auth url.Values
	var exchanged, refreshed, revoked atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/api/accounts/oauth/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if r.Form.Get("client_id") != clientID || r.Form.Get("resource") != resource {
				t.Errorf("unexpected token request identifiers")
			}
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				challenge := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
				if r.Form.Get("code") != "test-code" || r.Form.Get("redirect_uri") != auth.Get("redirect_uri") ||
					base64.RawURLEncoding.EncodeToString(challenge[:]) != auth.Get("code_challenge") {
					t.Error("code exchange did not match the pending sign-in")
				}
				id := signTestID(t, key, clientID, auth.Get("nonce"))
				enc.Encode(map[string]any{"access_token": "test-access", "refresh_token": "test-refresh",
					"id_token": id, "token_type": "Bearer", "expires_in": 3600, "scope": directScope})
				exchanged.Store(true)
			case "refresh_token":
				if r.Form.Get("refresh_token") != "test-refresh" || r.Form.Has("scope") {
					t.Error("unexpected refresh request")
				}
				enc.Encode(map[string]any{"access_token": "test-access-2", "refresh_token": "test-refresh-2",
					"token_type": "Bearer", "expires_in": 3600})
				refreshed.Store(true)
			default:
				t.Error("unexpected grant")
			}
		case "/.well-known/jwks.json":
			enc.Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "test-key",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": "AQAB"}}})
		case "/api/accounts/oauth/revoke":
			if err := r.ParseForm(); err != nil || r.Form.Get("client_id") != clientID ||
				r.Form.Get("token") != "test-refresh-2" || r.Form.Get("token_type_hint") != "refresh_token" {
				t.Error("unexpected revocation request")
			}
			revoked.Store(true)
		case "/models":
			if r.Header.Get("Authorization") != "Bearer test-access" {
				t.Error("catalog request missing login")
			}
			fmt.Fprint(w, `{"models":[{"slug":"fixture","display_name":"Fixture","visibility":"list"},{"slug":"hidden","visibility":"hide"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := &Client{authURL: server.URL, apiURL: server.URL, http: server.Client()}
	account, err := client.Login(t.Context(), "urn:uuid:test", Account{}, func(link string) error {
		parsed, err := url.Parse(link)
		if err != nil {
			return err
		}
		auth = parsed.Query()
		if auth.Get("client_id") != dynamicClient || auth.Get("agent_name_hint") != "Pigo" ||
			auth.Get("ext_agent_host_id") != "urn:uuid:test" || auth.Get("code_challenge_method") != "S256" {
			t.Error("authorization did not include the registration parameters")
		}
		for _, state := range []string{"wrong-state", auth.Get("state")} {
			callback := url.Values{"code": {"test-code"}, "state": {state}, "client_id": {clientID}}
			resp, err := server.Client().Get(auth.Get("redirect_uri") + "?" + callback.Encode())
			if err != nil {
				return err
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			want := http.StatusBadRequest
			if state == auth.Get("state") {
				want = http.StatusOK
			}
			if resp.StatusCode != want {
				t.Errorf("callback status %d, want %d", resp.StatusCode, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !exchanged.Load() || account.Subject != "test-subject" || account.ClientID != clientID || account.Access != "test-access" {
		t.Fatal("unexpected verified account")
	}
	if _, err := client.verifyIdentity(t.Context(), account.ID, clientID, "wrong-nonce"); err == nil {
		t.Error("accepted a token with a different nonce")
	}
	parts := strings.Split(account.ID, ".")
	parts[2] = base64.RawURLEncoding.EncodeToString(make([]byte, key.Size()))
	if _, err := client.verifyIdentity(t.Context(), strings.Join(parts, "."), clientID, auth.Get("nonce")); err == nil {
		t.Error("accepted an invalid signature")
	}
	models, err := client.Models(t.Context(), account.Access)
	if err != nil || len(models) != 1 || models[0].Slug != "fixture" {
		t.Fatalf("model catalog filtering failed: %v", err)
	}
	account.Tokens, err = client.Refresh(t.Context(), account)
	if err != nil || !refreshed.Load() || account.Refresh != "test-refresh-2" || account.Scope != directScope {
		t.Fatalf("refresh failed: %v", err)
	}
	if err := client.Revoke(t.Context(), account); err != nil || !revoked.Load() {
		t.Fatalf("revocation failed: %v", err)
	}
}

func signTestID(t *testing.T, key *rsa.PrivateKey, clientID, nonce string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"test-key"}`))
	body, _ := json.Marshal(identity{Issuer: issuer, Audience: audience{clientID}, Subject: "test-subject",
		Email: "test@example.com", Nonce: nonce, Expires: time.Now().Add(time.Minute).Unix()})
	unsigned := header + "." + base64.RawURLEncoding.EncodeToString(body)
	hash := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
	if err != nil {
		t.Error(err)
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func TestResponsesToolRoundTrip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" || r.Header.Get("Authorization") != "Bearer test-access" {
			t.Error("unexpected Responses request")
		}
		var input struct {
			Stream bool        `json:"stream"`
			Store  bool        `json:"store"`
			Model  string      `json:"model"`
			Limit  *int        `json:"max_output_tokens"`
			Input  []inputItem `json:"input"`
			Tools  []struct {
				Type string `json:"type"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if !input.Stream || input.Store || input.Limit != nil || input.Model != "fixture" ||
			len(input.Tools) != 1 || input.Tools[0].Type != "namespace" {
			t.Error("incorrect ChatGPT plan parameters")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case len(input.Input) == 2 && input.Input[0].Role == "developer":
			fmt.Fprint(w, "data: "+`{"type":"response.completed","response":{"output":[{"type":"reasoning","id":"rs_123","encrypted_content":"fixture-context","summary":[]},{"type":"function_call","call_id":"call_test","name":"read","arguments":"{}"}]}}`+"\n\n")
		case len(input.Input) == 5 && input.Input[2].Type == "reasoning" && input.Input[3].Namespace == "pigo" &&
			input.Input[4].Type == "function_call_output" && input.Input[4].CallID == "call_test":
			fmt.Fprint(w, "data: "+`{"type":"response.output_text.delta","delta":"完成"}`+"\n\n")
			fmt.Fprint(w, "data: "+`{"type":"response.completed","response":{"output":[{"type":"message","content":[{"text":"完成"}]}],"usage":{"input_tokens":8,"output_tokens":2,"total_tokens":10,"input_tokens_details":{"cached_tokens":4}}}}`+"\n\n")
		default:
			t.Error("assistant and tool history did not round-trip")
		}
	}))
	defer server.Close()
	client := &Client{apiURL: server.URL, http: server.Client()}
	request := model.Request{ModelID: "fixture", OutputTokens: 200,
		Messages: []model.Message{
			{Role: model.System, Blocks: []model.Block{{Value: "Instructions"}}},
			{Role: model.User, Blocks: []model.Block{{Value: "你好"}}},
		}, Tools: []model.Tool{{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	result, err := client.Stream(t.Context(), "test-access", request, nil)
	if err != nil || result.Stop != model.StopTools || len(result.Message.Blocks) != 1 {
		t.Fatalf("tool result: %v", err)
	}
	request.Messages = append(request.Messages, result.Message,
		model.Message{Role: model.ToolResult, Outcome: &model.Outcome{ID: "call_test", Status: model.ToolOK, Output: "ok"}})
	var output strings.Builder
	result, err = client.Stream(t.Context(), "test-access", request, func(value string) error {
		output.WriteString(value)
		return nil
	})
	if err != nil || output.String() != "完成" || result.Stop != model.StopCompleted ||
		result.Usage == nil || result.Usage.CacheReadTokens != 4 {
		t.Fatalf("final response: %v", err)
	}
}

func TestCancelledLoginAndStream(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	_, err := New().Login(ctx, "urn:uuid:test", Account{}, func(string) error {
		cancel()
		return nil
	})
	if err != context.Canceled {
		t.Fatalf("expected cancel, got %v", err)
	}
	_, err = decodeResponse(ctx, streamhttp.NewReader(strings.NewReader("")), nil, nil)
	if err != context.Canceled {
		t.Fatalf("expected cancel from stream, got %v", err)
	}
}

func TestResponsesEncodesToolImagesInCallOutput(t *testing.T) {
	result := model.Outcome{ID: "capture", Status: model.ToolOK, Output: "done",
		Images:  []model.Image{{MediaType: "image/png", Data: []byte("image")}},
		Details: json.RawMessage(`{"private":"metadata"}`)}
	data, err := encodeRequest(model.Request{Messages: []model.Message{{Role: model.ToolResult, Outcome: &result}}}, [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Input []struct {
			Type   string              `json:"type"`
			CallID string              `json:"call_id"`
			Output []map[string]string `json:"output"`
		} `json:"input"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Input) != 1 || wire.Input[0].Type != "function_call_output" || wire.Input[0].CallID != result.ID ||
		len(wire.Input[0].Output) != 2 || wire.Input[0].Output[0]["type"] != "input_text" ||
		wire.Input[0].Output[1]["image_url"] != result.Images[0].DataURL() || strings.Contains(string(data), "metadata") {
		t.Fatalf("unexpected Responses tool result: %s", data)
	}
}
