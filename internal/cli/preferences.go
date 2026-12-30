package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
	"github.com/jiangbo202/pigo/internal/session"
)

func (r *invocation) selectModel(journal *session.Journal, name string, persist bool) {
	selection, err := r.Models.Lookup(name)
	if err != nil {
		r.fail(exitUsage, err)
		return
	}
	if persist {
		provider, id, _ := strings.Cut(name, "/")
		if err := config.SaveDefaultModel(r.agentDir, provider, id); err != nil {
			r.fail(exitRun, err)
			return
		}
		if r.settings.Sources["model"] != "--model" {
			settings, _, err := config.LoadSettings(r.agentDir, r.workspace, r.Env, r.DefaultModel)
			if err != nil {
				r.fail(exitRun, err)
				return
			}
			r.settings.Model = settings.Model
			r.settings.Sources = maps.Clone(r.settings.Sources)
			r.settings.Sources["model"] = settings.Sources["model"]
		}
	}
	thinking, fast := r.modelOptions(journal, name, selection.Model)
	if r.effectiveModel(journal) != name {
		fast = false
	}
	if err := r.saveModelOptions(journal, name, thinking, fast); err != nil {
		r.fail(exitRun, err)
		return
	}
	r.modelOverride = name
	if persist {
		fmt.Fprintln(r.Diagnostics, "Default model saved:", name)
	} else {
		fmt.Fprintln(r.Diagnostics, "pigo: model", name, "(current session · /model then Ctrl+S to save as default)")
	}
}

func (r invocation) validateModelOptions(name string, metadata model.Metadata) error {
	controls := metadata.Controls()
	if r.thinkingOverride != "" && !slices.Contains(controls.ThinkingLevels, r.thinkingOverride) {
		if len(controls.ThinkingLevels) != 0 {
			return fmt.Errorf("%s supports thinking levels: %s", name, strings.Join(thinkingChoices(controls.ThinkingLevels), ", "))
		}
		if r.thinkingOverride.Enabled() {
			return fmt.Errorf("%s does not support configurable thinking", name)
		}
	}
	if r.fastOverride != nil && *r.fastOverride && !controls.FastMode {
		return fmt.Errorf("%s does not support fast mode", name)
	}
	return nil
}

func (r invocation) modelOptions(journal *session.Journal, name string, metadata model.Metadata) (model.Thinking, bool) {
	controls := metadata.Controls()
	thinking := model.Thinking(r.settings.ModelThinkingLevels[name])
	var fast bool
	if journal != nil {
		if saved, level, speed := journal.ModelSettings(); saved == name {
			thinking, fast = level, speed
		}
	}
	if r.thinkingOverride != "" {
		thinking = r.thinkingOverride
	}
	if r.fastOverride != nil {
		fast = *r.fastOverride
	}
	if !slices.Contains(controls.ThinkingLevels, thinking) {
		thinking = controls.DefaultThinking
		if thinking == "" && len(controls.ThinkingLevels) != 0 {
			thinking = controls.ThinkingLevels[0]
		}
	}
	return thinking, fast && controls.FastMode
}

func thinkingChoices(levels []model.Thinking) []string {
	choices := make([]string, len(levels))
	for i, level := range levels {
		choices[i] = string(level)
	}
	return choices
}

func (r *invocation) saveModelOptions(journal *session.Journal, name string, thinking model.Thinking, fast bool) error {
	if journal != nil {
		if err := journal.RecordModelSettings(name, thinking, fast); err != nil {
			return err
		}
	}
	r.thinkingOverride, r.fastOverride = thinking, &fast
	return nil
}

func (r *invocation) setThinking(journal *session.Journal, arg string) {
	name := r.effectiveModel(journal)
	selection, err := r.Models.Lookup(name)
	if err != nil {
		r.fail(exitUsage, err)
		return
	}
	levels := selection.Model.Controls().ThinkingLevels
	if len(levels) == 0 {
		fmt.Fprintln(r.Diagnostics, "pigo:", name, "does not support configurable thinking")
		return
	}
	current, fast := r.modelOptions(journal, name, selection.Model)
	if arg == "" {
		fmt.Fprintln(r.Diagnostics, "Thinking:", current, "· available:", strings.Join(thinkingChoices(levels), ", "))
		return
	}
	level := model.Thinking(arg)
	if !slices.Contains(levels, level) {
		fmt.Fprintln(r.Diagnostics, "pigo: supported thinking levels:", strings.Join(thinkingChoices(levels), ", "))
		return
	}
	if err := r.saveModelOptions(journal, name, level, fast); err != nil {
		r.fail(exitRun, err)
		return
	}
	fmt.Fprintln(r.Diagnostics, "Thinking set to", level)
}

func (r *invocation) setFast(journal *session.Journal, arg string) {
	name := r.effectiveModel(journal)
	selection, err := r.Models.Lookup(name)
	if err != nil {
		r.fail(exitUsage, err)
		return
	}
	if !selection.Model.Controls().FastMode {
		fmt.Fprintln(r.Diagnostics, "pigo:", name, "does not support fast mode")
		return
	}
	thinking, current := r.modelOptions(journal, name, selection.Model)
	fast := !current
	switch arg {
	case "":
	case "on":
		fast = true
	case "off":
		fast = false
	default:
		fmt.Fprintln(r.Diagnostics, "pigo: use /fast on|off")
		return
	}
	if err := r.saveModelOptions(journal, name, thinking, fast); err != nil {
		r.fail(exitRun, err)
		return
	}
	fmt.Fprintln(r.Diagnostics, "Fast mode:", onOff(fast))
}

func onOff(enabled bool) string {
	if enabled {
		return "on"
	}
	return "off"
}

func (r invocation) apiKeyProviders() map[string]string {
	providers := make(map[string]string)
	for _, entry := range r.Models.Catalog() {
		if entry.Protocol != chatgpt.Protocol && !entry.NoAuth {
			provider, _, _ := strings.Cut(entry.Name, "/")
			providers[provider] = entry.Credential
		}
	}
	return providers
}

func (r invocation) logout(provider string) {
	if err := config.DeleteCredential(r.agentDir, provider); err != nil {
		r.fail(exitRun, err)
		return
	}
	r.childModels.revoke(provider)
	fmt.Fprintln(r.Diagnostics, "Saved credential removed for", provider)
}
