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
	runDone chan struct{}
	input   *embeddedInput
	current SessionSnapshot
	closing bool
	r       invocation
	journal *session.Journal
	closed  bool
	approve approval
	observe func(agent.Event)
}

type embeddedInput struct {
	ctx      context.Context
	queue    messageQueue
	steering bool
}

// SessionSnapshot is a value copy of the embedded session's public state.
type SessionSnapshot struct {
	SessionID string
	Model     string
	RunID     string
	Busy      bool
	Closed    bool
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
	return &Embedded{
		r: r, approve: o.Approve, observe: o.Observe,
		current: SessionSnapshot{Model: r.effectiveModel(nil)},
	}, nil
}

func (e *Embedded) Run(ctx context.Context, prompt string, compact bool) (outputText string, runErr error) {
	if !e.mu.TryLock() {
		return "", errors.New("session is busy")
	}
	var done chan struct{}
	defer func() {
		if done == nil {
			e.mu.Unlock()
			return
		}
		e.state.Lock()
		defer e.state.Unlock()
		e.cancel, e.runDone = nil, nil
		e.input = nil
		e.current.Busy = false
		if e.journal != nil {
			e.current.SessionID = e.journal.Header.ID
		}
		if e.closing {
			if err := e.closeLocked(); err != nil {
				runErr = errors.Join(runErr, err)
			}
		}
		// Release the run lock before a waiter can submit another prompt.
		e.mu.Unlock()
		close(done)
	}()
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
	defer cancel()
	r := e.r
	r.modelOverride = r.effectiveModel(e.journal)
	e.state.Lock()
	if e.closing {
		e.state.Unlock()
		return "", errors.New("session is closed")
	}
	done = make(chan struct{})
	e.cancel, e.runDone = cancel, done
	e.current.Busy, e.current.RunID = true, ""
	e.current.Model = r.modelOverride
	if !compact {
		e.input = &embeddedInput{ctx: ctx, steering: true}
		r.pending = &e.input.queue
	}
	e.state.Unlock()
	var output bytes.Buffer
	r.Output = &output
	r.settings.Stream = false
	var reportedRun string
	r.observer = func(_ context.Context, event agent.Event) error {
		if event.RunID != reportedRun || event.Type == agent.RunFinished {
			reportedRun = event.RunID
			e.state.Lock()
			e.current.SessionID, e.current.RunID = event.SessionID, event.RunID
			if event.Type == agent.RunFinished && e.input != nil {
				e.input.steering = false
				if event.Status != agent.Succeeded {
					e.input = nil
				}
			}
			e.state.Unlock()
		}
		if e.observe != nil {
			e.observe(cloneEvent(event))
		}
		return nil
	}
	execute := func(text string, compact bool) error {
		err := r.executePrompt(ctx, &e.journal, text, compact, e.approve, nil)
		if err == nil {
			return nil
		}
		r.fail(err.Code, errors.New(err.Message))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if err := execute(prompt, compact); err != nil {
		return "", err
	}
	reply := output.String()
	for {
		next, err := e.nextFollowUp(r.settings.FollowUpMode == "all")
		if err != nil || len(next) == 0 {
			return reply, err
		}
		// Follow-up replies are delivered by Observe. Do not buffer their output.
		r.Output = io.Discard
		if err := ctx.Err(); err != nil {
			return reply, err
		}
		if err := execute(queueText(next), false); err != nil {
			return reply, fmt.Errorf("follow-up: %w", err)
		}
	}
}

func (e *Embedded) nextFollowUp(all bool) ([]queuedMessage, error) {
	e.state.Lock()
	defer e.state.Unlock()
	input := e.input
	if input == nil {
		return nil, nil
	}
	input.queue.take("steering", true)
	next := input.queue.take("follow-up", all)
	if len(next) > 0 && input.ctx.Err() != nil {
		e.input = nil
		return nil, input.ctx.Err()
	}
	if len(next) == 0 {
		e.input = nil
	} else {
		input.steering = true
	}
	return next, nil
}

func (e *Embedded) QueueInput(kind, text string) error {
	e.state.Lock()
	defer e.state.Unlock()
	if e.closing {
		return errors.New("session is closed")
	}
	input := e.input
	if input == nil || (kind == "steering" && !input.steering) {
		return errors.New("no active prompt accepting " + kind)
	}
	if err := input.ctx.Err(); err != nil {
		return err
	}
	_, err := input.queue.add(kind, text)
	return err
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
	modelName := e.r.effectiveModel(j)
	e.state.Lock()
	e.current.SessionID, e.current.Model, e.current.RunID = j.Header.ID, modelName, ""
	e.state.Unlock()
	return nil
}

func (e *Embedded) Snapshot() SessionSnapshot {
	e.state.Lock()
	defer e.state.Unlock()
	return e.current
}

func (e *Embedded) WaitIdle(ctx context.Context) error {
	for {
		e.state.Lock()
		done := e.runDone
		e.state.Unlock()
		if done == nil {
			return nil
		}
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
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
	modelName := next.effectiveModel(e.journal)
	e.state.Lock()
	e.current.Model = modelName
	e.state.Unlock()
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
	e.state.Lock()
	defer e.state.Unlock()
	return e.closeLocked()
}

func (e *Embedded) closeLocked() error {
	e.closed = true
	e.current.Closed = true
	e.current.SessionID, e.current.RunID = "", ""
	if e.journal == nil {
		return nil
	}
	err := e.journal.Close()
	e.journal = nil
	return err
}
