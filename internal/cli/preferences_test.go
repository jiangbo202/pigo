package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
)

func TestFreshPromptUsesSavedProviderWhenBuiltinModelHasNoCredential(t *testing.T) {
	var out, diag bytes.Buffer
	client := modeClient(func(_ context.Context, req model.Request, text func(string) error) (model.Result, error) {
		return textReply(req.ModelID, text)
	})
	app := stage4App(t, client, "", &out, &diag)
	registry, err := app.Models.WithProviders("test", model.Provider{
		ID: "second", Protocol: "test", Credential: "SECOND_KEY", Client: client,
		Models: []model.Metadata{{ID: "other", ContextTokens: 8192, MaxOutputTokens: 500}},
	})
	if err != nil {
		t.Fatal(err)
	}
	app.Models = registry
	app.Env = func(string) string { return "" }
	dir := t.TempDir()
	if err := config.SaveCredential(dir, "second", "saved-fixture-key"); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		extraArgs []string
		exit      int
		want      string
	}{
		{name: "fresh prompt", exit: exitOK, want: "other\n"},
		{name: "explicit unavailable model", extraArgs: []string{"--model", "fake/model"}, exit: exitUsage,
			want: "set FAKE_KEY to use model fake/model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out.Reset()
			diag.Reset()
			args := append([]string{"--agent-dir", dir, "--no-session", "-p", "hello"}, tc.extraArgs...)
			if code := app.Run(t.Context(), args); code != tc.exit || !strings.Contains(out.String()+diag.String(), tc.want) {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, out.String(), diag.String())
			}
		})
	}
}
