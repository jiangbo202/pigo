package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// ShellIsolation confines model and direct shell commands to a workspace on
// the Linux host. Pigo's model connections run outside the process sandbox.
type ShellIsolation struct {
	workspace  string
	executable string
}

func NewShellIsolation(workspace string) (*ShellIsolation, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("the isolated permission profile requires Linux and Bubblewrap")
	}
	if !filepath.IsAbs(workspace) || filepath.Dir(workspace) == workspace {
		return nil, errors.New("shell isolation requires an absolute workspace below the filesystem root")
	}
	for _, path := range []string{"/usr/bin/bwrap", "/bin/bwrap"} {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return &ShellIsolation{workspace: workspace, executable: path}, nil
		}
	}
	return nil, errors.New("the isolated permission profile requires Bubblewrap at /usr/bin/bwrap or /bin/bwrap")
}

func (s *ShellIsolation) command(ctx context.Context, dir, command string) (*exec.Cmd, error) {
	relative, err := filepath.Rel(s.workspace, dir)
	if err != nil || !filepath.IsLocal(relative) {
		return nil, errors.New("shell working directory is outside the isolated workspace")
	}
	args := []string{"--unshare-all", "--new-session", "--die-with-parent", "--cap-drop", "ALL", "--clearenv"}
	for _, path := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc/ld.so.cache"} {
		args = append(args, "--ro-bind-try", path, path)
	}
	args = append(args, "--dir", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", "/tmp/home",
		"--bind", s.workspace, "/workspace", "--chdir", filepath.Join("/workspace", relative),
		"--setenv", "HOME", "/tmp/home", "--setenv", "TMPDIR", "/tmp", "--setenv", "LANG", "C.UTF-8",
		"--setenv", "PATH", "/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin", "--setenv", "GOCACHE", "/tmp/go-cache",
		"--", "/bin/bash", "--noprofile", "--norc", "-o", "pipefail", "-c", command)
	cmd := exec.CommandContext(ctx, s.executable, args...)
	cmd.Dir = "/"
	cmd.Env = []string{}
	return cmd, nil
}
