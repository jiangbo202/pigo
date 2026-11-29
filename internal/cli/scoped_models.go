package cli

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
	"github.com/jiangbo202/pigo/internal/session"
)

func (m *screen) openScopedModelPicker() tea.Cmd {
	var models []string
	for _, entry := range m.run.Models.Catalog() {
		models = append(models, entry.Name)
	}
	cmd := m.openPicker("/scoped-models", models, m.model)
	m.preferences.scoped = slices.Clone(m.run.settings.EnabledModels)
	return cmd
}

func (m *screen) saveScopedModels(names []string) tea.Cmd {
	names = append([]string{}, names...)
	return m.changePreference(func(r *invocation, _ *session.Journal) {
		if err := config.SaveEnabledModels(r.agentDir, names); err != nil {
			r.fail(exitRun, err)
			return
		}
		r.settings.EnabledModels = names
		fmt.Fprintln(r.Diagnostics, "Saved models for Ctrl+P")
	})
}

func (m *screen) cycleModel() tea.Cmd {
	keys, err := config.LoadCredentials(m.run.agentDir)
	if err != nil {
		m.preferenceNotice(err.Error())
		return nil
	}
	catalog := m.run.settings.EnabledModels
	if len(catalog) == 0 {
		for _, entry := range m.run.Models.Catalog() {
			catalog = append(catalog, entry.Name)
		}
	}
	var usable []string
	for _, name := range catalog {
		provider, _, _ := strings.Cut(name, "/")
		selection, err := m.run.Models.Lookup(name)
		if err == nil && (selection.NoAuth || selection.Protocol == chatgpt.Protocol ||
			keys[provider] != "" || strings.TrimSpace(m.run.Env(selection.Credential)) != "") {
			usable = append(usable, name)
		}
	}
	if len(usable) == 0 {
		m.copyStatus = "No available models in the rotation"
		return nil
	}
	name := usable[(slices.Index(usable, m.model)+1)%len(usable)]
	if name == m.model {
		m.copyStatus = "Only one model is available in the rotation"
		return nil
	}
	return m.changePreference(func(r *invocation, journal *session.Journal) { r.selectModel(journal, name, false) })
}
