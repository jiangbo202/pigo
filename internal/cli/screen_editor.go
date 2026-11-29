package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
)

type externalEditorResult struct {
	text string
	err  error
}

func (m *screen) externalEditor() tea.Cmd {
	if m.cancel != nil {
		m.copyStatus = "Finish or cancel the running task before opening an editor"
		return nil
	}
	command := strings.TrimSpace(m.run.Env("VISUAL"))
	if command == "" {
		command = strings.TrimSpace(m.run.Env("EDITOR"))
	}
	if command == "" {
		m.copyStatus = "Set VISUAL or EDITOR, for example EDITOR='code --wait'"
		return nil
	}
	dir, err := os.MkdirTemp("", "pigo-editor-")
	if err != nil {
		m.copyStatus = err.Error()
		return nil
	}
	path := filepath.Join(dir, "prompt.md")
	content := m.editor.Value()
	if strings.TrimSpace(content) == "/editor" {
		content = ""
	}
	if err = os.WriteFile(path, []byte(content), 0600); err != nil {
		os.RemoveAll(dir)
		m.copyStatus = err.Error()
		return nil
	}
	// The editor command comes from the user's process environment. Pass the
	// draft path as a positional argument so spaces and Unicode remain intact.
	cmd := exec.Command("sh", "-c", "exec "+command+" \"$1\"", "pigo-editor", path)
	cmd.Dir = m.run.workspace.CWD
	return tea.ExecProcess(cmd, func(exit error) tea.Msg {
		defer os.RemoveAll(dir)
		if exit != nil {
			return externalEditorResult{err: fmt.Errorf("external editor exited: %w", exit)}
		}
		file, err := os.Open(path)
		if err != nil {
			return externalEditorResult{err: err}
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, inputLimit+1))
		if err == nil && (len(data) > inputLimit || !utf8.Valid(data)) {
			err = errors.New("editor result must be UTF-8 and at most 1 MiB")
		}
		return externalEditorResult{text: strings.TrimSuffix(strings.TrimPrefix(string(data), "\ufeff"), "\n"), err: err}
	})
}
