package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
)

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func (a App) addDoctor(root *cobra.Command, agentDir, sessionDir *string, exit *int) {
	cmd := &cobra.Command{Use: "doctor", Short: "Check configuration, model credentials, sessions, and extensions locally", Args: cobra.NoArgs}
	jsonOutput := cmd.Flags().Bool("json", false, "write a shareable JSON report")
	probeExtensions := cmd.Flags().Bool("probe-extensions", false, "handshake with approved active executable extensions")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		checks := a.doctorChecks(cmd.Context(), *agentDir, *sessionDir, *probeExtensions)
		var err error
		if *jsonOutput {
			err = json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
				Version string        `json:"pigo_version"`
				Checks  []doctorCheck `json:"checks"`
			}{Version, checks})
		} else {
			for _, check := range checks {
				if _, err = fmt.Fprintf(cmd.OutOrStdout(), "[%s] %s · %s\n", check.Status, check.Name, terminalText(check.Detail)); err != nil {
					break
				}
			}
		}
		if err != nil {
			*exit = a.fail(exitRun, err)
		}
		for _, check := range checks {
			if check.Status == "error" {
				*exit = exitRun
			}
		}
		return nil
	}
	root.AddCommand(cmd)
}

func (a App) doctorChecks(ctx context.Context, agentDir, sessionDir string, probeExtensions bool) []doctorCheck {
	cwd, err := os.Getwd()
	if err != nil {
		return []doctorCheck{{"workspace", "error", "Cannot access the current working directory"}}
	}
	workspace, agentDir, store, err := sessionPaths(cwd, a.Env, sessionFlags{agentDir: agentDir, sessionDir: sessionDir})
	if err != nil {
		return []doctorCheck{{"workspace", "error", "Cannot resolve the workspace and profile paths"}}
	}
	checks := []doctorCheck{doctorDir("profile", agentDir), doctorDir("sessions", store.Dir)}
	trusted, err := workspace.Trusted(agentDir)
	if err != nil {
		checks = append(checks, doctorCheck{"workspace trust", "error", "Cannot read the workspace trust record"})
	} else {
		checks = append(checks, doctorCheck{"workspace trust", "ok", fmt.Sprintf("Trusted project: %t", trusted)})
	}
	// The shareable report uses fixed explanations for errors. Provider config
	// errors and local paths can contain credentials or private project names.
	r := invocation{App: a, workspace: workspace, agentDir: agentDir}
	r.Diagnostics = io.Discard
	settings, err := r.loadSettings(agentDir, workspace)
	if err != nil {
		checks = append(checks, doctorCheck{"configuration", "error", "Cannot load settings; inspect pigo config show locally"})
	} else {
		r.settings = settings
		checks = append(checks, doctorCheck{"configuration", "ok", "Settings loaded; run pigo config show for their sources"})
		checks = append(checks, r.doctorModel())
	}
	if err := r.discoverResources(); err != nil {
		return append(checks, doctorCheck{"extensions", "error", "Cannot load the package catalog; inspect pigo resource list locally"})
	}
	if len(r.resources.Warnings) > 0 {
		checks = append(checks, doctorCheck{"extensions", "warn", fmt.Sprintf("%d package warnings; inspect pigo resource list locally", len(r.resources.Warnings))})
	}
	for _, pkg := range r.resources.Packages {
		checks = append(checks, doctorCheck{"extension package", "ok", diagnosticModel(pkg.ID+"/"+pkg.Version, nil) + " active (" + pkg.Scope + ")"})
	}
	if len(r.resources.Packages) == 0 && len(r.resources.Warnings) == 0 {
		checks = append(checks, doctorCheck{"extensions", "ok", "No active packages"})
	}
	if probeExtensions {
		for _, item := range r.resources.Items {
			if !item.AutoStart {
				continue
			}
			name := diagnosticModel(item.Name, nil)
			probe := probeExtension(ctx, item, "", true, false)
			if probe.err != nil {
				checks = append(checks, doctorCheck{"extension handshake", "error", name + " failed; inspect package status and debug logs locally"})
			} else if probe.extension.ID != "" {
				checks = append(checks, doctorCheck{"extension handshake", "ok", name + " responded"})
			}
		}
	}
	return checks
}

func doctorDir(label, path string) doctorCheck {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return doctorCheck{label, "info", "Directory has not been created yet"}
	}
	if err != nil || !info.IsDir() {
		return doctorCheck{label, "error", "Expected an accessible directory"}
	}
	return doctorCheck{label, "ok", "Directory is present"}
}

func (r *invocation) doctorModel() doctorCheck {
	if err := r.loadCatalog(); err != nil {
		return doctorCheck{"model", "error", "Cannot load the model catalog; inspect pigo model list locally"}
	}
	name, _ := r.configuredModel()
	selected, err := r.Models.Lookup(name)
	if err != nil {
		return doctorCheck{"model", "error", "Configured model is unavailable; use pigo model list and /model"}
	}
	provider, _, _ := strings.Cut(name, "/")
	keys, err := config.LoadCredentials(r.agentDir)
	if err != nil {
		return doctorCheck{"model", "error", "Cannot read the saved credentials"}
	}
	source := "credentials configured"
	switch {
	case selected.NoAuth:
		source = "no authentication required"
	case provider == chatgpt.Provider:
		source = "ChatGPT account selected"
	case strings.TrimSpace(r.Env(selected.Credential)) != "":
		source = "credential environment variable present"
	case strings.HasPrefix(strings.TrimSpace(keys[provider]), "!"):
		source = "stored credential command configured"
	case keys[provider] == "":
		return doctorCheck{"model", "warn", "Missing credentials for the selected model; use /login"}
	}
	return doctorCheck{"model", "ok", diagnosticModel(name, r.runSecrets("", selected.Credential, keys)) + " · " + source + " (offline check)"}
}
