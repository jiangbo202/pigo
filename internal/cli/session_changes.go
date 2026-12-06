package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/session"
	"github.com/jiangbo202/pigo/internal/tools"
)

func (a App) addChangeCommands(group *cobra.Command, agentDir, sessionDir *string, exit *int) {
	open := func(id string) (config.Workspace, *session.Journal, error) {
		cwd, err := os.Getwd()
		if err != nil {
			return config.Workspace{}, nil, err
		}
		workspace, _, store, err := sessionPaths(cwd, a.Env, sessionFlags{agentDir: *agentDir, sessionDir: *sessionDir})
		if err != nil {
			return config.Workspace{}, nil, err
		}
		journal, err := store.Open(id)
		return workspace, journal, err
	}
	changes := &cobra.Command{Use: "changes SESSION_ID [CHANGE_ID]", Short: "List recorded file changes or show one diff", Args: cobra.RangeArgs(1, 2)}
	changes.RunE = func(cmd *cobra.Command, args []string) error {
		_, journal, err := open(args[0])
		if err == nil {
			defer journal.Close()
			err = printChanges(cmd.OutOrStdout(), journal, args[1:])
		}
		if err != nil {
			*exit = a.fail(exitRun, err)
		}
		return nil
	}
	undo := &cobra.Command{Use: "undo SESSION_ID CHANGE_ID", Short: "Restore one recorded file change if the file still matches", Args: cobra.ExactArgs(2)}
	apply := undo.Flags().Bool("apply", false, "confirm the workspace change")
	undo.RunE = func(cmd *cobra.Command, args []string) error {
		if !*apply {
			*exit = a.fail(exitUsage, fmt.Errorf("review the diff with pigo session changes %s %s, then pass --apply to undo", args[0], args[1]))
			return nil
		}
		workspace, journal, err := open(args[0])
		if err == nil {
			defer journal.Close()
			err = undoChange(cmd.Context(), cmd.OutOrStdout(), workspace, journal, args[1])
		}
		if err != nil {
			*exit = a.fail(exitRun, err)
		}
		return nil
	}
	group.AddCommand(changes, undo)
}

func printChanges(output io.Writer, journal *session.Journal, args []string) error {
	if journal == nil {
		return fmt.Errorf("no active session")
	}
	if len(args) > 1 {
		return fmt.Errorf("provide a single change ID, or omit it to list changes")
	}
	if len(args) == 1 {
		change, err := journal.Change(args[0])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(output, "%s\t%s\t%s\t%s\n%s\n", change.ID, change.Status, change.RunID, terminalText(change.Workspace), terminalText(change.File.Preview()))
		return err
	}
	changes, err := journal.Changes()
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		_, err := fmt.Fprintln(output, "No recorded file changes.")
		return err
	}
	for _, change := range changes {
		if _, err := fmt.Fprintf(output, "%s\t%s\t%s\t%s\t%s\n", change.ID, change.Status, change.At.Local().Format(time.RFC3339), change.RunID, terminalText(change.File.Path)); err != nil {
			return err
		}
	}
	return nil
}

func undoChange(ctx context.Context, output io.Writer, workspace config.Workspace, journal *session.Journal, id string) error {
	if journal == nil {
		return fmt.Errorf("no active session")
	}
	change, err := journal.Change(id)
	if err != nil {
		return err
	}
	if workspace.CWD != change.Workspace {
		return fmt.Errorf("run undo in the original working directory %q", change.Workspace)
	}
	if change.Status == "undone" {
		_, err := fmt.Fprintln(output, "Change already undone.")
		return err
	}
	if change.Status != "applied" && change.Status != "unknown" {
		return fmt.Errorf("change was not applied (status %s)", change.Status)
	}
	restored, err := tools.UndoFileChange(ctx, workspace.CWD, change.File)
	if err != nil {
		return err
	}
	if err := journal.MarkChangeUndone(id); err != nil {
		return fmt.Errorf("file is in its earlier state, but undo status could not be recorded: %w", err)
	}
	if restored {
		_, err = fmt.Fprintln(output, "Undone:", terminalText(change.File.Path))
	} else {
		_, err = fmt.Fprintln(output, "File already matches its earlier state:", terminalText(change.File.Path))
	}
	return err
}
