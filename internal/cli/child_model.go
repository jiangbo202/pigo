package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
	"github.com/jiangbo202/pigo/internal/session"
)

// An environment key or password-manager result belongs to the host process.
// Only expose inference against the selected model, never a credential lookup.
// Keep listeners alive across turns for queued work, until the CLI exits.
type childModels struct {
	mu      sync.Mutex
	dir     string
	servers map[string]*childEndpoint
}

type childEndpoint struct {
	path      string
	server    http.Server
	key       string
	selection model.Selection
}

func (m *childModels) revoke(provider string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, endpoint := range m.servers {
		if strings.HasPrefix(name, provider+"/") {
			endpoint.server.Close()
			delete(m.servers, name)
		}
	}
}

func (m *childModels) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.servers {
		e.server.Close()
	}
	if m.dir != "" {
		os.RemoveAll(m.dir)
	}
}

func (r invocation) childEndpoint(name, key string, sel model.Selection) string {
	if r.childModels == nil || key == "" || sel.Protocol == chatgpt.Protocol {
		return ""
	}
	provider, _, _ := strings.Cut(name, "/")
	credentials, err := config.LoadCredentials(r.agentDir)
	if err != nil || (credentials[provider] != "" && !config.IsCredentialCommand(credentials[provider])) {
		return ""
	}
	m := r.childModels
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.servers[name]; e != nil {
		if e.key == key && e.selection.Protocol == sel.Protocol {
			return e.path
		}
		e.server.Close()
		delete(m.servers, name)
	}
	if m.dir == "" {
		// macOS has a short sockaddr_un path limit.
		m.dir, err = os.MkdirTemp("/tmp", "pigo-model-")
		if err != nil {
			return ""
		}
		m.servers = make(map[string]*childEndpoint)
	}
	e := &childEndpoint{path: filepath.Join(m.dir, rand.Text()), key: key, selection: sel}
	listener, err := net.Listen("unix", e.path)
	if err != nil {
		return ""
	}
	e.server.Handler = e
	e.server.ReadTimeout = 10 * time.Second
	e.server.WriteTimeout = 2 * time.Minute
	m.servers[name] = e
	go e.server.Serve(listener)
	return e.path
}

// Outcome.ID and Name are omitted from normal JSON output. Preserve them for
// follow-up model calls containing a read tool result.
type childRequest struct {
	Request model.Request
	Calls   map[int][2]string
}

func (e *childEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		json.NewEncoder(w).Encode(e.selection.Model)
		return
	}
	var call childRequest
	if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&call) != nil ||
		call.Request.ModelID != e.selection.Model.ID || call.Request.OutputTokens < 1 || call.Request.OutputTokens > 768 {
		http.Error(w, "invalid child request", 400)
		return
	}
	for _, tool := range call.Request.Tools {
		if tool.Name != "read" {
			http.Error(w, "read-only child", 400)
			return
		}
	}
	for i, msg := range call.Request.Messages {
		if msg.Outcome != nil {
			pair := call.Calls[i]
			msg.Outcome.ID, msg.Outcome.Name = pair[0], pair[1]
		}
	}
	result, err := e.selection.Client.Stream(r.Context(), e.key, call.Request, func(string) error { return nil })
	if err != nil {
		http.Error(w, "parent model request failed", 502)
		return
	}
	result.Message = (session.Service{Secrets: []string{e.key}}).RedactMessage(result.Message)
	json.NewEncoder(w).Encode(result)
}

type childClient string

func (path childClient) exchange(ctx context.Context, input, out any) error {
	method := http.MethodGet
	var body bytes.Buffer
	if input != nil {
		method = http.MethodPost
		if err := json.NewEncoder(&body).Encode(input); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/model", &body)
	if err != nil {
		return err
	}
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", string(path))
	}}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return errors.New("parent model unavailable; keep the parent running or use a saved login")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("parent model request failed")
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

func (path childClient) Stream(ctx context.Context, _ string, request model.Request, onText func(string) error) (model.Result, error) {
	call := childRequest{Request: request, Calls: make(map[int][2]string)}
	for i, msg := range request.Messages {
		if msg.Outcome != nil {
			call.Calls[i] = [2]string{msg.Outcome.ID, msg.Outcome.Name}
		}
	}
	var result model.Result
	if err := path.exchange(ctx, call, &result); err != nil {
		return model.Result{}, err
	}
	if onText != nil {
		for _, block := range result.Message.Blocks {
			if block.Value != "" {
				if err := onText(block.Value); err != nil {
					return model.Result{}, err
				}
			}
		}
	}
	return result, nil
}
