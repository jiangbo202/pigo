package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/pflag"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/session"
)

type sessionFlags struct {
	agentDir, sessionDir, resume, branch, history, export, delete, appendSystem string
	recent, list, ephemeral, compact, trust, untrust, otherWorkspace            bool
}

func (s *sessionFlags) register(f *pflag.FlagSet) {
	f.StringVar(&s.resume, "resume", "", "resume a session by ID")
	f.StringVar(&s.branch, "branch", "", "select a completed run from --history, or root")
	f.StringVar(&s.history, "history", "", "list the branch checkpoints of a session")
	f.StringVar(&s.export, "export-session", "", "export the session as JSONL to stdout")
	f.StringVar(&s.delete, "delete-session", "", "delete a session by ID")
	f.StringVar(&s.appendSystem, "append-system", "", "append instructions for this invocation")
	f.BoolVar(&s.recent, "continue", false, "resume the most recent session in this directory")
	f.BoolVar(&s.list, "list-sessions", false, "list sessions and their working directories")
	f.BoolVar(&s.ephemeral, "no-session", false, "run without writing a session")
	f.BoolVar(&s.compact, "compact", false, "summarize older history in a resumed session")
	f.BoolVar(&s.trust, "trust-workspace", false, "trust this workspace's AGENTS.md files")
	f.BoolVar(&s.untrust, "untrust-workspace", false, "revoke this workspace's trust")
	f.BoolVar(&s.otherWorkspace, "allow-other-workspace", false, "confirm resuming from a different working directory")
}

func (s sessionFlags) admin() int {
	n := 0
	for _, set := range []bool{s.list, s.history != "", s.export != "", s.delete != "", s.trust, s.untrust} {
		if set {
			n++
		}
	}
	return n
}

func (s sessionFlags) validate(prompt string) error {
	resuming := s.resume != "" || s.recent
	switch {
	case s.admin() > 1:
		return errors.New("select one session or workspace management action")
	case s.admin() == 1 && (prompt != "" || resuming || s.ephemeral || s.branch != "" || s.compact):
		return errors.New("run session or workspace management commands separately")
	case s.resume != "" && s.recent:
		return errors.New("choose either --resume or --continue")
	case s.ephemeral && resuming:
		return errors.New("--no-session cannot resume a session")
	case (s.branch != "" || s.compact || s.otherWorkspace) && !resuming:
		return errors.New("--branch, --compact and --allow-other-workspace require --resume or --continue")
	case prompt == "" && s.admin() == 0 && s.branch == "" && !s.compact:
		return errors.New("a non-empty -p prompt is required; use --help for usage")
	default:
		return nil
	}
}

func (a App) sessionAdmin(s sessionFlags, agentDir string, store session.Store, w config.Workspace) error {
	switch {
	case s.trust || s.untrust:
		if err := w.SetTrust(agentDir, s.trust); err != nil {
			return err
		}
		status := "trusted"
		if s.untrust {
			status = "untrusted"
		}
		_, err := fmt.Fprintf(a.Output, "%s %q\n", status, w.Root)
		return err
	case s.list:
		items, err := a.list(store, "")
		if err != nil {
			return err
		}
		for _, item := range items {
			line := fmt.Sprintf("%s %s %q", item.Header.ID, item.Updated.Format(time.RFC3339), item.Header.Workspace)
			if item.Name != "" {
				line += fmt.Sprintf(" %q", item.Name)
			}
			if _, err := fmt.Fprintln(a.Output, line); err != nil {
				return err
			}
		}
		return nil
	case s.delete != "":
		return store.Delete(s.delete)
	}
	id := s.history
	if s.export != "" {
		id = s.export
	}
	j, err := store.Open(id)
	if err != nil {
		return err
	}
	defer j.Close()
	a.notices(j.Notices)
	if s.export != "" {
		fmt.Fprintln(a.Diagnostics, "pigo: export can contain project code, model messages and tool output")
		return j.Export(a.Output)
	}
	return j.History(a.Output)
}

func (a App) list(store session.Store, workspace string) ([]session.Item, error) {
	items, notices, err := store.List(workspace)
	a.notices(notices)
	return items, err
}

func (a App) notices(messages []string) {
	for _, message := range messages {
		fmt.Fprintln(a.Diagnostics, "pigo:", terminalText(message))
	}
}

func (a App) latestSessionID(store session.Store, workspace string) (string, error) {
	items, err := a.list(store, workspace)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", errors.New("no previous session in this working directory")
	}
	return items[0].Header.ID, nil
}

func (a App) openSession(flags sessionFlags, workspace string, store session.Store) (*session.Journal, error) {
	if flags.ephemeral {
		return session.NewMemory(workspace), nil
	}
	id := flags.resume
	if flags.recent {
		var err error
		id, err = a.latestSessionID(store, workspace)
		if err != nil {
			return nil, err
		}
	}
	if id == "" {
		return nil, nil
	}
	j, err := store.Open(id)
	if err != nil {
		return nil, err
	}
	if j.Header.Workspace != workspace && !flags.otherWorkspace {
		j.Close()
		return nil, fmt.Errorf("session was created in %q; current directory is %q; confirm with --allow-other-workspace", j.Header.Workspace, workspace)
	}
	a.notices(j.Notices)
	notices, err := j.Recover()
	a.notices(notices)
	if err == nil && flags.branch != "" {
		err = j.Branch(flags.branch)
	}
	if err != nil {
		j.Close()
		return nil, err
	}
	return j, nil
}

func sessionPaths(cwd string, env func(string) string, flags sessionFlags) (config.Workspace, string, session.Store, error) {
	agentDir, err := config.AgentDir(cwd, flags.agentDir, env(config.AgentDirEnv))
	if err != nil {
		return config.Workspace{}, "", session.Store{}, err
	}
	workspace, err := config.FindWorkspace(cwd)
	store := session.Store{Dir: filepath.Join(agentDir, "sessions")}
	if flags.sessionDir != "" {
		path := flags.sessionDir
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		store = session.Store{Dir: path, Flat: true}
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
			return workspace, agentDir, store, fmt.Errorf("session directory %q is not a directory", path)
		}
	}
	return workspace, agentDir, store, err
}
