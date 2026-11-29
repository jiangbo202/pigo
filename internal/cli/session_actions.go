package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jiangbo202/pigo/internal/session"
)

func (r invocation) nameSession(active **session.Journal, name string) error {
	if name == "" {
		if *active == nil || (*active).Name() == "" {
			fmt.Fprintln(r.Diagnostics, "Session has no name")
		} else {
			fmt.Fprintln(r.Diagnostics, terminalText((*active).Name()))
		}
		return nil
	}
	if *active == nil {
		journal, err := r.createSession()
		if err != nil {
			return err
		}
		*active = journal
	}
	if err := (*active).SetName(name); err != nil {
		return err
	}
	fmt.Fprintln(r.Diagnostics, "Session name saved:", terminalText((*active).Name()))
	return nil
}

func (r invocation) exportConversation(journal *session.Journal, name string) error {
	if journal == nil {
		return errors.New("no active session to export")
	}
	if name == "" {
		name = "pigo-" + journal.Header.ID + ".html"
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(r.workspace.CWD, name)
	}
	var err error
	export := journal.ExportHTML
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jsonl":
		export = journal.Export
	case ".html", ".htm":
	default:
		return errors.New("export path must end in .html or .jsonl")
	}
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = errors.Join(export(file), file.Close())
	if err != nil {
		os.Remove(name)
		return err
	}
	fmt.Fprintln(r.Diagnostics, "Exported", terminalText(name))
	return nil
}

func (a App) addSessionHTML(parent *cobra.Command, agentDir, sessionDir *string) {
	parent.AddCommand(&cobra.Command{
		Use: "export-html ID", Short: "Render a saved conversation as HTML to stdout", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			_, _, store, err := sessionPaths(cwd, a.Env, sessionFlags{agentDir: *agentDir, sessionDir: *sessionDir})
			if err != nil {
				return err
			}
			journal, err := store.Open(args[0])
			if err != nil {
				return err
			}
			defer journal.Close()
			return journal.ExportHTML(cmd.OutOrStdout())
		},
	})
}
