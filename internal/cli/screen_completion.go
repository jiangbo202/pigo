package cli

import (
	"slices"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type slashCommand struct {
	name, description string
}

type slashCompletion struct {
	matches    []slashCommand
	selected   int
	file       bool
	pinned     bool
	query      string
	row        int
	start, end int
}

var builtInSlashCommands = []slashCommand{
	{"/import", "Import Pigo or Pi JSONL as a new session"},
	{"/editor", "Edit the draft in VISUAL or EDITOR"},
	{"/label", "Label a conversation message"},
	{"/queue", "View, edit or remove queued messages"},
	{extensionPanelCommand, "Inspect tasks from installed extensions"},
	{"/settings", "Configure appearance and behavior"},
	{"/cancel", "Cancel the current task"},
	{"/clone", "Copy the current conversation branch"},
	{"/compact", "Compact conversation history"},
	{"/exit", "Exit Pigo"},
	{"/export", "Export conversation as HTML or JSONL"},
	{"/fork", "Fork from an earlier prompt"},
	{"/help", "Show commands and shortcuts"},
	{"/image", "Open the latest image attachment"},
	{"/login", "Add a provider credential"},
	{"/logout", "Remove a provider credential"},
	{"/model", "Choose a model"},
	{"/name", "Name the current session"},
	{"/new", "Start a new conversation"},
	{"/quit", "Exit Pigo"},
	{"/resume", "Resume a conversation"},
	{"/session", "Show the current session ID"},
	{"/changes", "List recorded file changes or show a diff"},
	{"/undo", "Restore a recorded file change"},
	{"/scoped-models", "Choose models for Ctrl+P"},
	{"/tree", "Browse conversation checkpoints"},
	{"/context-edit", "Replace or omit a message in model context"},
}

func (m *screen) updateCompletion() {
	if m.updateFileCompletion() {
		return
	}
	m.clearFileCompletion()
	m.completion = slashCompletion{}
	if m.cancel == nil {
		m.updateSlashCompletion(m.editor.Value())
	}
}

func (m *screen) updateSlashCompletion(value string) {
	m.completion = slashCompletion{}
	if !strings.HasPrefix(value, "/") || strings.ContainsFunc(value, unicode.IsSpace) {
		return
	}
	commands := slices.Clone(builtInSlashCommands)
	if m.run.Models != nil {
		if selection, err := m.run.Models.Lookup(m.model); err == nil {
			controls := selection.Model.Controls()
			if len(controls.ThinkingLevels) > 0 {
				commands = append(commands, slashCommand{"/thinking", "Choose a reasoning level"})
			}
			if controls.FastMode {
				commands = append(commands, slashCommand{"/fast", "Toggle priority processing"})
			}
		}
	}
	for _, item := range m.run.resources.Items {
		if item.Kind == "skills" {
			commands = append(commands, slashCommand{"/skill:" + item.Name, item.Description})
		}
	}
	for name, command := range m.run.HostCommands {
		if command != nil {
			commands = append(commands, slashCommand{"/" + name, "Custom command"})
		}
	}

	matches := make([]slashCommand, 0, len(commands))
	for _, command := range commands {
		if strings.HasPrefix(command.name, value) && !(m.run.sf.ephemeral && command.name == "/resume") {
			matches = append(matches, command)
		}
	}
	slices.SortStableFunc(matches, func(a, b slashCommand) int { return strings.Compare(a.name, b.name) })
	matches = slices.CompactFunc(matches, func(a, b slashCommand) bool { return a.name == b.name })
	if len(matches) == 1 && matches[0].name == value {
		return
	}
	m.completion.matches = matches
}

func (m *screen) completeSlashKey(msg tea.KeyMsg) bool {
	completion := &m.completion
	if completion.file && len(completion.matches) == 0 && m.fileScan != nil {
		switch msg.String() {
		case "enter", "tab":
			return true
		case "esc":
			m.completion = slashCompletion{}
			m.clearFileCompletion()
			return true
		}
	}
	if len(completion.matches) == 0 || (m.cancel != nil && !completion.file) {
		return false
	}
	switch msg.Type {
	case tea.KeyUp, tea.KeyDown:
		if msg.Alt {
			return false
		}
		delta := 1
		if msg.Type == tea.KeyUp {
			delta = -1
		}
		count := len(completion.matches)
		completion.selected = (completion.selected + delta + count) % count
		completion.pinned = completion.file
	case tea.KeyTab, tea.KeyEnter:
		if msg.Alt {
			return false
		}
		if completion.file {
			m.applyFileCompletion(completion.matches[completion.selected].description)
			return true
		}
		if msg.Type == tea.KeyEnter {
			for _, match := range completion.matches {
				if match.name == m.editor.Value() {
					return false
				}
			}
		}
		m.editor.SetValue(completion.matches[completion.selected].name)
		m.recall, m.draft = len(m.history), ""
		m.completion = slashCompletion{}
	case tea.KeyEsc:
		m.completion = slashCompletion{}
		m.clearFileCompletion()
	default:
		return false
	}
	return true
}

func (m *screen) slashMenu(pager string, width int) string {
	rows := strings.Split(pager, "\n")
	menu := m.completionRows(width, len(rows))
	if len(menu) == 0 {
		return pager
	}
	copy(rows[len(rows)-len(menu):], menu)
	return strings.Join(rows, "\n")
}

func (m *screen) completionRows(width, limit int) []string {
	completion := m.completion
	if len(completion.matches) == 0 || (m.cancel != nil && !completion.file) || m.review != nil || m.canceling {
		return nil
	}
	count := min(max(3, m.run.settings.AutocompleteItems), limit, len(completion.matches))
	if count <= 0 {
		return nil
	}
	rows := make([]string, count)
	start := max(0, completion.selected-count+1)
	visible := completion.matches[start : start+count]
	nameWidth := 0
	for _, command := range visible {
		nameWidth = max(nameWidth, ansi.StringWidth(command.name))
	}
	for i, command := range visible {
		label := terminalText(command.name)
		prefix, color := "  ", m.theme.Prompt
		if start+i == completion.selected {
			prefix, color = "› ", m.theme.Status
		}
		line := m.style(prefix+label, color)
		if width > nameWidth+8 {
			description := strings.ReplaceAll(terminalText(command.description), "\n", " ")
			line += strings.Repeat(" ", max(0, nameWidth+2-ansi.StringWidth(label))) + m.style(description, "gray")
		}
		rows[i] = ansi.Truncate(line, width, "…")
	}
	return rows
}
