package cli

import (
	"bytes"
	"context"
	"github.com/charmbracelet/x/ansi"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
)

func TestSettingsPickerPersistsAndAppliesPreferences(t *testing.T) {
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	app := stage4App(t, nil, "", &out, &diag)
	dir := t.TempDir()
	workspace, err := config.FindWorkspace(".")
	if err != nil {
		t.Fatal(err)
	}
	settings, _, err := config.LoadSettings(dir, workspace, app.Env, app.DefaultModel)
	if err != nil {
		t.Fatal(err)
	}
	settings.Bash = true
	settings.Sources["permissions.bash"] = "--allow-bash"
	m := newScreen(context.Background(), invocation{App: app, agentDir: dir, workspace: workspace, settings: settings}, nil, resources.Theme{})
	m.resize(100, 30)
	if _, handled := m.openPreference("/settings"); !handled {
		t.Fatal("settings command not handled")
	}
	for _, width := range []int{40, 80, 132} {
		m.resize(width, 30)
		view := ansi.Strip(m.View())
		if !strings.Contains(view, "Settings") || !strings.Contains(view, "Image preview") {
			t.Fatal("English settings missing")
		}
		for _, line := range strings.Split(view, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatalf("settings row exceeds width %d: %q", width, line)
			}
		}
	}
	m.resize(100, 30)
	change := func(key, value string) {
		t.Helper()
		m.preferences.input.SetValue("")
		m.preferences.selected = 0
		for i, label := range m.preferences.items {
			if m.preferences.values[label] == key {
				m.preferences.selected = i
				break
			}
		}
		m.preferenceKey(tea.KeyMsg{Type: tea.KeyEnter})
		if m.preferences.command != "/settings/"+key {
			t.Fatalf("setting not opened: %s", key)
		}
		m.preferences.selected = 0
		for i, label := range m.preferences.items {
			if label == value {
				m.preferences.selected = i
				break
			}
		}
		m.preferenceKey(tea.KeyMsg{Type: tea.KeyEnter})
		if m.preferences.command != "/settings" {
			t.Fatalf("save failed: %s", m.copyStatus)
		}
	}
	change("imagePreview", "off")
	change("imageWidth", "120")
	change("hideThinkingBlock", "true")
	change("autoCompact", "false")
	change("wheelLines", "5")
	change("scrollbar", "true")
	change("editorPadding", "2")
	change("outputPadding", "2")
	change("autocompleteItems", "10")
	if !m.log.previewOff || m.log.previewWidth != 120 || !m.hideThinking || m.run.settings.AutoCompact ||
		m.pager.MouseWheelDelta != 5 || m.pager.Width != 95 || !m.run.settings.Bash {
		t.Fatal("settings did not apply or CLI permission was lost")
	}
	restored, _, err := config.LoadSettings(dir, workspace, app.Env, app.DefaultModel)
	if err != nil || restored.ImagePreview != "off" || restored.ImageWidth != 120 || !restored.Scrollbar ||
		restored.EditorPadding != 2 || restored.OutputPadding != 2 || restored.AutocompleteItems != 10 || restored.AutoCompact {
		t.Fatalf("restart settings incorrect: %+v %v", restored, err)
	}
	m.preferences = nil
	m.updateSlashCompletion("/sett")
	if len(m.completion.matches) != 1 {
		t.Fatal("settings completion missing")
	}
	m.openSettings()
	for _, label := range m.preferences.items {
		if strings.Contains(label, "Default thinking") {
			t.Fatal("unsupported reasoning setting displayed")
		}
	}
}

func TestThinkingDefaultRespectsSessionAndCLI(t *testing.T) {
	metadata := model.Metadata{Capabilities: &model.Capabilities{ThinkingLevels: []model.Thinking{"off", "high"}}}
	run := invocation{settings: config.Settings{ModelThinkingLevels: map[string]string{"fake/model": "high"}}}
	level, _ := run.modelOptions(nil, "fake/model", metadata)
	if level != "high" {
		t.Fatal("per-model default missing")
	}
	run.thinkingOverride = "off"
	level, _ = run.modelOptions(nil, "fake/model", metadata)
	if level != "off" {
		t.Fatal("CLI thinking override lost")
	}
}

func TestSettingsDefaultUsesConfiguredProviders(t *testing.T) {
	for _, saved := range []bool{false, true} {
		t.Run(strconv.FormatBool(saved), func(t *testing.T) {
			registry, err := model.NewRegistry(
				model.Provider{ID: "openai", Protocol: "test", Credential: "OPENAI_API_KEY", Client: modeClient(nil), Models: []model.Metadata{{ID: "gpt-4.1-mini", ContextTokens: 8192, MaxOutputTokens: 500}}},
				model.Provider{ID: "deepseek", Protocol: "test", Credential: "DEEPSEEK_API_KEY", Client: modeClient(nil), Models: []model.Metadata{{ID: "deepseek-flash", ContextTokens: 8192, MaxOutputTokens: 500}}},
			)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			env := func(key string) string {
				if !saved && key == "DEEPSEEK_API_KEY" {
					return "test-credential"
				}
				return ""
			}
			if saved {
				if err := config.SaveCredential(dir, "deepseek", "!false"); err != nil {
					t.Fatal(err)
				}
			}
			run := invocation{App: App{Models: registry, Env: env}, agentDir: dir, settings: config.Settings{Model: "openai/gpt-4.1-mini", Sources: map[string]string{}}}
			m := &screen{run: run}
			var item screenSetting
			for _, setting := range m.settingsItems() {
				if setting.key == "defaultModel" {
					item = setting
				}
			}
			if item.value != "deepseek/deepseek-flash" || len(item.choices) != 1 || item.choices[0] != item.value {
				t.Fatalf("default does not reflect configured providers: %+v", item)
			}
			m.openSettings()
			found := false
			for _, label := range m.preferences.items {
				if m.preferences.values[label] == "defaultModel" {
					found = strings.Contains(label, "deepseek/deepseek-flash") && !strings.Contains(label, "Built-in")
				}
			}
			if !found {
				t.Fatal("effective default or automatic source missing")
			}
		})
	}
}

func TestPendingSteeringQueuePreservesDeliveryWhileViewed(t *testing.T) {
	queue := &messageQueue{}
	id, err := queue.add("steering", "pending")
	if err != nil {
		t.Fatal(err)
	}
	m := &screen{pending: queue}
	m.openQueue()
	if queue.count("steering") != 1 || len(m.followUps) != 0 {
		t.Fatal("opening queue changed steering delivery")
	}
	queue.take("steering", true)
	if _, err := queue.change(id, "edited", false); err == nil {
		t.Fatal("edited an already delivered message")
	}
}
