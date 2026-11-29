package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/resources"
)

type screenSetting struct {
	key, label, value string
	choices           []string
}

func (m *screen) settingsItems() []screenSetting {
	s := m.run.settings
	defaultModel, _ := m.run.configuredModel()
	items := []screenSetting{
		{"imagePreview", "Image preview", s.ImagePreview, []string{"auto", "color", "off"}},
		{"imageWidth", "Image width (cells)", strconv.Itoa(s.ImageWidth), []string{"40", "60", "80", "120", "160"}},
		{"hideThinkingBlock", "Hide thinking", strconv.FormatBool(s.HideThinkingBlock), []string{"false", "true"}},
		{"autoCompact", "Auto-compact", strconv.FormatBool(s.AutoCompact), []string{"true", "false"}},
		{"theme", "Theme", s.Theme, []string{"default"}},
		{"wheelLines", "Wheel scroll lines", strconv.Itoa(s.WheelLines), []string{"1", "3", "5", "10"}},
		{"scrollbar", "Show scrollbar", strconv.FormatBool(s.Scrollbar), []string{"false", "true"}},
		{"editorPadding", "Editor left padding", strconv.Itoa(s.EditorPadding), []string{"0", "1", "2", "3"}},
		{"outputPadding", "Output padding", strconv.Itoa(s.OutputPadding), []string{"0", "1", "2", "3"}},
		{"autocompleteItems", "Autocomplete items", strconv.Itoa(s.AutocompleteItems), []string{"3", "4", "5", "7", "10", "15", "20"}},
		{"defaultModel", "Default model", defaultModel, nil},
	}
	for _, item := range m.run.resources.Items {
		if item.Kind == "themes" {
			items[4].choices = append(items[4].choices, item.Name)
		}
	}
	if m.run.Models != nil {
		items[10].choices, _ = m.run.availableModelNames()
		if selection, err := m.run.Models.Lookup(m.model); err == nil && len(selection.Model.Controls().ThinkingLevels) > 0 {
			level := s.ModelThinkingLevels[m.model]
			if level == "" {
				level = string(selection.Model.Controls().DefaultThinking)
				if level == "" {
					level = string(selection.Model.Controls().ThinkingLevels[0])
				}
			}
			items = append(items, screenSetting{"modelThinkingLevels", "Default thinking", level, thinkingChoices(selection.Model.Controls().ThinkingLevels)})
		}
	}
	items = append(items,
		screenSetting{"steeringMode", "Steering delivery", s.SteeringMode, []string{"one-at-a-time", "all"}},
		screenSetting{"followUpMode", "Follow-up delivery", s.FollowUpMode, []string{"one-at-a-time", "all"}},
		screenSetting{"tuiMode", "TUI mode", s.TUIMode, []string{"fullscreen", "regular"}})
	return items
}

func (m *screen) openSettings() tea.Cmd {
	var labels []string
	values := map[string]string{}
	for _, item := range m.settingsItems() {
		field := item.key
		if field == "defaultModel" {
			field = "model"
		}
		source := m.run.settings.Sources[field]
		if item.key == "defaultModel" {
			_, source = m.run.configuredModel()
		}
		if item.key == "theme" && m.run.rf.theme != "" {
			item.value = m.run.rf.theme
			source = "--theme"
		}
		if source == "" {
			source = "Built-in"
		} else {
			source = filepath.Clean(source)
		}
		label := fmt.Sprintf("%s\t%s\t%s", item.label, item.value, source)
		labels = append(labels, label)
		values[label] = item.key
	}
	cmd := m.openPicker("/settings", labels, "")
	m.preferences.values = values
	return cmd
}

func (m *screen) chooseSetting(key string) tea.Cmd {
	for _, item := range m.settingsItems() {
		if item.key != key {
			continue
		}
		back := m.preferences
		cmd := m.openPicker("/settings/"+key, item.choices, item.value)
		m.preferences.back = back
		return cmd
	}
	return nil
}

func (m *screen) saveSetting(key, selected string) tea.Cmd {
	var value any = selected
	switch key {
	case "hideThinkingBlock", "autoCompact", "scrollbar":
		value = selected == "true"
	case "imageWidth", "wheelLines", "editorPadding", "outputPadding", "autocompleteItems":
		number, err := strconv.Atoi(selected)
		if err != nil {
			m.copyStatus = err.Error()
			return nil
		}
		value = number
	case "modelThinkingLevels":
		levels := map[string]string{}
		for name, level := range m.run.settings.ModelThinkingLevels {
			levels[name] = level
		}
		levels[m.model] = selected
		value = levels
	}
	var err error
	if key == "theme" && selected != "default" {
		item, lookupErr := m.run.resources.Find("themes", selected)
		if lookupErr != nil {
			m.copyStatus = lookupErr.Error()
			return nil
		}
		if _, themeErr := item.Theme(); themeErr != nil {
			m.copyStatus = themeErr.Error()
			return nil
		}
	}
	m.copyStatus = ""
	if key == "defaultModel" {
		names, lookupErr := m.run.availableModelNames()
		if lookupErr != nil {
			m.copyStatus = lookupErr.Error()
			return nil
		}
		if !slices.Contains(names, selected) {
			m.copyStatus = "Configure this provider with /login before saving a default model"
			return nil
		}
		provider, id, _ := strings.Cut(selected, "/")
		err = config.SaveDefaultModel(m.run.agentDir, provider, id)
	} else {
		err = config.SavePreference(m.run.agentDir, key, value)
	}
	if err != nil {
		m.copyStatus = err.Error()
		return nil
	}
	settings, err := m.run.loadSettings(m.run.agentDir, m.run.workspace)
	if err != nil {
		m.copyStatus = err.Error()
		return nil
	}
	current := m.run.settings
	if current.Sources == nil {
		current.Sources = map[string]string{}
	}
	field := key
	if field == "defaultModel" {
		field = "model"
	}
	if !strings.HasPrefix(current.Sources[field], "--") {
		switch key {
		case "steeringMode":
			current.SteeringMode = settings.SteeringMode
		case "followUpMode":
			current.FollowUpMode = settings.FollowUpMode
		case "tuiMode":
			current.TUIMode = settings.TUIMode
		case "imagePreview":
			current.ImagePreview = settings.ImagePreview
		case "imageWidth":
			current.ImageWidth = settings.ImageWidth
		case "hideThinkingBlock":
			current.HideThinkingBlock = settings.HideThinkingBlock
		case "autoCompact":
			current.AutoCompact = settings.AutoCompact
		case "theme":
			current.Theme = settings.Theme
		case "wheelLines":
			current.WheelLines = settings.WheelLines
		case "scrollbar":
			current.Scrollbar = settings.Scrollbar
		case "editorPadding":
			current.EditorPadding = settings.EditorPadding
		case "outputPadding":
			current.OutputPadding = settings.OutputPadding
		case "autocompleteItems":
			current.AutocompleteItems = settings.AutocompleteItems
		case "modelThinkingLevels":
			current.ModelThinkingLevels = settings.ModelThinkingLevels
		case "defaultModel":
			current.Model = settings.Model
		}
		current.Sources[field] = settings.Sources[field]
	}
	settings = current
	m.run.settings = settings
	m.hideThinking = settings.HideThinkingBlock
	m.applySettingsTheme()
	m.resize(m.width, m.height)
	return m.openSettings()
}

func (m *screen) applySettingsTheme() {
	name := m.run.settings.Theme
	if m.run.rf.theme != "" {
		name = m.run.rf.theme
	}
	theme := resources.Theme{Prompt: "bright-cyan", Status: "bright-magenta"}
	if name != "" && name != "default" {
		item, err := m.run.resources.Find("themes", name)
		if err != nil {
			m.copyStatus = err.Error()
			return
		}
		theme, err = item.Theme()
		if err != nil {
			m.copyStatus = err.Error()
			return
		}
	}
	m.theme = theme
	color := m.color
	m.editor.SetPromptFunc(2+m.run.settings.EditorPadding, func(line int) string {
		prefix := strings.Repeat(" ", m.run.settings.EditorPadding)
		if line != 0 {
			return prefix + "  "
		}
		if color {
			return prefix + resources.Color("› ", theme.Prompt)
		}
		return prefix + "› "
	})
}

// Render settings independently of the generic picker so values retain their
// own column and configuration paths cannot push them out of the viewport.
func (m *screen) settingsView(top string, width int) string {
	p := m.preferences
	fit := func(s string) string { return ansi.Truncate(s, width, "…") }
	if m.height < 3 {
		return fit(p.input.View())
	}
	title := "Settings"
	if strings.HasPrefix(p.command, "/settings/") {
		key := strings.TrimPrefix(p.command, "/settings/")
		for _, item := range m.settingsItems() {
			if item.key == key {
				title = item.label
				break
			}
		}
	}
	items := p.matches()
	selected := ""
	if len(items) > 0 {
		selected = items[min(p.selected, len(items)-1)]
	}
	source := "Built-in"
	scope := "Applies immediately"
	if strings.HasSuffix(p.command, "/tuiMode") {
		scope = "Applies after restarting Pigo"
	}
	if p.command == "/settings" && selected != "" {
		fields := strings.SplitN(selected, "\t", 3)
		if len(fields) == 3 {
			source = fields[2]
		}
		key := p.values[selected]
		if key == "tuiMode" {
			scope = "Applies after restarting Pigo"
		}
		if key == "defaultModel" || key == "modelThinkingLevels" {
			scope = "Applies to new sessions"
		}
		if key == "modelThinkingLevels" {
			scope += " · " + m.model
		}
	} else if strings.HasPrefix(p.command, "/settings/") {
		source = filepath.Join(m.run.agentDir, "settings.json")
		key := strings.TrimPrefix(p.command, "/settings/")
		if key == "defaultModel" || key == "modelThinkingLevels" {
			scope = "Applies to new sessions"
		}
	}
	details := []string{fit("Source  " + terminalText(source)), fit(scope)}
	help := "↑/↓ select · Enter edit · Esc close"
	if p.command != "/settings" {
		help = "↑/↓ select · Enter save · Esc back"
	}
	if m.copyStatus != "" {
		details[0] = fit(m.copyStatus)
	}
	lines := []string{fit(top), m.style(fit(title), m.theme.Status), fit(p.input.View()), ""}
	nameWidth := min(26, max(8, (width-4)/2))
	sourceWidth := 0
	if width >= 74 {
		sourceWidth = 12
	}
	valueWidth := max(1, width-4-nameWidth-sourceWidth)
	cell := func(s string, n int) string {
		s = ansi.Truncate(terminalText(s), n, "…")
		return s + strings.Repeat(" ", max(0, n-ansi.StringWidth(s)))
	}
	row := func(name, value, origin string) string {
		text := cell(name, nameWidth) + "  " + cell(value, valueWidth)
		if sourceWidth > 0 {
			text += "  " + cell(origin, sourceWidth-2)
		}
		return text
	}
	if p.command == "/settings" {
		lines = append(lines, m.style(fit("  "+row("SETTING", "VALUE", "SOURCE")), "gray"))
	}
	rows := max(0, m.height-len(lines)-len(details)-2)
	from := max(0, p.selected-rows+1)
	for i := from; i < min(len(items), from+rows); i++ {
		label := items[i]
		if p.command == "/settings" {
			fields := strings.SplitN(label, "\t", 3)
			if len(fields) == 3 {
				origin := fields[2]
				switch {
				case origin == "Built-in":
				case strings.HasPrefix(origin, "--"):
					origin = "CLI"
				case origin == "ChatGPT plan", origin == "saved provider credentials", origin == "local model", strings.HasSuffix(origin, " available"):
					origin = "Automatic"
				case filepath.Clean(origin) == filepath.Join(m.run.agentDir, "settings.json"):
					origin = "User"
				case strings.Contains(origin, ".pigo"):
					origin = "Project"
				default:
					origin = "Environment"
				}
				label = row(fields[0], fields[1], origin)
			}
		}
		prefix := "  "
		if i == p.selected {
			prefix = "› "
		}
		label = fit(prefix + label)
		if i == p.selected {
			label = m.style(label, m.theme.Prompt)
		}
		lines = append(lines, label)
	}
	if len(items) == 0 && rows > 0 {
		lines = append(lines, fit("  No matches"))
	}
	lines = append(lines, "")
	for _, detail := range details {
		lines = append(lines, m.style(detail, "gray"))
	}
	lines = append(lines, fit(help))
	return strings.Join(lines[:min(len(lines), m.height)], "\n")
}
