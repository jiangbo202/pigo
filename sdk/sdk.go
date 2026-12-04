// Package sdk embeds the same Pigo session service used by the CLI and RPC.
package sdk

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/jiangbo202/pigo/internal/session"
	"github.com/jiangbo202/pigo/internal/tools"
)

type (
	Provider       = model.Provider
	Metadata       = model.Metadata
	Capabilities   = model.Capabilities
	Thinking       = model.Thinking
	Client         = model.Client
	Request        = model.Request
	Result         = model.Result
	Message        = model.Message
	Block          = model.Block
	Image          = model.Image
	Usage          = model.Usage
	Role           = model.Role
	StopReason     = model.StopReason
	ToolCall       = model.ToolCall
	Outcome        = model.Outcome
	Tool           = tools.ExtensionTool
	Field          = tools.Field
	Permission     = tools.Permission
	Event          = agent.Event
	EventType      = agent.EventType
	RetryInfo      = agent.RetryInfo
	CompactionInfo = agent.CompactionInfo
	RunStatus      = agent.RunStatus
	SessionInfo    = session.Item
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
	CompactionStarted  = agent.CompactionStarted
	CompactionFinished = agent.CompactionFinished
	RetryScheduled     = agent.RetryScheduled
	ToolStarted        = agent.ToolStarted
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
				switch spec.Protocol {
				case "openai-chat-completions":
					return chatcompletions.NewClient(httpClient, spec.Endpoint, spec.Flavor == "deepseek"), nil
				case messages.Protocol:
					return messages.NewClient(httpClient, spec.Endpoint), nil
				default:
					return nil, fmt.Errorf("unsupported API protocol %q", spec.Protocol)
				}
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

func (s *Session) Prompt(ctx context.Context, text string) (string, error) {
	return s.core.Run(ctx, text, false)
}
func (s *Session) Compact(ctx context.Context) error { _, err := s.core.Run(ctx, "", true); return err }
func (s *Session) Cancel()                           { s.core.Cancel() }
func (s *Session) Resume(id string) error            { return s.core.Resume(id) }
func (s *Session) ID() string                        { return s.core.SessionID() }
func (s *Session) List() ([]SessionInfo, error)      { return s.core.List() }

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
