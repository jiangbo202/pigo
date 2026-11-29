package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/session"
	"github.com/spf13/cobra"
)

func (r *invocation) importSession(active **session.Journal, path string) error {
	path = strings.TrimSpace(path)
	if len(path) > 1 && (path[0] == '"' || path[0] == '\'') && path[len(path)-1] == path[0] {
		path = path[1 : len(path)-1]
	}
	if path == "" {
		return errors.New("usage: /import PATH.jsonl")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.workspace.CWD, path)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("import requires a regular JSONL file")
	}
	next, err := r.store.Import(file, r.workspace.CWD)
	if err != nil {
		return err
	}
	r.switchSession(active, next)
	fmt.Fprintln(r.Diagnostics, "Imported session:", next.Header.ID)
	return nil
}

func (a App) addSessionImport(parent *cobra.Command, agentDir, sessionDir *string) {
	parent.AddCommand(&cobra.Command{Use: "import PATH", Short: "Import Pigo or Pi v3 JSONL into a new session", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			_, _, store, err := sessionPaths(cwd, a.Env, sessionFlags{agentDir: *agentDir, sessionDir: *sessionDir})
			if err != nil {
				return err
			}
			run := invocation{App: a, workspace: config.Workspace{CWD: cwd, Root: cwd}, store: store}
			var active *session.Journal
			run.Diagnostics = cmd.OutOrStdout()
			if err := run.importSession(&active, args[0]); err != nil {
				return err
			}
			return active.Close()
		}})
}
