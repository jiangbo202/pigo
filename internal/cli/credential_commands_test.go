package cli

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jiangbo202/pigo/internal/config"
)

func TestCredentialCommandCacheAndRetry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	r := invocation{App: App{credentialCommands: &credentialCommands{}, Env: func(string) string { return "" }}}
	ref := `!printf x >> calls; test -f available && printf ' fixture-key\n'`
	if err := config.SaveCredential(dir, "fixture", ref); err != nil {
		t.Fatal(err)
	}
	keys, err := config.LoadCredentials(dir)
	if err != nil || keys["fixture"] != ref {
		t.Fatalf("credential command was not preserved: %v", err)
	}
	if _, err := r.resolveAPIKey(t.Context(), ref, "KEY"); !errors.Is(err, errCredentialCommand) {
		t.Fatalf("expected an unresolved credential, got %v", err)
	}
	if !r.credentialCommands.failed(ref) {
		t.Fatal("the failed command was not recorded")
	}
	if err := os.WriteFile(filepath.Join(dir, "available"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.resolveAPIKey(t.Context(), ref, "KEY"); !errors.Is(err, errCredentialCommand) {
		t.Fatalf("expected cached failure, got %v", err)
	}
	r.credentialCommands.reset(ref)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			key, err := r.resolveAPIKey(t.Context(), ref, "KEY")
			if key != "fixture-key" || err != nil {
				t.Errorf("could not resolve fixture key: %v", err)
			}
		})
	}
	wg.Wait()
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || string(calls) != "xx" {
		t.Fatalf("wanted two executions, got %q, %v", calls, err)
	}
}

func TestCredentialCommandFailureCanUseEnvironment(t *testing.T) {
	r := invocation{App: App{credentialCommands: &credentialCommands{}, Env: func(string) string { return "env-fixture-key" }}}
	for _, ref := range []string{`!printf 'stderr-must-stay-private' >&2; exit 1`, `!printf 'invalid key\n'`, `!true`} {
		key, err := r.resolveAPIKey(t.Context(), ref, "KEY")
		if key != "env-fixture-key" || err != nil || !r.credentialCommands.failed(ref) {
			t.Errorf("expected environment key after command failure, got %v", err)
		}
	}
}
