package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jiangbo202/pigo/internal/model/chatgpt"
)

func TestChatGPTAuthSharesPrivateStoreWithAPIKeys(t *testing.T) {
	dir := t.TempDir()
	if err := SaveCredential(dir, "openai", "fixture-key"); err != nil {
		t.Fatal(err)
	}
	host, err := ChatGPTHost(dir)
	if err != nil || host == "" {
		t.Fatalf("cannot create host ID: %v", err)
	}
	if err := UpdateChatGPTAuth(dir, func(auth *ChatGPTAuth) (bool, error) {
		auth.Active = "fixture"
		auth.Accounts[auth.Active] = chatgpt.Account{ClientID: auth.Active, Subject: "fixture-subject",
			Tokens: chatgpt.Tokens{Access: "fixture-access", Refresh: "fixture-refresh"}}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	state, err := LoadChatGPTAuth(dir)
	if err != nil || state.Host != host || state.Accounts[state.Active].Refresh != "fixture-refresh" {
		t.Fatalf("ChatGPT login was not preserved: %v", err)
	}
	keys, err := LoadCredentials(dir)
	if err != nil || len(keys) != 1 || keys["openai"] != "fixture-key" {
		t.Fatalf("API key lookup changed: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, authFile))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("auth file is not private: %v", err)
	}
}
