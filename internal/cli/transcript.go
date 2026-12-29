package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/session"
)

// transcript formats agent events for the interactive conversation.
type transcript struct {
	mu            sync.Mutex
	out           io.Writer
	reply         io.Writer
	thinking      io.Writer
	help          func(string)
	onSteered     func(string)
	onRunStarted  func(string)
	onImage       func(model.Block)
	user          io.Writer
	command       func(transcriptPanel) screenWriter
	sawReasoning  bool
	theme         resources.Theme
	color         bool
	open, sawText bool
	last          byte
	shown         map[string]bool
}

func (v *transcript) style(text, color string) string {
	if !v.color {
		return text
	}
	return resources.Color(text, color)
}

func (v *transcript) endText() {
	if v.open && v.last != '\n' {
		fmt.Fprintln(v.out)
	}
	v.open = false
}

func (v *transcript) text(value string) error {
	if value == "" {
		return nil
	}
	if !v.open {
		if _, err := fmt.Fprintln(v.out, v.style("Pigo", v.theme.Status)); err != nil {
			return err
		}
		v.open = true
	}
	value = terminalText(value)
	v.sawText = true
	v.last = value[len(value)-1]
	destination := v.out
	if v.reply != nil {
		destination = v.reply
	}
	_, err := io.WriteString(destination, value)
	return err
}

func (v *transcript) reasoningDelta(value string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.writeReasoning(value)
}

func (v *transcript) writeReasoning(value string) error {
	if v.thinking == nil || value == "" {
		return nil
	}
	v.endText()
	v.sawReasoning = true
	_, err := io.WriteString(v.thinking, value)
	return err
}

func (v *transcript) preview(text string) {
	for _, line := range strings.Split(strings.TrimRight(terminalText(text), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			line = v.style(line, "green")
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			line = v.style(line, "red")
		}
		fmt.Fprintln(v.out, "  "+line)
	}
}

func (v *transcript) confirm(id, name, preview string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.endText()
	v.shown[id] = true
	fmt.Fprintf(v.out, "%s  %s\n", v.style("Review", "yellow"), terminalText(name))
	v.toolPreview(name, preview)
}

func (v *transcript) toolPreview(name, preview string) {
	if name == "bash" && v.command != nil {
		fmt.Fprintln(v.command(commandPanel), strings.TrimRight(preview, "\n"))
		return
	}
	v.preview(preview)
}

func (v *transcript) event(e agent.Event, secrets []string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch e.Type {
	case agent.RunStarted:
		if v.onRunStarted != nil {
			v.onRunStarted(e.SessionID)
		}
		v.sawText = false
		v.shown = make(map[string]bool)
		fmt.Fprintln(v.out)
	case agent.Steered:
		v.endText()
		if v.user != nil && e.Message != nil {
			fmt.Fprintln(v.out)
			for _, block := range e.Message.Blocks {
				value := redact(block.Value, secrets)
				fmt.Fprintln(v.user, value)
				if v.onSteered != nil {
					v.onSteered(value)
				}
			}
		}
	case agent.ExtensionReceived:
		v.endText()
		if e.Message != nil {
			for _, block := range e.Message.Blocks {
				fmt.Fprintln(v.out, terminalText(redact(block.Value, secrets)))
			}
		}
	case agent.TurnStarted:
		v.endText()
		v.sawReasoning = false
	case agent.TextDelta:
		return v.text(redact(e.Text, secrets))
	case agent.TurnFinished:
		if !v.sawReasoning && e.Message != nil {
			return v.writeReasoning(redact(e.Message.Reasoning, secrets))
		}
	case agent.ToolStarted:
		v.endText()
		if e.Detail != "" && extensionTool(e.ToolName) && v.command != nil {
			fmt.Fprintln(v.command(commandPanel), terminalText(e.ToolName))
			fmt.Fprintln(v.command(commandPanel), redact(e.Detail, secrets))
		}
		if e.Text != "" && !v.shown[e.ToolCallID] {
			fmt.Fprintln(v.out, v.style(terminalText(e.ToolName), v.theme.Status))
			v.toolPreview(e.ToolName, redact(e.Text, secrets))
		}
	case agent.ToolProgress:
		if v.command != nil {
			fmt.Fprintln(v.command(commandPanel), terminalText(redact(e.Text, secrets)))
		}
	case agent.ToolFinished:
		v.endText()
		v.tool(e.Outcome, secrets)
		v.toolImages(e.Outcome)
	case agent.CompactionFinished:
		if e.Status == agent.Succeeded {
			v.endText()
			v.compactionNotice()
		}
	case agent.RunFinished:
		v.endText()
		fmt.Fprintln(v.out)
	}
	return nil
}

func (v *transcript) toolImages(out *model.Outcome) {
	if v.onImage == nil {
		return
	}
	for i := range out.Images {
		v.onImage(model.Block{Attachment: terminalText(out.Name) + " result", Image: &out.Images[i]})
	}
}

func (v *transcript) tool(out *model.Outcome, secrets []string) {
	mark, color, status := "✓", "green", ""
	switch out.Status {
	case model.ToolDenied:
		mark, color, status = "–", "yellow", "denied"
	case model.ToolInterrupted:
		mark, color, status = "–", "yellow", "interrupted"
	case model.ToolOK:
	default:
		mark, color, status = "×", "red", "failed"
	}
	if out.ExitCode != nil {
		exit := fmt.Sprintf("exit %d", *out.ExitCode)
		if status != "" {
			status += " · "
		}
		status += exit
	}
	text := strings.TrimSpace(terminalText(redact(out.Output, secrets)))
	if out.Status == model.ToolOK && (out.Name == "edit" || out.Name == "write") && !strings.Contains(text, "\n") && len(text) <= 160 {
		status = text
	}
	name := terminalText(redact(out.Name, secrets))
	if status != "" {
		name += " · " + status
	}
	output := v.out
	panel := out.Name == "bash" || extensionTool(out.Name)
	if panel && v.command != nil {
		output = v.command(shellPanel(out.Status))
	} else {
		mark = v.style(mark, color)
	}
	fmt.Fprintf(output, "%s %s%s\n", mark, name, shellElapsed(out))
	if out.Name == "read" && out.Status == model.ToolOK && len(out.Images) != 0 {
		fmt.Fprintln(output, "  "+text)
		return
	}
	if text == "" || out.Status == model.ToolOK && !panel {
		return
	}
	// A concise excerpt keeps command failures visible without flooding the terminal.
	lines := strings.Split(text, "\n")
	for _, line := range lines[:min(4, len(lines))] {
		runes := []rune(line)
		if len(runes) > 160 {
			line = string(runes[:160]) + "…"
		}
		fmt.Fprintln(output, "  "+line)
	}
	if len(lines) > 4 || out.Truncated {
		fmt.Fprintln(output, "  …")
	}
}

func extensionTool(name string) bool { return strings.Contains(name, "__") }

func shellElapsed(out *model.Outcome) string {
	if out.DurationMS <= 0 {
		return ""
	}
	if out.DurationMS < 1000 {
		return fmt.Sprintf(" · %dms", out.DurationMS)
	}
	return fmt.Sprintf(" · %.1fs", float64(out.DurationMS)/1000)
}

func shellPanel(status model.ToolStatus) transcriptPanel {
	if status == model.ToolOK {
		return commandOKPanel
	}
	return commandErrorPanel
}

const compactedNotice = "Context compacted · The model uses a summary of earlier messages. Original messages remain in history."

func (v *transcript) compactionNotice() {
	fmt.Fprintln(v.out, v.style(compactedNotice, v.theme.Status))
}

func (v *transcript) savedRecord(record session.Record) {
	switch record.Kind {
	case session.Summary:
		v.compactionNotice()
	case session.ExtensionMessage:
		for _, block := range record.Message.Blocks {
			fmt.Fprintln(v.out, terminalText(block.Value))
		}
	case session.BranchSummary:
		fmt.Fprintln(v.out, "Branch summary")
		_ = v.text(record.Value)
		v.endText()
	case session.User, session.Steering:
		for _, block := range record.Message.Blocks {
			switch {
			case block.Image != nil && v.onImage != nil:
				v.onImage(block)
			case block.Attachment != "":
				fmt.Fprintln(v.user, terminalText("[Attachment: "+block.Attachment+"]"))
			default:
				fmt.Fprintln(v.user, terminalText(block.Value))
			}
		}
	case session.Assistant:
		_ = v.writeReasoning(record.Message.Reasoning)
		for _, block := range record.Message.Blocks {
			_ = v.text(block.Value)
		}
		v.endText()
		for _, block := range record.Message.Blocks {
			if block.Call != nil && block.Call.Name == "bash" {
				var args struct{ Command string }
				if json.Unmarshal(block.Call.Arguments, &args) == nil && args.Command != "" {
					v.toolPreview("bash", "$ "+args.Command)
				}
			}
		}
	case session.ToolResult:
		outcome := *record.Outcome
		outcome.Name = record.ToolName
		v.tool(&outcome, nil)
		v.toolImages(&outcome)
		if record.Message != nil && v.onImage != nil {
			for _, b := range record.Message.Blocks {
				if b.Image != nil {
					v.onImage(b)
				}
			}
		}
	case session.Shell:
		v.toolPreview("bash", "$ "+record.Value)
		outcome := *record.Outcome
		outcome.Name = "bash"
		v.tool(&outcome, nil)
	}
}

func (v *transcript) final(result model.Result) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sawText {
		return nil
	}
	for _, block := range result.Message.Blocks {
		if err := v.text(block.Value); err != nil {
			return err
		}
	}
	v.endText()
	return nil
}

func (v *transcript) resetLine() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.endText()
}
