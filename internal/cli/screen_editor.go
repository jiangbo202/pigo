package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type externalEditorResult struct {
	text string
	err  error
}

type editorProcess struct {
	*exec.Cmd
	before func(io.Writer)
}

func (p editorProcess) SetStdin(r io.Reader) {
	if p.Stdin == nil {
		p.Stdin = r
	}
}
func (p editorProcess) SetStdout(w io.Writer) {
	if p.Stdout == nil {
		p.Stdout = w
	}
}
func (p editorProcess) SetStderr(w io.Writer) { p.Stderr = w }

func (p editorProcess) Run() error {
	// Bubble Tea releases the alternate screen before calling Run.
	p.before(p.Stdout)
	return p.Cmd.Run()
}

func (m *screen) writePrimaryHistory(output io.Writer, imageMode imagePreviewMode) {
	log := m.log
	log.chunks = slices.Clone(log.chunks)
	log.renderer = nil
	log.imageMode = imageMode
	if m.run.settings.ImagePreview == "color" {
		log.imageMode = colorImagePreview
	}
	for i := range log.chunks {
		if log.chunks[i].image != nil {
			log.chunks[i].rendered = ""
		}
	}
	history := strings.Trim(log.render(max(1, m.width-1), m.color, m.sourceMode, m.hideThinking, false), "\n")
	if history == m.primaryHistory || strings.TrimSpace(ansi.Strip(history)) == "" {
		return
	}
	appendix := history
	if m.primaryHistory != "" {
		if rest, ok := strings.CutPrefix(history, m.primaryHistory+"\n"); ok {
			appendix = rest
		}
	}
	if _, err := fmt.Fprintln(output, appendix); err == nil {
		m.primaryHistory = history
	}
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
	cmd := exec.CommandContext(m.ctx, "sh", "-c", "exec "+command+" \"$1\"", "pigo-editor", path)
	cmd.Dir = m.run.workspace.CWD
	// Give the editor the original terminal files. The TUI's stream wrappers
	// would make os/exec connect it through pipes.
	cmd.Stdin, cmd.Stdout = m.run.Input, m.run.Output
	finish := func(exit error) tea.Msg {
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
	}
	if m.regular {
		return tea.ExecProcess(cmd, finish)
	}
	return tea.Exec(editorProcess{Cmd: cmd, before: func(output io.Writer) {
		m.writePrimaryHistory(output, colorImagePreview)
	}}, finish)
}
