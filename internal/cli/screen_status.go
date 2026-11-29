package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

type screenStats struct {
	total, latest          model.Usage
	reported               bool
	contextUsed, window    int
	thinking               string
	fastMode               string
	costUSD                float64
	costPartial, costKnown bool
}

func (r invocation) screenStats(journal *session.Journal, name string) screenStats {
	var stats screenStats
	if r.Models != nil {
		if selection, err := r.Models.Lookup(name); err == nil {
			stats.window = selection.Model.ContextTokens
			thinking, fast := r.modelOptions(journal, name, selection.Model)
			stats.thinking = string(thinking)
			if selection.Model.Controls().FastMode {
				stats.fastMode = onOff(fast)
			}
		}
	}
	if journal != nil {
		stats.total, stats.latest, stats.reported = journal.Usage()
		stats.costUSD, stats.costPartial, stats.costKnown = journal.EstimatedCost()
		messages := journal.Messages()
		if len(messages) != 0 {
			stats.contextUsed = session.Estimate(model.Request{Messages: messages})
			if r.contextModel == name {
				stats.contextUsed += r.contextOverhead
			}
		}
	}
	return stats
}

func (m *screen) statusBar(width int) string {
	path := m.run.workspace.CWD
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		switch {
		case path == home:
			path = "~"
		case strings.HasPrefix(path, home+string(filepath.Separator)):
			path = "~" + path[len(home):]
		}
	}
	path = strings.ReplaceAll(terminalText(path), "\n", " ")

	stats := m.stats
	input, output := "—", "—"
	if stats.reported {
		uncached := max(0, stats.total.InputTokens-stats.total.CacheReadTokens-stats.total.CacheWriteTokens)
		input, output = shortTokens(uncached), shortTokens(stats.total.OutputTokens)
	}
	parts := []string{m.style("↑"+input, "cyan"), m.style("↓"+output, "green")}
	if stats.total.CacheReadTokens > 0 {
		parts = append(parts, m.style("R"+shortTokens(stats.total.CacheReadTokens), "magenta"))
	}
	if stats.total.CacheWriteTokens > 0 {
		parts = append(parts, m.style("W"+shortTokens(stats.total.CacheWriteTokens), "blue"))
	}
	if (stats.total.CacheReadTokens > 0 || stats.total.CacheWriteTokens > 0) && stats.latest.CacheReported && stats.latest.InputTokens > 0 {
		hit := float64(stats.latest.CacheReadTokens) * 100 / float64(stats.latest.InputTokens)
		parts = append(parts, m.style(fmt.Sprintf("CH%.1f%%", hit), "bright-cyan"))
	}
	if stats.window > 0 {
		percent := float64(stats.contextUsed) * 100 / float64(stats.window)
		context := fmt.Sprintf("~%.1f%%/%s", percent, shortTokens(stats.window))
		if m.run.settings.AutoCompact {
			context += " (auto)"
		}
		switch {
		case percent >= 90:
			context = m.style(context, "red")
		case percent >= 70:
			context = m.style(context, "yellow")
		}
		parts = append(parts, context)
	}

	if stats.costKnown {
		parts = append(parts, m.style(estimatedCostLabel(stats.costUSD, stats.costPartial), "yellow"))
	}
	left := strings.Join(parts, " ")
	right := m.style(terminalText(m.model), m.theme.Prompt)
	var options []string
	if stats.thinking != "" {
		options = append(options, "thinking "+stats.thinking)
	}
	if stats.fastMode != "" {
		options = append(options, "fast "+stats.fastMode)
	}
	if len(options) > 0 {
		label := strings.Join(options, "  ·  ")
		right += m.style("  ·  ", "gray") + label
		if ansi.StringWidth(left)+ansi.StringWidth(right)+2 > width {
			right = label
		}
	}
	if right != "" {
		gap := width - ansi.StringWidth(left) - ansi.StringWidth(right)
		if gap >= 2 {
			left += strings.Repeat(" ", gap) + right
		}
	}
	return ansi.Truncate(m.style(path, "gray"), width, "…") + "\n" + ansi.Truncate(left, width, "…")
}

func shortTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return strconv.Itoa(n)
	}
}

func (r invocation) showResumeHint(journal *session.Journal) {
	if journal == nil || r.sf.ephemeral {
		return
	}
	parts := []string{shellArg(os.Args[0]), "--resume", journal.Header.ID}
	if r.sf.agentDir != "" {
		parts = append(parts, "--agent-dir", shellArg(r.agentDir))
	}
	if r.sf.sessionDir != "" {
		parts = append(parts, "--session-dir", shellArg(r.store.Dir))
	}
	if journal.Header.Workspace != r.workspace.CWD {
		parts = append(parts, "--allow-other-workspace")
	}
	fmt.Fprintln(r.Diagnostics, "To resume this session:", terminalText(strings.Join(parts, " ")))
}

func shellArg(value string) string {
	if value != "" && strings.Trim(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./-") == "" {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func estimatedCostLabel(cost float64, partial bool) string {
	label := fmt.Sprintf("~$%.4f", cost)
	if cost > 0 && cost < .0001 {
		label = "<$0.0001"
	}
	if partial {
		label += " (partial)"
	}
	return label
}
