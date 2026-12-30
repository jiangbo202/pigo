package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
	"github.com/jiangbo202/pigo/internal/session"
	"github.com/jiangbo202/pigo/internal/tools"
)

func (a App) loadSettings(dir string, workspace config.Workspace) (config.Settings, error) {
	settings, warnings, err := config.LoadSettings(dir, workspace, a.Env, a.DefaultModel)
	a.notices(warnings)
	return settings, err
}

func (r *invocation) loadCatalog() error {
	if r.catalogBase == nil {
		r.catalogBase = r.Models
	}
	r.Models = r.catalogBase
	if err := r.loadAvailableCatalog(); err != nil {
		return err
	}
	overrides, err := config.LoadModelOverrides(r.modelDir())
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(overrides)) {
		selection, err := r.Models.Lookup(name)
		if err != nil {
			r.notices([]string{"ignoring capability override for unavailable model " + name})
			continue
		}
		controls, err := overrides[name].Apply(name, selection)
		if err != nil {
			return err
		}
		provider, _, _ := strings.Cut(name, "/")
		selection.Model.Capabilities = &controls
		r.Models, err = r.Models.WithProviders(selection.Source, model.Provider{
			ID: provider, Protocol: selection.Protocol, Credential: selection.Credential, NoAuth: selection.NoAuth,
			Client: selection.Client, Models: []model.Metadata{selection.Model},
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *invocation) loadAvailableCatalog() error {
	if err := r.loadProviderCatalog(); err != nil {
		return err
	}
	r.applyDiscoveredModels()
	auth, err := config.LoadChatGPTAuth(r.modelDir())
	if err != nil {
		return err
	}
	return r.setChatGPTModels(auth.Accounts[auth.Active])
}

func (r *invocation) loadProviderCatalog() error {
	specs, warnings, err := config.LoadCatalog(r.modelDir())
	r.notices(warnings)
	if err != nil || len(specs) == 0 {
		return err
	}
	if r.Compat == nil {
		return errors.New("no compatible endpoint factory was registered")
	}
	var providers []model.Provider
	for _, spec := range specs {
		if spec.ID == chatgpt.Provider {
			return errors.New("chatgpt is reserved for Sign in with ChatGPT")
		}
		client, err := r.Compat(spec)
		if err != nil {
			return err
		}
		providers = append(providers, model.Provider{ID: spec.ID, Protocol: spec.Protocol, Credential: spec.CredentialEnv, NoAuth: spec.NoAuth, Models: spec.Metadata(), Client: client})
	}
	r.Models, err = r.Models.WithProviders("user models.json", providers...)
	return err
}

func (r invocation) printCatalog() error {
	catalog := r.Models.Catalog()
	if width := r.listTableWidth(); width > 0 {
		rows := make([][]string, 0, len(catalog))
		for _, entry := range catalog {
			rows = append(rows, []string{
				entry.Name, entry.Protocol, strconv.Itoa(entry.Model.ContextTokens), strconv.Itoa(entry.Model.MaxOutputTokens),
				listCapability(entry.Model.SupportsTools), listCapability(entry.Model.SupportsImages), entry.Source,
			})
		}
		return r.printListTable(width, []string{"MODEL", "PROTOCOL", "CONTEXT", "MAX OUTPUT", "TOOLS", "IMAGES", "SOURCE"}, rows, 1, 0, 6)
	}
	for _, entry := range catalog {
		if _, err := fmt.Fprintf(r.Output, "%s\t%s\ttext=true tools=%t images=%t context=%d output=%d\t%s\n",
			entry.Name, entry.Protocol, entry.Model.SupportsTools, entry.Model.SupportsImages, entry.Model.ContextTokens, entry.Model.MaxOutputTokens, entry.Source); err != nil {
			return err
		}
	}
	return nil
}

func listCapability(supported bool) string {
	if supported {
		return "Yes"
	}
	return "—"
}

// Only the built-in default yields to an available model. Explicit selections
// and the model recorded in a resumed session are resolved separately.
func (r invocation) configuredModel() (name, source string) {
	name, source = r.settings.Model, r.settings.Sources["model"]
	if source != "" || r.Models == nil {
		return name, source
	}
	keys, err := config.LoadCredentials(r.modelDir())
	if err != nil {
		return name, source
	}
	provider, _, _ := strings.Cut(name, "/")
	if selected, err := r.Models.Lookup(name); err == nil &&
		(selected.NoAuth || keys[provider] != "" || strings.TrimSpace(r.Env(selected.Credential)) != "") {
		return name, source
	}
	catalog := r.Models.Catalog()
	// Keep bundled and user-selected defaults ahead of new catalog entries.
	slices.SortStableFunc(catalog, func(a, b model.CatalogEntry) int {
		if a.Source == "provider catalog" && b.Source != a.Source {
			return 1
		}
		if b.Source == "provider catalog" && a.Source != b.Source {
			return -1
		}
		return 0
	})
	for _, entry := range catalog {
		if entry.Protocol == chatgpt.Protocol {
			return entry.Name, "ChatGPT plan"
		}
	}
	for _, entry := range catalog {
		provider, _, _ := strings.Cut(entry.Name, "/")
		if !entry.NoAuth && keys[provider] != "" {
			return entry.Name, "saved provider credentials"
		}
	}
	for _, entry := range catalog {
		if !entry.NoAuth && strings.TrimSpace(r.Env(entry.Credential)) != "" {
			return entry.Name, entry.Credential + " available"
		}
	}
	for _, entry := range catalog {
		if entry.NoAuth {
			return entry.Name, "local model"
		}
	}
	return name, source
}

// Configuration discovery checks credential presence without resolving commands
// or making provider requests just to populate a picker.
func (r invocation) availableModelNames() ([]string, error) {
	keys, err := config.LoadCredentials(r.modelDir())
	if err != nil {
		return nil, err
	}
	var names []string
	if r.Models == nil {
		return names, nil
	}
	for _, entry := range r.Models.Catalog() {
		provider, _, _ := strings.Cut(entry.Name, "/")
		hasEnv := r.Env != nil && entry.Credential != "" && strings.TrimSpace(r.Env(entry.Credential)) != ""
		if entry.NoAuth || entry.Protocol == chatgpt.Protocol || keys[provider] != "" || hasEnv {
			names = append(names, entry.Name)
		}
	}
	return names, nil
}

func (r invocation) printConfig() error {
	s := r.settings
	modelName, modelSource := r.configuredModel()
	var outputTokens any = s.OutputTokens
	if s.OutputTokens == 0 {
		outputTokens = "auto"
	}
	rows := []struct {
		key   string
		value any
	}{
		{"tuiMode", s.TUIMode}, {"steeringMode", s.SteeringMode}, {"followUpMode", s.FollowUpMode},
		{"imagePreview", s.ImagePreview}, {"imageWidth", s.ImageWidth}, {"autoCompact", s.AutoCompact}, {"theme", s.Theme},
		{"compaction.keepRecentTokens", s.KeepRecentTokens},
		{"hideThinkingBlock", s.HideThinkingBlock}, {"wheelLines", s.WheelLines}, {"scrollbar", s.Scrollbar}, {"editorPadding", s.EditorPadding}, {"outputPadding", s.OutputPadding}, {"autocompleteItems", s.AutocompleteItems}, {"modelThinkingLevels", s.ModelThinkingLevels},
		{"model", modelName}, {"stream", s.Stream}, {"logLevel", s.LogLevel}, {"outputTokens", outputTokens},
		{"limits.turns", s.MaxTurns}, {"limits.toolCalls", s.MaxToolCalls}, {"limits.outputBytes", s.MaxOutputBytes}, {"limits.seconds", int(s.Timeout.Seconds())},
		{"httpIdleTimeoutMs", s.HTTPIdleTimeout.Milliseconds()}, {"retry.enabled", s.RetryEnabled}, {"retry.maxRetries", s.MaxRetries}, {"retry.baseDelayMs", s.RetryBaseDelay.Milliseconds()},
		{"permissions.write", s.Write}, {"permissions.overwrite", s.Overwrite}, {"permissions.bash", s.Bash},
		{"appendInstructions", fmt.Sprintf("%d entries", len(s.AppendInstructions))},
	}
	for _, row := range rows {
		source := s.Sources[row.key]
		if row.key == "model" {
			source = modelSource
		} else if row.key == "outputTokens" && s.OutputTokens == 0 {
			source = "model catalog"
		}
		if source == "" {
			source = "built-in"
		}
		if _, err := fmt.Fprintf(r.Output, "%s = %s (%s)\n", row.key, terminalText(fmt.Sprint(row.value)), terminalText(source)); err != nil {
			return err
		}
	}
	return nil
}

func (r invocation) createSession() (*session.Journal, error) {
	if r.sf.ephemeral {
		return session.NewMemory(r.workspace.CWD), nil
	}
	return r.store.Create(r.workspace.CWD)
}

func (r invocation) secrets(key, variable string) []string {
	credentials, _ := config.LoadCredentials(r.modelDir())
	return r.runSecrets(key, variable, credentials)
}

func (r invocation) runSecrets(key, variable string, credentials map[string]string) []string {
	values := append([]string{key}, r.credentialCommands.values()...)
	if auth, err := config.LoadChatGPTAuth(r.modelDir()); err == nil {
		for _, account := range auth.Accounts {
			values = append(values, account.Access, account.Refresh, account.ID)
		}
	}
	for _, saved := range credentials {
		values = append(values, saved)
	}
	for _, name := range r.Models.CredentialNames() {
		if name != variable && !r.sf.ephemeral {
			values = append(values, strings.TrimSpace(r.Env(name)))
		}
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	return values
}

func (r invocation) approval(ask approval, registry *tools.Registry) approval {
	return func(ctx context.Context, call model.ToolCall, preview string) (bool, error) {
		switch call.Name {
		case "edit":
			if r.settings.Write {
				return true, nil
			}
		case "write":
			var args struct{ Overwrite bool }
			if json.Unmarshal(call.Arguments, &args) == nil && r.settings.Write && (!args.Overwrite || r.settings.Overwrite) {
				return true, nil
			}
		case "bash":
			if registry.BashApprovalRequired(call.Arguments) {
				if ask == nil {
					return false, nil
				}
				return ask(ctx, call, preview)
			}
			if r.settings.Bash {
				return true, nil
			}
		}
		if ask == nil {
			return true, nil
		}
		return ask(ctx, call, preview)
	}
}

type jsonEvent struct {
	Version            int                   `json:"version"`
	Type               agent.EventType       `json:"type"`
	Seq                int                   `json:"seq"`
	SessionID          string                `json:"session_id"`
	RunID              string                `json:"run_id"`
	TurnID             string                `json:"turn_id,omitempty"`
	CallID             string                `json:"tool_call_id,omitempty"`
	ToolName           string                `json:"tool_name,omitempty"`
	ExtensionMessageID string                `json:"extension_message_id,omitempty"`
	Status             agent.RunStatus       `json:"status,omitempty"`
	Category           string                `json:"error_category,omitempty"`
	ElapsedMS          *int64                `json:"elapsed_ms,omitempty"`
	Text               string                `json:"text,omitempty"`
	Usage              *jsonUsage            `json:"usage,omitempty"`
	Tool               *jsonTool             `json:"tool,omitempty"`
	ToolResults        []jsonTool            `json:"tool_results,omitempty"`
	ToolNames          []string              `json:"tool_names,omitempty"`
	Retry              *jsonRetry            `json:"retry,omitempty"`
	Compaction         *agent.CompactionInfo `json:"compaction,omitempty"`
}

type jsonRetry struct {
	Attempt    int    `json:"attempt"`
	MaxRetries int    `json:"max_retries"`
	DelayMS    int64  `json:"delay_ms"`
	Reason     string `json:"reason"`
}

type jsonUsage struct {
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
	Total  int `json:"total_tokens"`
}

type jsonTool struct {
	CallID    string           `json:"tool_call_id,omitempty"`
	Name      string           `json:"name"`
	Status    model.ToolStatus `json:"status"`
	Output    string           `json:"output"`
	ExitCode  *int             `json:"exit_code,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
	Images    []model.Image    `json:"images,omitempty"`
	Details   json.RawMessage  `json:"details,omitempty"`
}

func eventRecord(e agent.Event, secrets []string, elapsed time.Duration) jsonEvent {
	clean := func(value string) string {
		for _, secret := range secrets {
			if secret != "" {
				value = strings.ReplaceAll(value, secret, "[redacted]")
			}
		}
		return value
	}
	wire := jsonEvent{
		Version: 1, Type: e.Type, Seq: e.Seq, SessionID: e.SessionID, RunID: e.RunID, TurnID: e.TurnID, CallID: clean(e.ToolCallID), Status: e.Status,
	}
	if e.Type == agent.TextDelta || e.Type == agent.ToolProgress {
		wire.Text = clean(e.Text)
	}
	if e.Type == agent.ToolProgress {
		wire.ToolName = clean(e.ToolName)
	}
	if e.Type == agent.ExtensionReceived {
		wire.ExtensionMessageID = clean(e.ExtensionMessageID)
	}
	if e.Type == agent.RunFinished {
		ms := elapsed.Milliseconds()
		wire.ElapsedMS = &ms
	}
	if e.Err != nil {
		wire.Category = errorCategory(e.Err)
	}
	if e.Retry != nil {
		wire.Retry = &jsonRetry{Attempt: e.Retry.Attempt, MaxRetries: e.Retry.MaxRetries, DelayMS: e.Retry.Delay.Milliseconds(), Reason: e.Retry.Reason}
	}
	wire.Compaction = e.Compaction
	if e.Usage != nil {
		wire.Usage = &jsonUsage{Input: e.Usage.InputTokens, Output: e.Usage.OutputTokens, Total: e.Usage.TotalTokens}
	}
	toolRecord := func(outcome model.Outcome) jsonTool {
		outcome = (session.Service{Secrets: secrets}).RedactOutcome(outcome)
		return jsonTool{CallID: outcome.ID, Name: outcome.Name, Status: outcome.Status, Output: outcome.Output,
			ExitCode: outcome.ExitCode, Truncated: outcome.Truncated, Images: outcome.Images, Details: outcome.Details}
	}
	if e.Outcome != nil {
		tool := toolRecord(*e.Outcome)
		wire.Tool = &tool
	}
	for _, outcome := range e.ToolResults {
		tool := toolRecord(outcome)
		// Each binary payload is delivered once, on its tool_finished event.
		tool.Images = nil
		wire.ToolResults = append(wire.ToolResults, tool)
	}
	if e.Message != nil {
		var text strings.Builder
		for _, b := range e.Message.Blocks {
			text.WriteString(b.Value)
			if b.Call != nil {
				wire.ToolNames = append(wire.ToolNames, clean(b.Call.Name))
			}
		}
		wire.Text = clean(text.String())
	}
	return wire
}

func writeEvent(out *json.Encoder, e agent.Event, secrets []string, elapsed time.Duration) error {
	return out.Encode(eventRecord(e, secrets, elapsed))
}

func errorCategory(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, model.ErrAuthentication):
		return "authentication"
	case errors.Is(err, model.ErrRateLimit), errors.Is(err, model.ErrQuota):
		return "rate_limit"
	case errors.Is(err, model.ErrModelIdleTimeout):
		return "timeout"
	case errors.Is(err, model.ErrProtocol):
		return "protocol"
	case errors.Is(err, model.ErrInterrupted):
		return "interrupted"
	case errors.Is(err, model.ErrRemote), errors.Is(err, model.ErrTransient):
		return "provider"
	case errors.Is(err, model.ErrOutputLimit), errors.Is(err, model.ErrContextOverflow), errors.Is(err, agent.ErrBudget), errors.Is(err, session.ErrContextBudget):
		return "budget"
	case errors.Is(err, io.ErrClosedPipe):
		return "output"
	default:
		return "run"
	}
}
