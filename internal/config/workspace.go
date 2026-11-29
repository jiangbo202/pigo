package config

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

const AgentDirEnv = "PIGO_AGENT_DIR"

func AgentDir(cwd, explicit, env string) (string, error) {
	dir := explicit
	if dir == "" {
		dir = env
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".pigo", "agent")
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(cwd, dir)
	}
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return dir, nil
	case err != nil:
		return "", err
	case !info.IsDir():
		return "", fmt.Errorf("agent directory %q is not a directory", dir)
	default:
		return filepath.EvalSymlinks(dir)
	}
}

type Workspace struct {
	CWD  string
	Root string
}

// ProjectDirs is ordered from repository-wide to working-directory configuration.
func (w Workspace) ProjectDirs() []string {
	if w.CWD != w.Root {
		return []string{w.Root, w.CWD}
	}
	return []string{w.Root}
}

func FindWorkspace(cwd string) (Workspace, error) {
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return Workspace{}, err
	}
	for root := real; ; root = filepath.Dir(root) {
		info, err := os.Lstat(filepath.Join(root, ".git"))
		if err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			return Workspace{CWD: real, Root: root}, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Workspace{}, fmt.Errorf("find workspace root: %w", err)
		}
		if root == filepath.Dir(root) {
			return Workspace{CWD: real, Root: real}, nil
		}
	}
}

func (w Workspace) trustPath(agentDir string) string {
	hash := sha256.Sum256([]byte(w.Root))
	return filepath.Join(agentDir, "trust", fmt.Sprintf("%x", hash))
}

func (w Workspace) SetTrust(agentDir string, trusted bool) error {
	path := w.trustPath(agentDir)
	if !trusted {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	// The name encodes the canonical path; the empty file is a single
	// atomic user-level decision and cannot contain project configuration.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		ok, err := w.Trusted(agentDir)
		if err != nil || ok {
			return err
		}
		return errors.New("invalid existing trust record")
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func (w Workspace) Trusted(agentDir string) (bool, error) {
	info, err := os.Lstat(w.trustPath(agentDir))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != 0 {
		return false, errors.New("invalid workspace trust record")
	}
	return true, nil
}

const (
	maxInstructionBytes  = 16 << 10
	maxTotalInstructions = 64 << 10
)

func (w Workspace) Instructions(agentDir, appended string) (string, error) {
	var context strings.Builder
	add := func(label, text string) error {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil
		}
		if context.Len()+len(label)+len(text)+3 > maxTotalInstructions {
			return errors.New("combined instructions exceed 64 KiB")
		}
		fmt.Fprintf(&context, "\n\n%s\n%s", label, text)
		return nil
	}
	read := func(root *os.Root, path, label string) error {
		text, err := instructionFile(root, path)
		if err != nil {
			return fmt.Errorf("load instruction %q: %w", label, err)
		}
		return add(label, text)
	}
	if len(appended) > maxInstructionBytes {
		return "", errors.New("--append-system exceeds 16 KiB")
	}
	if user, err := os.OpenRoot(agentDir); err == nil {
		defer user.Close()
		if err := read(user, "APPEND_SYSTEM.md", "User system instructions"); err != nil {
			return "", err
		}
		if err := add("Additional user instructions", appended); err != nil {
			return "", err
		}
		if err := read(user, "AGENTS.md", "User AGENTS.md"); err != nil {
			return "", err
		}
	} else {
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if err := add("Additional user instructions", appended); err != nil {
			return "", err
		}
	}
	trusted, err := w.Trusted(agentDir)
	if err != nil || !trusted {
		return context.String(), err
	}
	project, err := os.OpenRoot(w.Root)
	if err != nil {
		return "", err
	}
	defer project.Close()
	rel, err := filepath.Rel(w.Root, w.CWD)
	if err != nil {
		return "", err
	}
	dir := "."
	dirs := []string{dir}
	if rel != "." {
		for _, name := range strings.Split(rel, string(filepath.Separator)) {
			dir = filepath.Join(dir, name)
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, "AGENTS.md")
		if err := read(project, path, "Project "+path); err != nil {
			return "", err
		}
	}
	return context.String(), nil
}

func instructionFile(root *os.Root, path string) (string, error) {
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0444 == 0 {
		return "", errors.New("instruction must be a readable regular file")
	}
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return "", errors.New("instruction file changed during open")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxInstructionBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxInstructionBytes {
		return "", errors.New("instruction exceeds 16 KiB")
	}
	if !utf8.Valid(data) || bytes.ContainsRune(data, 0) {
		return "", errors.New("instruction is not UTF-8 text")
	}
	return string(data), nil
}
