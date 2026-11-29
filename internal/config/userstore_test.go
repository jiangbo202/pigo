package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestUserStorePreservesIndependentProvidersAndFields(t *testing.T) {
	dir := t.TempDir()
	var writes sync.WaitGroup
	for _, provider := range []string{"deepseek", "openai"} {
		writes.Go(func() {
			if err := SaveCredential(dir, provider, provider+"-fixture"); err != nil {
				t.Error(err)
			}
		})
	}
	writes.Wait()
	if err := DeleteCredential(dir, "deepseek"); err != nil {
		t.Fatal(err)
	}
	keys, err := LoadCredentials(dir)
	if err != nil || len(keys) != 1 || keys["openai"] != "openai-fixture" {
		t.Fatal("credential update lost an independent entry")
	}
	stat, err := os.Stat(filepath.Join(dir, "auth.json"))
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("expected a private credential file")
	}
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"stream": true, "model": "legacy/old"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveDefaultModel(dir, "openai", "team/new"); err != nil {
		t.Fatal(err)
	}
	w := Workspace{CWD: dir, Root: dir}
	settings, _, err := LoadSettings(dir, w, func(string) string { return "" }, "built/in")
	if err != nil || !settings.Stream || settings.Model != "openai/team/new" {
		t.Fatalf("settings=%+v error=%v", settings, err)
	}
}
