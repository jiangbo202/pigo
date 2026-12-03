package model

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type Role string

const (
	System     Role = "system"
	User       Role = "user"
	Assistant  Role = "assistant"
	ToolResult Role = "toolResult"
)

type Block struct {
	Value      string
	Call       *ToolCall
	Attachment string `json:"attachment,omitempty"`
	Image      *Image `json:"image,omitempty"`
}

type Image struct {
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

func (i Image) Valid() bool {
	return len(i.Data) > 0 && len(i.Data) <= 1<<20 && (i.MediaType == "image/png" || i.MediaType == "image/jpeg")
}

func (i Image) DataURL() string {
	return "data:" + i.MediaType + ";base64," + base64.StdEncoding.EncodeToString(i.Data)
}

type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

const MaxArgumentsBytes = 64 << 10

type ToolStatus string

const (
	ToolOK          ToolStatus = "ok"
	ToolFailed      ToolStatus = "failed"
	ToolDenied      ToolStatus = "denied"
	ToolInvalid     ToolStatus = "invalid"
	ToolInterrupted ToolStatus = "interrupted"
)

type Outcome struct {
	ID         string          `json:"-"`
	Name       string          `json:"-"`
	Status     ToolStatus      `json:"status"`
	Output     string          `json:"output"`
	ExitCode   *int            `json:"exit_code,omitempty"`
	DurationMS int64           `json:"duration_ms,omitempty"`
	Truncated  bool            `json:"truncated,omitempty"`
	Images     []Image         `json:"images,omitempty"`
	Details    json.RawMessage `json:"details,omitempty"`
}

type Message struct {
	Role      Role
	Blocks    []Block
	Outcome   *Outcome
	Reasoning string `json:"reasoning,omitempty"`
	// Replay is provider state available only while this journal is in memory.
	Replay    []json.RawMessage `json:"-"`
	ReplayKey [32]byte          `json:"-"`
}

type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

type Request struct {
	ModelID      string
	Messages     []Message
	Tools        []Tool
	OutputTokens int
	Thinking     Thinking
	Fast         *bool
	// OnReasoning receives provider-supplied reasoning separately from answer text.
	OnReasoning func(string) error `json:"-"`
}

type Thinking string

const (
	ThinkingOff  Thinking = "off"
	ThinkingLow  Thinking = "low"
	ThinkingHigh Thinking = "high"
	ThinkingMax  Thinking = "max"
)

func (t Thinking) Valid() bool {
	switch t {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func (t Thinking) Enabled() bool { return t.Valid() && t != ThinkingOff }

type Usage struct {
	InputTokens      int      `json:"input_tokens"`
	OutputTokens     int      `json:"output_tokens"`
	TotalTokens      int      `json:"total_tokens"`
	CacheReadTokens  int      `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int      `json:"cache_write_tokens,omitempty"`
	EstimatedCostUSD *float64 `json:"estimated_cost_usd,omitempty"`
	CacheReported    bool     `json:"cache_reported,omitempty"`
}

type StopReason string

const (
	StopCompleted StopReason = "stop"
	StopLength    StopReason = "length"
	StopFiltered  StopReason = "content_filter"
	StopTools     StopReason = "tool_calls"
)

type Result struct {
	Message Message
	Stop    StopReason
	Usage   *Usage
}

// Stream delivers text synchronously, in order. An error from onText stops delivery.
type Client interface {
	Stream(ctx context.Context, key string, request Request, onText func(string) error) (Result, error)
}

type Metadata struct {
	ID              string
	ContextTokens   int
	MaxOutputTokens int
	SupportsTools   bool
	SupportsImages  bool
	Pricing         *TokenPricing
	Capabilities    *Capabilities
}

type Capabilities struct {
	ThinkingLevels  []Thinking
	DefaultThinking Thinking
	FastMode        bool
}

func (c Capabilities) Validate() error {
	seen := make(map[Thinking]bool, len(c.ThinkingLevels))
	for _, level := range c.ThinkingLevels {
		if !level.Valid() || seen[level] {
			return fmt.Errorf("invalid or duplicate thinking level %q", level)
		}
		seen[level] = true
	}
	if c.DefaultThinking != "" && !seen[c.DefaultThinking] {
		return errors.New("default thinking level must be in the supported list")
	}
	return nil
}

func (m Metadata) Controls() Capabilities {
	if m.Capabilities != nil {
		return *m.Capabilities
	}
	return Capabilities{}
}

type Provider struct {
	ID         string
	Protocol   string
	Credential string
	NoAuth     bool
	Models     []Metadata
	Client     Client
}

type Registry struct {
	entries map[string]map[string]Selection
}

func NewRegistry(providers ...Provider) (*Registry, error) {
	r := &Registry{entries: make(map[string]map[string]Selection)}
	return r.WithProviders("built-in", providers...)
}

type Selection struct {
	Model      Metadata
	Credential string
	NoAuth     bool
	Client     Client
	Protocol   string
	Source     string
}

func (r *Registry) WithProviders(source string, providers ...Provider) (*Registry, error) {
	next := &Registry{entries: make(map[string]map[string]Selection, len(r.entries))}
	for id, entries := range r.entries {
		next.entries[id] = maps.Clone(entries)
	}
	seenProviders := map[string]bool{}
	for _, p := range providers {
		if p.ID == "" || strings.Contains(p.ID, "/") || p.Protocol == "" || (p.Credential == "") != p.NoAuth || p.Client == nil {
			return nil, errors.New("invalid provider registration")
		}
		if seenProviders[p.ID] {
			return nil, fmt.Errorf("duplicate provider %q", p.ID)
		}
		seenProviders[p.ID] = true
		entries := next.entries[p.ID]
		if entries == nil {
			entries = make(map[string]Selection, len(p.Models))
			next.entries[p.ID] = entries
		}
		seenModels := map[string]bool{}
		for _, m := range p.Models {
			if m.ID == "" || m.MaxOutputTokens <= 0 || m.ContextTokens < m.MaxOutputTokens || seenModels[m.ID] {
				return nil, fmt.Errorf("invalid or duplicate model %q for provider %q", m.ID, p.ID)
			}
			controls := m.Controls()
			if err := controls.Validate(); err != nil {
				return nil, fmt.Errorf("%s/%s: %w", p.ID, m.ID, err)
			}
			if m.Capabilities != nil {
				controls.ThinkingLevels = slices.Clone(controls.ThinkingLevels)
				m.Capabilities = &controls
			}
			seenModels[m.ID] = true
			entries[m.ID] = Selection{Model: m, Credential: p.Credential, NoAuth: p.NoAuth, Client: p.Client, Protocol: p.Protocol, Source: source}
		}
	}
	return next, nil
}

func (r *Registry) WithoutProvider(id string) *Registry {
	if _, ok := r.entries[id]; !ok {
		return r
	}
	entries := maps.Clone(r.entries)
	delete(entries, id)
	return &Registry{entries: entries}
}

func (r *Registry) CredentialNames() []string {
	var names []string
	for _, entries := range r.entries {
		for _, selected := range entries {
			if !selected.NoAuth {
				names = append(names, selected.Credential)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

type CatalogEntry struct {
	Name string
	Selection
}

func (r *Registry) Catalog() []CatalogEntry {
	var catalog []CatalogEntry
	for provider, entries := range r.entries {
		for id, selection := range entries {
			catalog = append(catalog, CatalogEntry{Name: provider + "/" + id, Selection: selection})
		}
	}
	slices.SortFunc(catalog, func(a, b CatalogEntry) int { return strings.Compare(a.Name, b.Name) })
	return catalog
}

func (r *Registry) Lookup(name string) (Selection, error) {
	provider, id, ok := strings.Cut(name, "/")
	if !ok || provider == "" || id == "" {
		return Selection{}, errors.New("model must use provider/model-id")
	}
	entries, ok := r.entries[provider]
	if !ok {
		return Selection{}, fmt.Errorf("unknown provider %q", provider)
	}
	if entry, ok := entries[id]; ok {
		return entry, nil
	}
	return Selection{}, fmt.Errorf("unknown model %q for provider %q", id, provider)
}

var (
	ErrAuthentication  = errors.New("provider authentication failed")
	ErrRateLimit       = errors.New("provider rate limit reached")
	ErrRemote          = errors.New("provider request failed")
	ErrProtocol        = errors.New("invalid provider stream")
	ErrInterrupted     = errors.New("provider stream ended before completion")
	ErrOutputLimit     = errors.New("model output limit reached")
	ErrContextOverflow = errors.New("provider context window exceeded")
	ErrEmptyResponse   = errors.New("model returned no text")
	ErrFiltered        = errors.New("model response was filtered")
)
