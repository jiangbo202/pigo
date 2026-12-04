package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

type EmbedOptions struct {
	App
	Workspace, AgentDir, Model                       string
	NoSession, AllowWrite, AllowOverwrite, AllowBash bool
	Extensions                                       []string
	Observe                                          func(agent.Event)
	Approve                                          func(context.Context, model.ToolCall, string) (bool, error)
}

type Embedded struct {
	mu      sync.Mutex
	state   sync.Mutex
	cancel  context.CancelFunc
	closing bool
	r       invocation
	journal *session.Journal
	closed  bool
	approve approval
	observe func(agent.Event)
}

func OpenEmbedded(o EmbedOptions) (*Embedded, error) {
	o.credentialCommands = &credentialCommands{}
	if o.Env == nil {
		o.Env = os.Getenv
	}
	if o.Diagnostics == nil {
		o.Diagnostics = io.Discard
	}
	path, err := filepath.Abs(o.Workspace)
	if err != nil {
		return nil, err
	}
	sf := sessionFlags{agentDir: o.AgentDir, ephemeral: o.NoSession}
	workspace, user, store, err := sessionPaths(path, o.Env, sf)
	if err != nil {
		return nil, err
	}
	r := invocation{App: o.App, workspace: workspace, agentDir: user, store: store, sf: sf, mode: "print", modelOverride: o.Model,
		rf: resourceFlags{extensions: o.Extensions}}
	r.settings, err = r.loadSettings(user, workspace)
	if err != nil {
		return nil, err
	}
	r.settings.Write = r.settings.Write || o.AllowWrite
	r.settings.Overwrite = r.settings.Overwrite || o.AllowOverwrite
	// The CLI default does not grant shell access to embedded callers.
	r.settings.Bash = o.AllowBash || (r.settings.Bash && r.settings.Sources["permissions.bash"] != "")
	if o.AllowBash {
		r.settings.Sources["permissions.bash"] = "SDK"
	}
	if r.settings.Overwrite && !r.settings.Write {
		return nil, errors.New("overwrite requires write permission")
	}
	if err := r.loadCatalog(); err != nil {
		return nil, err
	}
	if err := r.discoverResources(); err != nil {
		return nil, err
	}
	return &Embedded{r: r, approve: o.Approve, observe: o.Observe}, nil
}

func (e *Embedded) Run(ctx context.Context, prompt string, compact bool) (outputText string, runErr error) {
	if !e.mu.TryLock() {
		return "", errors.New("session is busy")
	}
	defer e.mu.Unlock()
	if e.closed {
		return "", errors.New("session is closed")
	}
	if !compact && strings.TrimSpace(prompt) == "" {
		return "", errors.New("a non-empty prompt is required")
	}
	if compact && e.journal == nil {
		return "", errors.New("no active conversation to compact")
	}
	ctx, cancel := context.WithCancel(ctx)
	e.state.Lock()
	if e.closing {
		e.state.Unlock()
		cancel()
		return "", errors.New("session is closed")
	}
	e.cancel = cancel
	e.state.Unlock()
	defer func() {
		cancel()
		e.state.Lock()
		defer e.state.Unlock()
		e.cancel = nil
		if e.closing {
			if err := e.closeLocked(); err != nil {
				runErr = errors.Join(runErr, err)
			}
		}
	}()
	var output, diag bytes.Buffer
	r := e.r
	r.Output = &output
	r.Diagnostics = io.MultiWriter(e.r.Diagnostics, &diag)
	r.settings.Stream = false
	if e.observe != nil {
		r.observer = func(_ context.Context, event agent.Event) error { e.observe(cloneEvent(event)); return nil }
	}
	code := r.runPrompt(ctx, &e.journal, prompt, compact, e.approve)
	if code != exitOK {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("Pigo exited with status %d: %s", code, strings.TrimSpace(diag.String()))
	}
	return output.String(), nil
}

func cloneEvent(event agent.Event) agent.Event {
	if event.Usage != nil {
		copy := *event.Usage
		event.Usage = &copy
	}
	if event.Outcome != nil {
		copy := event.Outcome.Clone()
		event.Outcome = &copy
	}
	if len(event.ToolResults) > 0 {
		event.ToolResults = append([]model.Outcome(nil), event.ToolResults...)
		for i, outcome := range event.ToolResults {
			event.ToolResults[i] = outcome.Clone()
		}
	}
	if event.Retry != nil {
		copy := *event.Retry
		event.Retry = &copy
	}
	if event.Compaction != nil {
		copy := *event.Compaction
		event.Compaction = &copy
	}
	if event.Message != nil {
		msg := *event.Message
		msg.Blocks = append([]model.Block(nil), msg.Blocks...)
		for i, b := range msg.Blocks {
			if b.Call != nil {
				call := *b.Call
				call.Arguments = bytes.Clone(call.Arguments)
				msg.Blocks[i].Call = &call
			}
		}
		event.Message = &msg
	}
	return event
}

func (e *Embedded) Cancel() {
	e.state.Lock()
	defer e.state.Unlock()
	if e.cancel != nil {
		e.cancel()
	}
}

func (e *Embedded) Resume(id string) error {
	if !e.mu.TryLock() {
		return errors.New("session is busy")
	}
	defer e.mu.Unlock()
	if e.closed || e.r.sf.ephemeral {
		return errors.New("persistent session is unavailable")
	}
	if e.journal != nil && e.journal.Header.ID == id {
		return nil
	}
	if id == "" {
		return errors.New("session ID is required")
	}
	j, err := e.r.openSession(sessionFlags{resume: id}, e.r.workspace.CWD, e.r.store)
	if err != nil {
		return err
	}
	if e.journal != nil {
		e.journal.Close()
	}
	e.journal = j
	return nil
}

func (e *Embedded) SessionID() string {
	if !e.mu.TryLock() {
		return ""
	}
	defer e.mu.Unlock()
	if e.journal == nil {
		return ""
	}
	return e.journal.Header.ID
}

func (e *Embedded) List() ([]session.Item, error) {
	if !e.mu.TryLock() {
		return nil, errors.New("session is busy")
	}
	defer e.mu.Unlock()
	return e.r.list(e.r.store, "")
}

func (e *Embedded) Command(ctx context.Context, name, args string) (string, error) {
	if !e.mu.TryLock() {
		return "", errors.New("session is busy")
	}
	defer e.mu.Unlock()
	if e.closed {
		return "", errors.New("session is closed")
	}
	cmd := e.r.HostCommands[name]
	if cmd == nil {
		return "", fmt.Errorf("unknown SDK command %q", name)
	}
	return cmd(ctx, args)
}

func (e *Embedded) SetRegistry(registry *model.Registry) error {
	if !e.mu.TryLock() {
		return errors.New("session is busy")
	}
	defer e.mu.Unlock()
	if e.closed {
		return errors.New("session is closed")
	}
	next := e.r
	next.Models, next.catalogBase = registry, registry
	if err := next.loadCatalog(); err != nil {
		return err
	}
	e.r = next
	return nil
}

func (e *Embedded) Close() error {
	e.state.Lock()
	e.closing = true
	if e.cancel != nil {
		e.cancel()
		e.state.Unlock()
		// Run owns the journal until its synchronous observers return.
		return nil
	}
	e.state.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closeLocked()
}

func (e *Embedded) closeLocked() error {
	e.closed = true
	if e.journal == nil {
		return nil
	}
	err := e.journal.Close()
	e.journal = nil
	return err
}
