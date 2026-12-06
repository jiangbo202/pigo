// Package sdk embeds the same Pigo session service used by the CLI and RPC.
package sdk

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/cli"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatcompletions"
	"github.com/jiangbo202/pigo/internal/model/messages"
	"github.com/jiangbo202/pigo/internal/model/provider"
	"github.com/jiangbo202/pigo/internal/session"
	"github.com/jiangbo202/pigo/internal/tools"
)

type (
	Provider        = model.Provider
	Metadata        = model.Metadata
	Capabilities    = model.Capabilities
	Thinking        = model.Thinking
	Client          = model.Client
	Request         = model.Request
	Result          = model.Result
	Message         = model.Message
	Block           = model.Block
	Image           = model.Image
	Usage           = model.Usage
	Role            = model.Role
	StopReason      = model.StopReason
	ToolCall        = model.ToolCall
	Outcome         = model.Outcome
	Tool            = tools.ExtensionTool
	Field           = tools.Field
	Permission      = tools.Permission
	Event           = agent.Event
	EventType       = agent.EventType
	RetryInfo       = agent.RetryInfo
	CompactionInfo  = agent.CompactionInfo
	RunStatus       = agent.RunStatus
	RunError        = cli.RunError
	SessionInfo     = session.Item
	SessionSnapshot = cli.SessionSnapshot
)

const (
	System             = model.System
	User               = model.User
	Assistant          = model.Assistant
	ToolResult         = model.ToolResult
	StopCompleted      = model.StopCompleted
	StopTools          = model.StopTools
	ToolOK             = model.ToolOK
	ToolFailed         = model.ToolFailed
	ToolDenied         = model.ToolDenied
	Read               = tools.Read
	Write              = tools.Write
	Shell              = tools.Shell
	RunStarted         = agent.RunStarted
	TurnStarted        = agent.TurnStarted
	TextDelta          = agent.TextDelta
	TurnFinished       = agent.TurnFinished
	TurnCompleted      = agent.TurnCompleted
	Steered            = agent.Steered
	ExtensionReceived  = agent.ExtensionReceived
	CompactionStarted  = agent.CompactionStarted
	CompactionFinished = agent.CompactionFinished
	RetryScheduled     = agent.RetryScheduled
	ToolStarted        = agent.ToolStarted
	ToolProgress       = agent.ToolProgress
	ToolFinished       = agent.ToolFinished
	RunFinished        = agent.RunFinished
)

type Command func(context.Context, string) (string, error)

// Discovery adds a refreshable catalog to a trusted Provider. Scope must
// identify the authenticated account and endpoint. It is hashed before use.
type Discovery struct {
	Provider Provider
	Scope    string
	Discover func(context.Context) ([]Metadata, error)
}

type Options struct {
	Workspace, AgentDir, Model            string
	NoSession                             bool
	AllowWrite, AllowOverwrite, AllowBash bool
	Env                                   func(string) string
	Diagnostics                           io.Writer
	Providers                             []Provider
	Discovery                             []Discovery
	Tools                                 []Tool
	Commands                              map[string]Command
	Extensions                            []string
	Observe                               func(Event)
	Approve                               func(context.Context, ToolCall, string) (bool, error)
}

type Session struct {
	core    *cli.Embedded
	mu      sync.Mutex
	base    *model.Registry
	static  []Provider
	sources []Discovery
	dynamic map[string][]Metadata
	cache   string
}

func Open(opts Options) (*Session, error) {
	env := opts.Env
	if env == nil {
		env = os.Getenv
	}
	work, err := filepath.Abs(opts.Workspace)
	if err != nil {
		return nil, err
	}
	dir, err := config.AgentDir(work, opts.AgentDir, env(config.AgentDirEnv))
	if err != nil {
		return nil, err
	}
	httpClient := &http.Client{}
	base, err := model.NewRegistry(chatcompletions.OpenAI(httpClient), chatcompletions.DeepSeek(httpClient), messages.Anthropic(httpClient), messages.DeepSeek(httpClient))
	if err != nil {
		return nil, err
	}
	s := &Session{base: base, static: append([]Provider(nil), opts.Providers...), sources: append([]Discovery(nil), opts.Discovery...),
		dynamic: make(map[string][]Metadata), cache: filepath.Join(dir, "catalog")}
	seen := map[string]bool{}
	for _, source := range s.sources {
		if source.Scope == "" || source.Discover == nil || source.Provider.ID == "" || seen[source.Provider.ID] {
			return nil, errors.New("invalid or duplicate SDK discovery source")
		}
		seen[source.Provider.ID] = true
		s.dynamic[source.Provider.ID] = s.readCache(source)
		s.static = append(s.static, source.Provider)
	}
	hostCommands := make(map[string]func(context.Context, string) (string, error), len(opts.Commands))
	for name, command := range opts.Commands {
		if name == "" || command == nil {
			return nil, errors.New("invalid SDK command")
		}
		hostCommands[name] = command
	}
	registry, err := s.registry(s.dynamic)
	if err != nil {
		return nil, err
	}
	s.core, err = cli.OpenEmbedded(cli.EmbedOptions{
		App: cli.App{DefaultModel: config.DefaultModel, Models: registry, Env: env, Diagnostics: opts.Diagnostics, HostTools: opts.Tools, HostCommands: hostCommands,
			Compat: func(spec config.ProviderSpec) (model.Client, error) {
				return provider.ConfiguredClient(httpClient, spec)
			},
		},
		Workspace: work, AgentDir: dir, Model: opts.Model, NoSession: opts.NoSession,
		AllowWrite: opts.AllowWrite, AllowOverwrite: opts.AllowOverwrite, AllowBash: opts.AllowBash, Extensions: opts.Extensions,
		Observe: opts.Observe, Approve: opts.Approve,
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Prompt runs text and any queued follow-ups with ctx. It returns the initial
// run's reply, even if a follow-up fails. Follow-up replies are sent to Observe.
func (s *Session) Prompt(ctx context.Context, text string) (string, error) {
	return s.core.Run(ctx, text, false)
}
func (s *Session) Compact(ctx context.Context) error { _, err := s.core.Run(ctx, "", true); return err }
func (s *Session) Cancel()                           { s.core.Cancel() }
func (s *Session) Resume(id string) error            { return s.core.Resume(id) }
func (s *Session) ID() string                        { return s.core.SessionID() }
func (s *Session) List() ([]SessionInfo, error)      { return s.core.List() }

// Steer queues plain text for the next turn of an active prompt run.
// Observe receives a Steered event when the text enters the conversation.
// Steering still queued when the run ends is discarded.
func (s *Session) Steer(text string) error { return s.core.QueueInput("steering", text) }

// FollowUp queues text to run automatically after the active prompt succeeds.
// The session's follow-up mode controls whether messages are sent separately
// or together. Failed or canceled work discards remaining queued messages.
func (s *Session) FollowUp(text string) error { return s.core.QueueInput("follow-up", text) }

// Snapshot returns session identity, selected model, latest run identity and
// lifecycle flags. It is safe to call while a run or an Observe callback is active.
func (s *Session) Snapshot() SessionSnapshot { return s.core.Snapshot() }

// WaitIdle waits for model work, automatic follow-ups and cleanup, or until ctx ends.
// Call it outside synchronous Observe and Approve callbacks.
func (s *Session) WaitIdle(ctx context.Context) error { return s.core.WaitIdle(ctx) }

// Close cancels an active run and releases its resources as the run unwinds.
// It may be called from an Observe callback.
func (s *Session) Close() error { return s.core.Close() }

func (s *Session) Command(ctx context.Context, name, args string) (string, error) {
	return s.core.Command(ctx, name, args)
}

func (s *Session) registry(dynamic map[string][]Metadata) (*model.Registry, error) {
	r := s.base
	for _, source := range s.sources {
		p := source.Provider
		p.Models = dynamic[p.ID]
		var err error
		if r, err = r.WithProviders("SDK discovery", p); err != nil {
			return nil, err
		}
	}
	return r.WithProviders("SDK static", s.static...)
}
