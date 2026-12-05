package cli

import (
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/mod/semver"
)

const (
	pigoModule  = "github.com/jiangbo202/pigo"
	pigoCommand = pigoModule + "/cmd/pigo"
)

func updatePigo(ctx context.Context, main bool, output, diagnostics io.Writer) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate running Pigo: %w", err)
	}
	target, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return fmt.Errorf("resolve running Pigo: %w", err)
	}
	ref := "latest"
	if main {
		ref = "main"
	}
	return replacePigo(ctx, target, output, func(ctx context.Context, dir string) error {
		cmd := exec.CommandContext(ctx, "go", "install", pigoCommand+"@"+ref)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOBIN="+dir, "GOWORK=off", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
		cmd.Stdout, cmd.Stderr = diagnostics, diagnostics
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, exec.ErrNotFound) {
				return errors.New("Pigo update requires Go on PATH")
			}
			return fmt.Errorf("build update with go install: %w", err)
		}
		return nil
	})
}

func replacePigo(ctx context.Context, target string, output io.Writer, install func(context.Context, string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := os.Open(target)
	if err != nil {
		return fmt.Errorf("open installed Pigo: %w", err)
	}
	defer current.Close()
	// Lock the installed inode. A second updater may hold an older file
	// descriptor if the first updater already replaced the path.
	if err := syscall.Flock(int(current.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errors.New("another Pigo update is in progress")
		}
		return fmt.Errorf("lock installed Pigo: %w", err)
	}
	original, err := current.Stat()
	if err != nil {
		return err
	}
	if err := ensurePigoTarget(target, original); err != nil {
		return err
	}
	installed, err := pigoBuildVersion(current)
	if err != nil {
		return fmt.Errorf("inspect installed Pigo: %w", err)
	}
	if installed == "" && Version != DevelopmentVersion {
		installed = "v" + strings.TrimPrefix(Version, "v")
	}

	stage, err := os.MkdirTemp(filepath.Dir(target), ".pigo-update-")
	if err != nil {
		return fmt.Errorf("create update directory next to %s: %w", target, err)
	}
	defer os.RemoveAll(stage)
	if err := install(ctx, stage); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	candidate := filepath.Join(stage, "pigo")
	candidateInfo, err := os.Lstat(candidate)
	if err != nil {
		return fmt.Errorf("inspect candidate Pigo: %w", err)
	}
	if !candidateInfo.Mode().IsRegular() || candidateInfo.Mode().Perm()&0100 == 0 {
		return errors.New("candidate Pigo is not a regular executable")
	}
	build, err := buildinfo.ReadFile(candidate)
	if err != nil {
		return fmt.Errorf("inspect candidate Pigo: %w", err)
	}
	version, err := modulePigoVersion(build)
	if err != nil {
		return fmt.Errorf("inspect candidate Pigo: %w", err)
	}
	if !semver.IsValid(version) {
		return errors.New("candidate Pigo has no Go module version")
	}
	if semver.IsValid(installed) {
		switch semver.Compare(version, installed) {
		case -1:
			fmt.Fprintf(output, "Keeping Pigo %s; available version %s is older.\n", installed, version)
			return nil
		case 0:
			fmt.Fprintf(output, "Pigo %s is already installed.\n", installed)
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Chmod(candidate, original.Mode().Perm()); err != nil {
		return fmt.Errorf("set permissions on candidate Pigo: %w", err)
	}
	if err := ensurePigoTarget(target, original); err != nil {
		return err
	}
	if err := os.Rename(candidate, target); err != nil {
		return fmt.Errorf("replace installed Pigo: %w", err)
	}
	fmt.Fprintf(output, "Updated Pigo to %s at %s\n", version, target)
	return nil
}

func ensurePigoTarget(path string, original os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect Pigo update target: %w", err)
	}
	if !current.Mode().IsRegular() || !os.SameFile(current, original) {
		return errors.New("installed Pigo changed during update; run pigo update again")
	}
	return nil
}

func pigoBuildVersion(file io.ReaderAt) (string, error) {
	build, err := buildinfo.Read(file)
	if err != nil {
		return "", err
	}
	return modulePigoVersion(build)
}

func modulePigoVersion(build *buildinfo.BuildInfo) (string, error) {
	if build.Path != pigoCommand || build.Main.Path != pigoModule {
		return "", errors.New("executable is not built from the Pigo Go module")
	}
	if build.Main.Version == "(devel)" {
		return "", nil
	}
	return build.Main.Version, nil
}
