package cli

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/session"
)

func (r invocation) screenHelp(active *session.Journal) string {
	commands := []string{
		"Commands",
		"/new\tStart a fresh conversation",
		"/resume [id]\tSearch saved sessions and jump to matching messages",
		"/session\tShow the current session ID",
		"/changes [id]\tList recorded file changes or view a diff",
		"/undo ID --apply\tRestore a recorded file change",
		"/tree\tBrowse messages, switch branches or summarize",
		"/context-edit ID TEXT|--omit\tUpdate a message in model context",
		"/label ID [text]\tLabel a message or clear its label",
		"/import PATH\tImport Pigo or Pi v3 JSONL",
		"/editor\tEdit the draft in VISUAL or EDITOR",
		"/queue\tInspect pending messages",
		extensionPanelCommand + "\tInspect tasks from installed extensions",
		"/fork\tFork from an earlier prompt",
		"/clone\tCopy the current branch",
		"/compact\tSummarize older conversation history",
		"",
		"/model [provider/model-id]\tOpen the picker or switch models",
		"/model refresh [provider]\tRefresh provider model catalogs",
		"/scoped-models\tChoose models for Ctrl+P",
		"/settings\tConfigure display, images and defaults",
		"/name [title]\tName the current session",
		"/export [path]\tExport HTML or JSONL",
		"/image\tOpen the latest image attachment",
		"/login\tAdd a provider credential",
		"/logout\tRemove a provider credential",
	}
	keys := []string{
		"Keyboard shortcuts",
		"Enter\tSend the message",
		"@\tBrowse workspace folders and attach files",
		"Ctrl+V\tPaste a screenshot",
		"Ctrl+P\tCycle through available models",
		"Shift+Enter\tInsert a newline",
		"↑ / ↓\tRecall input or select suggestion",
		"Tab\tComplete a slash command",
		"PgUp / PgDn\tScroll the conversation",
		latestShortcut() + "\tJump to the latest message",
		"F2 · F3\tToggle Markdown source · Copy reply",
		"Ctrl+T\tCollapse or expand thinking",
		"Ctrl+G\tEdit draft in external editor",
		"Ctrl+Q\tView, edit or remove queued messages",
		"Ctrl+S\tSave selection in the model picker",
		"Ctrl+C · Ctrl+D\tCancel/clear · Exit if input empty",
		"Enter while working\tSteer the current task",
		altShortcut("Enter") + " while working\tQueue a follow-up",
		altShortcut("↑") + "\tRetrieve queued messages",
	}
	if r.Models != nil {
		if selection, err := r.Models.Lookup(r.effectiveModel(active)); err == nil {
			controls := selection.Model.Controls()
			if len(controls.ThinkingLevels) > 0 {
				commands = append(commands, "/thinking\tChoose "+strings.Join(thinkingChoices(controls.ThinkingLevels), " / "))
				keys = append(keys, "Shift+Tab\tCycle the model's thinking levels")
			}
			if controls.FastMode {
				commands = append(commands, "/fast\tToggle priority processing")
			}
		}
	}
	commands = append(commands, "",
		"!command\tRun shell and keep output in context",
		"!!command\tRun shell with private output",
		"/cancel\tCancel the current task",
		"/exit\tExit Pigo",
		"/help\tShow commands and shortcuts",
	)
	return strings.Join(commands, "\n") + helpSectionBreak + strings.Join(keys, "\n")
}

const helpSectionBreak = "\n\n\n"

func renderHelp(value string, width int, color bool) string {
	commands, keys, _ := strings.Cut(value, helpSectionBreak)
	if width < 116 {
		return "\n" + strings.Join(helpColumn(commands, width, color), "\n") + "\n\n" +
			strings.Join(helpColumn(keys, width, color), "\n") + "\n"
	}
	const gap = 6
	leftWidth := (width - gap) / 2
	left, right := helpColumn(commands, leftWidth, color), helpColumn(keys, width-leftWidth-gap, color)
	var output strings.Builder
	output.WriteByte('\n')
	for i := range max(len(left), len(right)) {
		var l, r string
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		output.WriteString(l)
		if r != "" {
			output.WriteString(strings.Repeat(" ", max(0, leftWidth+gap-ansi.StringWidth(l))))
			output.WriteString(r)
		}
		output.WriteByte('\n')
	}
	return output.String()
}

func helpColumn(value string, width int, color bool) []string {
	title, rows, _ := strings.Cut(value, "\n")
	style := func(text, name string) string {
		if color {
			return resources.Color(text, name)
		}
		return text
	}
	lines := []string{style(ansi.Truncate(title, width, ""), "bright-magenta"), ""}
	entries := strings.Split(rows, "\n")
	labelWidth := 0
	for _, entry := range entries {
		label, _, _ := strings.Cut(entry, "\t")
		labelWidth = max(labelWidth, ansi.StringWidth(label))
	}
	for _, entry := range entries {
		if entry == "" {
			lines = append(lines, "")
			continue
		}
		label, description, _ := strings.Cut(entry, "\t")
		prefix := style(label, "bright-cyan")
		indent := 0
		if labelWidth+16 <= width {
			indent = labelWidth + 4
			prefix += strings.Repeat(" ", indent-ansi.StringWidth(label))
		} else {
			for _, line := range strings.Split(ansi.Wrap(label, width, ""), "\n") {
				lines = append(lines, style(line, "bright-cyan"))
			}
			indent = min(2, width-1)
			prefix = strings.Repeat(" ", indent)
		}
		for _, line := range strings.Split(ansi.Wrap(description, width-indent, ""), "\n") {
			lines = append(lines, prefix+line)
			prefix = strings.Repeat(" ", indent)
		}
	}
	return lines
}
