package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/config"
)

func TestArguments(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		code       int
		stdout     string
		diagnostic string
	}{
		{name: "help", args: []string{"--help"}, stdout: "Available Commands:"},
		{name: "short help", args: []string{"-h"}, stdout: "Available Commands:"},
		{name: "legacy help", args: []string{"-help"}, stdout: "Available Commands:"},
		{name: "version", args: []string{"--version"}, stdout: "pigo " + Version},
		{name: "legacy version", args: []string{"-version"}, stdout: "pigo " + Version},
		{name: "unknown", args: []string{"--invalid"}, code: exitUsage, diagnostic: "unknown flag"},
		{name: "missing flag argument", args: []string{"-p"}, code: exitUsage, diagnostic: "flag needs an argument"},
		{name: "no prompt", code: exitUsage, diagnostic: "non-empty -p prompt"},
		{name: "blank prompt", args: []string{"-p", " \t"}, code: exitUsage, diagnostic: "non-empty -p prompt"},
		{name: "overwrite needs write", args: []string{"--allow-overwrite", "-p", "test"}, code: exitUsage, diagnostic: "requires --allow-write"},
		{name: "positional", args: []string{"-p", "test", "extra"}, code: exitUsage, diagnostic: "unexpected argument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := App{Input: strings.NewReader(""), Output: &stdout, Diagnostics: &stderr, DefaultModel: config.DefaultModel}
			if code := app.Run(context.Background(), tc.args); code != tc.code {
				t.Errorf("exit = %d, want %d", code, tc.code)
			}
			checkOutput(t, "stdout", stdout.String(), tc.stdout)
			checkOutput(t, "stderr", stderr.String(), tc.diagnostic)
		})
	}
}

func checkOutput(t *testing.T, stream, got, want string) {
	t.Helper()
	if (want == "" && got != "") || (want != "" && !strings.Contains(got, want)) {
		t.Errorf("%s = %q, want %q", stream, got, want)
	}
}
