package cli

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
	"github.com/jiangbo202/pigo/internal/session"
)

const (
	accountLogin = "Sign in with an account"
	apiKeyLogin  = "Sign in with an API key"
	chatGPTLogin = "Continue with ChatGPT"
)

type preferencePicker struct {
	back         *preferencePicker
	command      string
	items        []string
	values       map[string]string
	selected     int
	provider     string
	input        textinput.Model
	scoped       []string
	resume       *resumeSearch
	modelQuery   string
	modelMatches []string
}

func (m *screen) openPreference(line string) (tea.Cmd, bool) {
	command, arg, _ := strings.Cut(line, " ")
	arg = strings.TrimSpace(arg)
	switch {
	case command == "/editor" && arg == "":
		return m.externalEditor(), true
	case command == "/settings" || command == "/setting":
		return m.openSettings(), true
	case command == "/scoped-models" && arg == "":
		return m.openScopedModelPicker(), true
	case command == "/tree" && (arg == "all" || arg == "user" || arg == "labeled" || arg == "no-tools"):
		m.treeFilter = arg
		return m.openSessionPicker("/tree"), true
	case (command == "/resume" || command == "/tree" || command == "/fork") && arg == "":
		return m.openSessionPicker(command), true
	case command == "/login":
		switch arg {
		case "":
			return m.openPicker("/login-method", []string{accountLogin, apiKeyLogin}, ""), true
		case "openai":
			return m.openPicker("/login-openai", []string{chatGPTLogin, "OpenAI API key"}, ""), true
		case chatgpt.Provider:
			return m.chooseChatGPTAccount(), true
		}
		if _, ok := m.run.apiKeyProviders()[arg]; !ok {
			m.preferenceNotice("Choose a known provider with /login.")
			return nil, true
		}
		return m.promptForKey(arg), true
	case command == "/logout":
		if arg != "" {
			if strings.ContainsAny(arg, " \t\n") {
				m.preferenceNotice("Usage: /logout PROVIDER")
				return nil, true
			}
			return m.logoutPreference(arg), true
		}
		keys, err := config.LoadCredentials(m.run.agentDir)
		if err != nil {
			m.preferenceNotice(err.Error())
			return nil, true
		}
		var providers []string
		for provider := range keys {
			providers = append(providers, provider)
		}
		auth, err := config.LoadChatGPTAuth(m.run.agentDir)
		if err != nil {
			m.preferenceNotice(err.Error())
			return nil, true
		}
		if auth.Active != "" {
			providers = append(providers, chatgpt.Provider)
		}
		slices.Sort(providers)
		providers = slices.Compact(providers)
		if len(providers) == 0 {
			m.preferenceNotice("No saved credentials.")
			return nil, true
		}
		return m.openPicker(command, providers, ""), true
	case command == "/thinking" && arg == "":
		selection, err := m.run.Models.Lookup(m.model)
		if err == nil && len(selection.Model.Controls().ThinkingLevels) > 0 {
			current, _ := m.run.modelOptions(m.active, m.model, selection.Model)
			return m.openPicker(command, thinkingChoices(selection.Model.Controls().ThinkingLevels), string(current)), true
		}
	case command == "/fast" && arg == "":
		selection, err := m.run.Models.Lookup(m.model)
		if err == nil && selection.Model.Controls().FastMode {
			_, fast := m.run.modelOptions(m.active, m.model, selection.Model)
			return m.openPicker(command, []string{"off", "on"}, onOff(fast)), true
		}
	case command == "/model" && (arg == "" || arg == "refresh" || strings.HasPrefix(arg, "refresh ")):
		provider := strings.TrimSpace(strings.TrimPrefix(arg, "refresh"))
		plan := m.run.planCatalogRefresh(provider, arg != "")
		if plan.empty() {
			if arg != "" {
				m.preferenceNotice("No configured model catalog to refresh for this selection.")
			}
			return m.openModelPicker(), true
		}
		m.modelPickerPending = true
		return m.start(func(r *invocation, _ **session.Journal) (task, bool) {
			return func(ctx context.Context, _ approval) {
				_, err := r.refreshCatalog(ctx, plan)
				if err != nil && ctx.Err() == nil {
					fmt.Fprintln(r.Diagnostics, "Model refresh incomplete. Using available catalogs.")
					if arg != "" {
						r.fail(exitRun, err)
					}
				}
			}, false
		}, false), true
	}
	return nil, false
}

func (m *screen) openModelPicker() tea.Cmd {
	auth, _ := config.LoadChatGPTAuth(m.run.agentDir)
	account := auth.Accounts[auth.Active]
	var models []string
	values := make(map[string]string)
	current := m.model
	for _, entry := range m.run.Models.Catalog() {
		label := entry.Name
		if entry.Protocol == chatgpt.Protocol {
			for _, item := range account.Models {
				if item.Slug == entry.Model.ID && item.DisplayName != "" && item.DisplayName != item.Slug {
					label += " · " + terminalText(item.DisplayName)
					break
				}
			}
		}
		models = append(models, label)
		values[label] = entry.Name
		if entry.Name == m.model {
			current = label
		}
	}
	cmd := m.openPicker("/model", models, current)
	m.preferences.values = values
	return cmd
}

func (m *screen) preferenceNotice(text string) {
	m.append("\n" + terminalText(text) + "\n")
	m.refresh(true)
}

func (m *screen) openPicker(command string, items []string, current string) tea.Cmd {
	input := textinput.New()
	input.Cursor.SetMode(cursor.CursorStatic)
	input.Prompt = "Filter › "
	input.CharLimit = 200
	input.KeyMap.Paste.SetEnabled(false)
	m.preferences = &preferencePicker{
		command: command, items: items, selected: max(0, slices.Index(items, current)), input: input,
	}
	return m.preferences.input.Focus()
}

func (m *screen) openLoginProviders(method string) tea.Cmd {
	back := m.preferences
	if method == accountLogin {
		cmd := m.openPicker("/login-account-provider", []string{"OpenAI · ChatGPT"}, "")
		m.preferences.back = back
		return cmd
	}

	keys, err := config.LoadCredentials(m.run.agentDir)
	if err != nil {
		m.preferences = nil
		m.preferenceNotice(err.Error())
		return nil
	}
	providers := m.run.apiKeyProviders()
	items := make([]string, 0, len(providers))
	values := make(map[string]string, len(providers))
	for _, provider := range slices.Sorted(maps.Keys(providers)) {
		status := "not configured"
		if config.IsCredentialCommand(keys[provider]) {
			status = "saved key command"
			if m.run.credentialCommands.failed(keys[provider]) {
				status = "stored key did not resolve"
			}
		} else if keys[provider] != "" {
			status = "saved key"
		} else if m.run.Env != nil && strings.TrimSpace(m.run.Env(providers[provider])) != "" {
			status = "environment key"
		}
		label := provider + " · " + status
		items = append(items, label)
		values[label] = provider
	}
	cmd := m.openPicker("/login-key-provider", items, "")
	m.preferences.values = values
	m.preferences.back = back
	return cmd
}

func (m *screen) chooseChatGPTAccount() tea.Cmd {
	auth, err := config.LoadChatGPTAuth(m.run.agentDir)
	if err != nil {
		m.preferences = nil
		m.preferenceNotice(err.Error())
		return nil
	}
	if len(auth.Accounts) == 0 {
		return m.startChatGPTLogin("")
	}
	var items []string
	values := make(map[string]string, len(auth.Accounts))
	current := ""
	for id, account := range auth.Accounts {
		label := chatGPTAccountLabel(account, id == auth.Active)
		if _, exists := values[label]; exists {
			label += " · " + id
		}
		items = append(items, label)
		values[label] = id
		if id == auth.Active {
			current = label
		}
	}
	slices.Sort(items)
	items = append(items, "Add a ChatGPT account")
	back := m.preferences
	cmd := m.openPicker("/login-chatgpt", items, current)
	m.preferences.back = back
	m.preferences.values = values
	return cmd
}

func (m *screen) startChatGPTLogin(id string) tea.Cmd {
	m.preferences = nil
	return m.start(func(r *invocation, active **session.Journal) (task, bool) {
		return func(ctx context.Context, _ approval) {
			if err := r.loginChatGPT(ctx, *active, id); err != nil && ctx.Err() == nil {
				r.fail(exitRun, err)
			}
		}, false
	}, false)
}

func (m *screen) logoutPreference(provider string) tea.Cmd {
	if provider != chatgpt.Provider {
		return m.changePreference(func(r *invocation, _ *session.Journal) { r.logout(provider) })
	}
	m.preferences = nil
	return m.start(func(r *invocation, active **session.Journal) (task, bool) {
		return func(ctx context.Context, _ approval) {
			if err := r.logoutChatGPT(ctx, *active); err != nil {
				r.fail(exitRun, err)
			}
		}, false
	}, false)
}

func (m *screen) promptForKey(provider string) tea.Cmd {
	input := textinput.New()
	input.Cursor.SetMode(cursor.CursorStatic)
	input.Prompt = "Key › "
	input.Placeholder = "Paste API key or !command"
	input.EchoMode = textinput.EchoPassword
	input.CharLimit = 8193
	input.KeyMap.Paste.SetEnabled(false)
	m.preferences = &preferencePicker{provider: provider, input: input, back: m.preferences}
	return m.preferences.input.Focus()
}

func (p *preferencePicker) matches() []string {
	query := strings.ToLower(strings.TrimSpace(p.input.Value()))
	if query == "" {
		return p.items
	}
	if p.command == "/model" {
		if query != p.modelQuery {
			p.modelQuery = query
			p.modelMatches = rankModelChoices(p.items, p.values, query)
		}
		return p.modelMatches
	}
	var items []string
	if p.resume != nil {
		items = append(items, p.resume.labels...)
	}
	for _, value := range p.items {
		if strings.Contains(strings.ToLower(value), query) {
			items = append(items, value)
		}
	}
	return items
}

func (m *screen) preferenceKey(msg tea.KeyMsg) tea.Cmd {
	p := m.preferences
	if p.command == "/tree" && msg.String() == "ctrl+f" {
		filters := []string{"all", "user", "labeled", "no-tools"}
		m.treeFilter = filters[(slices.Index(filters, m.treeFilter)+1)%len(filters)]
		return m.openSessionPicker("/tree")
	}
	if cmd, handled := m.queueKey(msg); handled {
		return cmd
	}
	switch msg.String() {
	case "esc", "ctrl+c":
		if p.resume != nil && p.resume.cancel != nil {
			p.resume.cancel()
		}
		p.input.Reset()
		m.preferences = p.back
		if p.back != nil {
			return p.back.input.Focus()
		}
		return nil
	}
	if p.provider != "" {
		if msg.Type == tea.KeyEnter && !msg.Alt {
			key := p.input.Value()
			if strings.TrimSpace(key) == "" {
				return nil
			}
			p.input.Reset()
			return m.changePreference(func(r *invocation, _ *session.Journal) {
				if err := config.SaveCredential(r.agentDir, p.provider, key); err != nil {
					r.fail(exitRun, err)
					return
				}
				r.childModels.revoke(p.provider)
				if command := strings.TrimSpace(key); config.IsCredentialCommand(command) {
					r.credentialCommands.reset(command)
					fmt.Fprintln(r.Diagnostics, "API key command saved for", p.provider)
				} else {
					fmt.Fprintln(r.Diagnostics, "API key saved for", p.provider)
				}
			})
		}
	} else {
		switch msg.String() {
		case "up":
			p.selected = max(0, p.selected-1)
			return nil
		case "down":
			p.selected = max(0, min(len(p.matches())-1, p.selected+1))
			return nil
		case "enter", "ctrl+s":
			persist := msg.String() == "ctrl+s"
			if persist && p.command == "/scoped-models" {
				return m.saveScopedModels(p.scoped)
			}
			if persist && p.command != "/model" {
				return nil
			}
			items := p.matches()
			if len(items) == 0 {
				return nil
			}
			selected := items[p.selected]
			switch {
			case p.command == "/settings":
				return m.chooseSetting(p.values[selected])
			case strings.HasPrefix(p.command, "/settings/"):
				return m.saveSetting(strings.TrimPrefix(p.command, "/settings/"), selected)
			}
			switch p.command {
			case extensionPanelCommand:
				return m.inspectExtensionTask(p.values[selected])
			case "/tree":
				id := p.values[selected]
				back := p
				cmd := m.openPicker("/tree-action", []string{"Switch branch", "Switch with summary", "Label message"}, "")
				m.preferences.back = back
				m.preferences.values = map[string]string{"target": id}
				return cmd
			case "/tree-action":
				id := p.values["target"]
				if selected == "Label message" {
					m.preferences = nil
					m.editor.SetValue("/label " + id + " ")
					return nil
				}
				if selected == "Switch with summary" {
					id += " --summary"
				}
				m.preferences = nil
				return m.start(func(r *invocation, active **session.Journal) (task, bool) {
					return func(ctx context.Context, _ approval) { r.sessionCommand(ctx, active, "/tree", id) }, false
				}, false)
			case "/resume":
				return m.resumeSelection(p, selected)
			case "/fork":
				arg := p.values[selected]
				m.preferences = nil
				return m.start(func(r *invocation, active **session.Journal) (task, bool) {
					return func(ctx context.Context, _ approval) { r.sessionCommand(ctx, active, p.command, arg) }, false
				}, false)
			case "/scoped-models":
				if i := slices.Index(p.scoped, selected); i >= 0 {
					p.scoped = slices.Delete(p.scoped, i, i+1)
				} else {
					p.scoped = append(p.scoped, selected)
				}
				return nil
			case "/login-method":
				return m.openLoginProviders(selected)
			case "/login-account-provider":
				return m.chooseChatGPTAccount()
			case "/login-key-provider":
				return m.promptForKey(p.values[selected])
			case "/login-openai":
				if selected == chatGPTLogin {
					return m.chooseChatGPTAccount()
				}
				return m.promptForKey("openai")
			case "/login-chatgpt":
				return m.startChatGPTLogin(p.values[selected])
			case "/logout":
				return m.logoutPreference(selected)
			case "/thinking":
				return m.changePreference(func(r *invocation, active *session.Journal) { r.setThinking(active, selected) })
			case "/fast":
				return m.changePreference(func(r *invocation, active *session.Journal) { r.setFast(active, selected) })
			case "/model":
				return m.changePreference(func(r *invocation, active *session.Journal) { r.selectModel(active, p.values[selected], persist) })
			}
		}
	}
	before := p.input.Value()
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	if p.provider == "" && p.input.Value() != before {
		p.selected = 0
		if p.resume != nil {
			return tea.Batch(cmd, m.searchResume(p))
		}
	}
	return cmd
}

func (m *screen) changePreference(change func(*invocation, *session.Journal)) tea.Cmd {
	m.preferences = nil
	return m.start(func(r *invocation, active **session.Journal) (task, bool) {
		change(r, *active)
		return nil, false
	}, false)
}

func (m *screen) preferenceView(top string, width int) string {
	if strings.HasPrefix(m.preferences.command, "/settings") {
		return m.settingsView(top, width)
	}
	p := m.preferences
	fit := func(value string) string { return ansi.Truncate(terminalText(value), width, "…") }
	if m.height < 3 {
		return ansi.Truncate(p.input.View(), width, "…")
	}
	title, help := "", "↑/↓ choose  ·  Enter confirm  ·  Esc cancel"

	switch p.command {
	case extensionPanelCommand:
		title = "Extension tasks"
		help = "↑/↓ browse · Enter details · Esc close"
	case "/queue":
		title = "Pending messages"
		help = "Enter edit · Delete remove · Esc close"
	case "/resume":
		title = "Resume a saved session"
		if status := p.resume.status; status != "" {
			title += " · " + status
		}
		help = "↑/↓ choose · Enter resume or jump to match · Esc cancel"
	case "/tree":
		title = "Conversation tree · " + m.treeFilter
		help = "Enter actions · Ctrl+F filter · Esc close"
	case "/fork":
		title = "Fork and edit a previous prompt"
	case "/scoped-models":
		title = "Models for Ctrl+P"
		help = "Enter toggle · Ctrl+S save · Esc cancel · Empty uses all available models"
	case "/model":
		title = "Select model"
		help = "↑/↓ choose  ·  Enter select  ·  Ctrl+S save default  ·  Esc cancel"
	case "/thinking":
		title = "Select thinking level"
	case "/fast":
		title = "Fast mode"
	case "/login-method":
		title = "Choose a sign-in method"
	case "/login-account-provider":
		title = "Choose an account provider"
	case "/login-key-provider":
		title = "Choose an API key provider"
	case "/login-openai":
		title = "OpenAI sign-in method"
	case "/login-chatgpt":
		title = "Choose a ChatGPT account"
	case "/logout":
		title = "Remove a saved credential"
	}
	if p.provider != "" {
		title = "API key for " + p.provider
		help = "Enter save  ·  Esc cancel"
	}
	if p.back != nil {
		help = strings.Replace(help, "Esc cancel", "Esc back", 1)
	}
	lines := []string{m.style(fit(title), m.theme.Status), ansi.Truncate(p.input.View(), width, "…")}
	if p.provider == "" && m.height > 3 {
		items := p.matches()
		rows := m.height - 4
		from := max(0, p.selected-rows+1)
		for i := from; i < min(len(items), from+rows); i++ {
			item := items[i]
			if p.command == "/scoped-models" {
				mark := "[ ] "
				if slices.Contains(p.scoped, item) {
					mark = "[✓] "
				}
				item = mark + item
			}
			label := "  " + item
			if i == p.selected {
				label = m.style(fit("› "+item), m.theme.Prompt)
			} else {
				label = fit(label)
			}
			lines = append(lines, label)
		}
		if len(items) == 0 && rows > 0 {
			lines = append(lines, fit("No matches"))
		}
	}
	lines = append(lines, fit(help))
	if m.height > 3 {
		lines = append([]string{top}, lines...)
	}
	return strings.Join(lines, "\n")
}
