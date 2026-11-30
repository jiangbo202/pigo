package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsPrecedence(t *testing.T) {
	user, root := t.TempDir(), t.TempDir()
	cwd := filepath.Join(root, "sub")
	for _, path := range []string{cwd, filepath.Join(root, ".git"), filepath.Join(root, ".pigo")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	userFile := filepath.Join(user, "settings.json")
	projectFile := filepath.Join(root, ".pigo", "settings.json")
	writeInstruction(t, userFile, `{"model":"user/model","stream":true,"limits":{"turns":6,"toolCalls":12},"permissions":{"write":true,"bash":false},"appendInstructions":["abc"]}`, 0600)
	writeInstruction(t, projectFile, `{"model":"project/model","stream":false,"limits":{"turns":3},"permissions":{"bash":true,"write":false},"appendInstructions":[],"unknownKey":true}`, 0600)
	w, err := FindWorkspace(cwd)
	if err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == ModelEnv {
			return "env/model"
		}
		return ""
	}
	before, warnings, err := LoadSettings(user, w, env, "default/model")
	if err != nil || before.Model != "env/model" || !before.Stream || before.MaxTurns != 6 || len(warnings) != 1 {
		t.Fatalf("untrusted: %+v, warnings %v, err %v", before, warnings, err)
	}
	if err := w.SetTrust(user, true); err != nil {
		t.Fatal(err)
	}
	after, warnings, err := LoadSettings(user, w, env, "default/model")
	if err != nil || after.Stream || after.MaxTurns != 3 || after.MaxToolCalls != 12 ||
		!after.Write || after.Bash || after.AppendInstructions == nil || len(after.AppendInstructions) != 0 ||
		after.Sources["model"] != ModelEnv || !strings.HasSuffix(after.Sources["limits.turns"], ".pigo/settings.json") || len(warnings) != 2 {
		t.Fatalf("trusted: %+v, warnings %v, err %v", after, warnings, err)
	}
	writeInstruction(t, projectFile, `{"limits":{"turns":null}}`, 0600)
	if _, _, err := LoadSettings(user, w, env, "default/model"); err == nil || !strings.Contains(err.Error(), "limits.turns") {
		t.Fatalf("null accepted: %v", err)
	}
}

func TestCatalogEndpoints(t *testing.T) {
	user := t.TempDir()
	path := filepath.Join(user, "models.json")
	for _, test := range []struct {
		url     string
		allowed bool
	}{
		{"https://example.invalid/chat/completions", true},
		{"http://127.0.0.1:123/v1/messages", true},
		{"http://example.invalid/v1/messages", false},
		{"https://secret@example.invalid/api", false},
	} {
		data := `{"providers":[{"id":"local","protocol":"anthropic-messages","endpoint":"ENDPOINT","credentialEnv":"LOCAL_KEY","models":[{"id":"example","contextTokens":1024,"maxOutputTokens":100,"tools":true}]}]}`
		writeInstruction(t, path, strings.ReplaceAll(data, "ENDPOINT", test.url), 0600)
		entries, _, err := LoadCatalog(user)
		if (err == nil) != test.allowed || test.allowed && len(entries) != 1 {
			t.Fatalf("%s: %+v, %v", test.url, entries, err)
		}
	}
}

func TestPreferenceValidationAndPreservingOtherSettings(t *testing.T) {
	dir := t.TempDir()
	if err := SaveDefaultModel(dir, "fake", "model"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"imagePreview", "invalid"}, {"imageWidth", 0}, {"wheelLines", 21}, {"editorPadding", -1}, {"autocompleteItems", 21}, {"permissions.bash", true},
	} {
		if err := SavePreference(dir, tc.key, tc.value); err == nil {
			t.Fatalf("accepted invalid %s", tc.key)
		}
	}
	if err := SavePreference(dir, "imageWidth", 120); err != nil {
		t.Fatal(err)
	}
	data, err := configFile(dir, "settings.json")
	if err != nil || !strings.Contains(data, "defaultProvider") || !strings.Contains(data, "120") {
		t.Fatalf("settings lost: %s %v", data, err)
	}
}
