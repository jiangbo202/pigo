package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
)

type BashMetadata struct {
	Model, ModelID, Provider, ReasoningLevel, SessionID, SessionFile string
}

type bashMetadataKey struct{}

func WithBashMetadata(ctx context.Context, metadata BashMetadata) context.Context {
	return context.WithValue(ctx, bashMetadataKey{}, metadata)
}

func (r *Registry) prepareBash(_ context.Context, args arguments) (Action, error) {
	command := args.text("command")
	if strings.TrimSpace(command) == "" {
		return Action{}, errors.New("command must be non-empty")
	}
	dir := args.text("cwd")
	if dir == "" {
		dir = "."
	}
	dir, ok := workspacePath(dir)
	if !ok {
		return Action{}, errors.New("use a clean workspace-relative working directory")
	}
	expected, err := r.root.Stat(dir)
	if err != nil {
		return Action{}, err
	}
	if !expected.IsDir() {
		return Action{}, errors.New("cwd must be a directory")
	}
	timeout := time.Duration(args.integer("timeout_seconds", 30)) * time.Second
	limit := args.integer("output_limit", 16<<10)
	return Action{
		Preview: fmt.Sprintf("bash in %q (timeout %s, output limit %d bytes)\n%s", dir, timeout, limit, command),
		Apply: func(ctx context.Context) model.Outcome {
			path, err := filepath.EvalSymlinks(filepath.Join(r.root.Name(), dir))
			if err != nil {
				return outcome(model.ToolFailed, err.Error())
			}
			info, err := os.Stat(path)
			if err != nil || !os.SameFile(expected, info) {
				return outcome(model.ToolFailed, "working directory changed after preview")
			}
			return runBash(ctx, path, command, timeout, limit, nil, r.policy.Isolation)
		},
	}, nil
}

func RunDirect(ctx context.Context, dir, command string, output io.Writer) model.Outcome {
	return runBash(ctx, dir, command, 60*time.Second, 16<<10, output, nil)
}

func (s *ShellIsolation) RunDirect(ctx context.Context, dir, command string, output io.Writer) model.Outcome {
	return runBash(ctx, dir, command, 60*time.Second, 16<<10, output, s)
}

func runBash(ctx context.Context, dir, command string, timeout time.Duration, limit int, live io.Writer, isolation *ShellIsolation) model.Outcome {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if isolation != nil {
		cmd, err := isolation.command(ctx, dir, command)
		if err != nil {
			return outcome(model.ToolFailed, err.Error())
		}
		return runShellProcess(ctx, cmd, limit, live)
	}
	home, err := os.MkdirTemp("", "pigo-bash-")
	if err != nil {
		return outcome(model.ToolFailed, "cannot create a temporary command environment")
	}
	defer os.RemoveAll(home)

	cmd := exec.CommandContext(ctx, "/bin/bash", "--noprofile", "--norc", "-o", "pipefail", "-c", command)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + commandPath(), "LANG=C.UTF-8"}
	if cache := os.Getenv("GOCACHE"); filepath.IsAbs(cache) {
		cmd.Env = append(cmd.Env, "GOCACHE="+cache)
	}
	if metadata, ok := ctx.Value(bashMetadataKey{}).(BashMetadata); ok {
		cmd.Env = append(cmd.Env, "PIGO_CODING_AGENT=true")
		for _, field := range [][2]string{
			{"PIGO_MODEL", metadata.Model}, {"PIGO_MODEL_ID", metadata.ModelID},
			{"PIGO_PROVIDER", metadata.Provider}, {"PIGO_REASONING_LEVEL", metadata.ReasoningLevel},
			{"PIGO_SESSION_ID", metadata.SessionID}, {"PIGO_SESSION_FILE", metadata.SessionFile},
		} {
			if field[1] != "" && !strings.ContainsRune(field[1], 0) {
				cmd.Env = append(cmd.Env, field[0]+"="+field[1])
			}
		}
	}
	return runShellProcess(ctx, cmd, limit, live)
}

func runShellProcess(ctx context.Context, cmd *exec.Cmd, limit int, live io.Writer) model.Outcome {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = 500 * time.Millisecond

	output := &capture{limit: limit + 1, live: live}
	cmd.Stdout, cmd.Stderr = output, output
	started := time.Now()
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return outcome(model.ToolInterrupted, ctx.Err().Error())
		}
		return outcome(model.ToolFailed, "cannot start bash: "+err.Error())
	}
	err := cmd.Wait()
	duration := max(1, time.Since(started).Milliseconds())
	// Reap straggling descendants in the shell's process group, including
	// background commands that closed the inherited output descriptors.
	_ = killGroup(cmd.Process.Pid)
	text, truncated := boundedText(output.data.Bytes(), limit)
	result := model.Outcome{
		Status: model.ToolOK, Output: strings.ToValidUTF8(text, "?"), Truncated: truncated, DurationMS: duration,
	}
	code := cmd.ProcessState.ExitCode()
	if code == -1 {
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			code = 128 + int(status.Signal())
		}
	}
	result.ExitCode = &code
	switch {
	case ctx.Err() != nil:
		result.Status = model.ToolInterrupted
		result.Output = fmt.Sprintf("command interrupted (%v)\n%s", ctx.Err(), result.Output)
	case err != nil:
		result.Status = model.ToolFailed
		if errors.Is(err, exec.ErrWaitDelay) {
			result.Output = "command left output pipes open\n" + result.Output
		}
	}
	return result
}

func killGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func commandPath() string {
	var paths []string
	for _, path := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(path) {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return "/usr/bin:/bin"
	}
	return strings.Join(paths, string(os.PathListSeparator))
}

type capture struct {
	data  bytes.Buffer
	limit int
	live  io.Writer
}

func (c *capture) Write(p []byte) (int, error) {
	write := p[:min(len(p), c.limit-c.data.Len())]
	if c.live != nil && len(write) > 0 {
		if _, err := c.live.Write(write[:min(len(write), max(0, c.limit-1-c.data.Len()))]); err != nil {
			return 0, err
		}
	}
	_, _ = c.data.Write(write)
	return len(p), nil
}
