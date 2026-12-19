package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/jiangbo202/pigo/internal/model"
	"golang.org/x/text/unicode/norm"
)

func workspacePath(path string) (string, bool) {
	clean := filepath.Clean(path)
	return clean, filepath.IsLocal(path) && (path == clean || path == "."+string(filepath.Separator)+clean)
}

var screenshotTime = regexp.MustCompile(`(?i) (AM|PM)\.`)

// existingFilePath tries the original spelling first, including dangling links
// and directories. Only a missing entry can fall back to another spelling.
func (r *Registry) existingFilePath(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, originalErr := r.root.Lstat(path)
	if originalErr == nil || !errors.Is(originalErr, os.ErrNotExist) {
		return path, originalErr
	}
	plainSpaces := strings.Map(func(ch rune) rune {
		switch {
		case ch == '\u00a0', ch >= '\u2000' && ch <= '\u200a', ch == '\u202f', ch == '\u205f', ch == '\u3000':
			return ' '
		}
		return ch
	}, path)
	seen := map[string]bool{path: true}
	for _, spelling := range []string{path, plainSpaces} {
		decomposed := norm.NFD.String(spelling)
		for _, candidate := range []string{
			spelling, screenshotTime.ReplaceAllString(spelling, "\u202f$1."), decomposed,
			strings.ReplaceAll(spelling, "'", "’"), strings.ReplaceAll(decomposed, "'", "’"),
		} {
			if seen[candidate] {
				continue
			}
			seen[candidate] = true
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if _, err := r.root.Lstat(candidate); !errors.Is(err, os.ErrNotExist) {
				return candidate, err
			}
		}
	}
	return "", originalErr
}

func (r *Registry) prepareRead(_ context.Context, args arguments) (Action, error) {
	path, ok := workspacePath(args.text("path"))
	if !ok || path == "." {
		return Action{}, errors.New("use a clean workspace-relative file path")
	}
	return Action{Apply: func(ctx context.Context) model.Outcome {
		path, err := r.existingFilePath(ctx, path)
		if err != nil {
			return outcome(model.ToolFailed, err.Error())
		}
		file, _, err := readFile(r.root, path, true)
		if err != nil {
			return outcome(model.ToolFailed, err.Error())
		}
		lines := bytes.SplitAfter(file, []byte("\n"))
		if len(lines) > 1 && len(lines[len(lines)-1]) == 0 {
			lines = lines[:len(lines)-1]
		}
		start := args.integer("start_line", 1)
		end := args.integer("end_line", len(lines))
		if end < start || end > len(lines) {
			return outcome(model.ToolFailed, fmt.Sprintf("line range is outside the file (%d lines)", len(lines)))
		}
		data := bytes.Join(lines[start-1:end], nil)
		text, truncated := boundedText(data, maxReadBytes)
		return model.Outcome{Status: model.ToolOK, Output: text, Truncated: truncated}
	}}, nil
}

func readFile(root *os.Root, path string, followLinks bool) ([]byte, os.FileInfo, error) {
	stat := root.Lstat
	if followLinks {
		stat = root.Stat
	}
	expected, err := stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !expected.Mode().IsRegular() {
		return nil, nil, errors.New("path must point to a regular file")
	}
	// Nonblocking open prevents a swapped FIFO from stalling the run.
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(expected, info) || !info.Mode().IsRegular() {
		return nil, nil, errors.New("file changed during open")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > maxFileBytes {
		return nil, nil, errors.New("file exceeds the 1 MiB limit")
	}
	if !utf8.Valid(data) || bytes.ContainsRune(data, 0) {
		return nil, nil, errors.New("file is not UTF-8 text")
	}
	return data, info, nil
}

func (r *Registry) prepareEdit(ctx context.Context, args arguments) (Action, error) {
	oldText, newText := args.text("old_text"), args.text("new_text")
	if oldText == "" || oldText == newText {
		return Action{}, errors.New("old_text must be non-empty and differ from new_text")
	}
	path, ok := workspacePath(args.text("path"))
	if !ok || path == "." {
		return Action{}, errors.New("use a clean workspace-relative file path")
	}
	path, err := r.existingFilePath(ctx, path)
	if err != nil {
		return Action{}, err
	}
	return r.prepareChange(path, true, func(before []byte) ([]byte, error) {
		first := bytes.Index(before, []byte(oldText))
		if first == -1 {
			return nil, errors.New("old_text was not found")
		}
		if bytes.Contains(before[first+1:], []byte(oldText)) {
			return nil, errors.New("old_text matches more than once")
		}
		return bytes.Replace(before, []byte(oldText), []byte(newText), 1), nil
	})
}

func (r *Registry) prepareWrite(_ context.Context, args arguments) (Action, error) {
	return r.prepareChange(args.text("path"), args.boolean("overwrite"), func([]byte) ([]byte, error) {
		return []byte(args.text("content")), nil
	})
}

func (r *Registry) prepareChange(path string, replace bool, change func([]byte) ([]byte, error)) (Action, error) {
	path, ok := workspacePath(path)
	if !ok || path == "." {
		return Action{}, errors.New("use a clean workspace-relative file path")
	}
	parentPath, name := filepath.Dir(path), filepath.Base(path)
	parent, err := r.root.OpenRoot(parentPath)
	if err != nil {
		return Action{}, err
	}
	defer parent.Close()
	parentInfo, err := parent.Stat(".")
	if err != nil {
		return Action{}, err
	}
	var before []byte
	var original os.FileInfo
	if replace {
		before, original, err = readFile(parent, name, false)
		if err != nil {
			return Action{}, err
		}
	} else if _, err := parent.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return Action{}, err
		}
		return Action{}, errors.New("file already exists; use an authorized overwrite or a targeted edit")
	}
	after, err := change(before)
	if err != nil {
		return Action{}, err
	}
	if len(after) > maxFileBytes {
		return Action{}, errors.New("new file content exceeds the 1 MiB limit")
	}
	if replace && bytes.Equal(before, after) {
		return Action{}, errors.New("file contents would remain the same")
	}
	mode := os.FileMode(0600)
	if original != nil {
		mode = original.Mode().Perm()
	}
	return Action{
		Preview: changePreview(path, replace, before, after),
		Change:  &FileChange{Path: path, Existed: replace, Mode: mode, Before: string(before), After: string(after)},
		Apply: func(ctx context.Context) model.Outcome {
			parent, err := r.root.OpenRoot(parentPath)
			if err != nil {
				return outcome(model.ToolFailed, err.Error())
			}
			defer parent.Close()
			info, err := parent.Stat(".")
			if err != nil || !os.SameFile(info, parentInfo) {
				return outcome(model.ToolFailed, "target directory changed after preview")
			}
			if err := commitFile(ctx, parent, name, original, before, after); err != nil {
				return outcome(model.ToolFailed, err.Error())
			}
			return outcome(model.ToolOK, "saved "+path)
		},
	}, nil
}

func commitFile(ctx context.Context, parent *os.Root, name string, original os.FileInfo, before, after []byte) error {
	tmp := ".pigo-" + rand.Text() + ".tmp"
	file, err := parent.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer parent.Remove(tmp)
	defer file.Close()

	if _, err := file.Write(after); err != nil {
		return err
	}
	if original != nil {
		if err := file.Chmod(original.Mode().Perm()); err != nil {
			return err
		}
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}

	if original != nil {
		current, info, err := readFile(parent, name, false)
		if err != nil || !os.SameFile(original, info) || info.Mode() != original.Mode() || !bytes.Equal(current, before) {
			return errors.New("target contents or permissions changed after preview")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if original != nil {
		return parent.Rename(tmp, name)
	}
	// Linking into the final name is atomic and fails if another writer created it.
	return parent.Link(tmp, name)
}

func changePreview(path string, replace bool, before, after []byte) string {
	oldLines := previewLines(before)
	newLines := previewLines(after)
	start := 0
	for len(oldLines) > 0 && len(newLines) > 0 && oldLines[0] == newLines[0] {
		oldLines, newLines = oldLines[1:], newLines[1:]
		start++
	}
	for len(oldLines) > 0 && len(newLines) > 0 && oldLines[len(oldLines)-1] == newLines[len(newLines)-1] {
		oldLines, newLines = oldLines[:len(oldLines)-1], newLines[:len(newLines)-1]
	}
	oldPath := "/dev/null"
	if replace {
		oldPath = "a/" + path
	}
	var text strings.Builder
	fmt.Fprintf(&text, "--- %s\n+++ b/%s\n@@ line %d @@\n", oldPath, path, start+1)
	for _, line := range oldLines {
		fmt.Fprintf(&text, "-%s\n", strings.TrimSuffix(line, "\n"))
		if !strings.HasSuffix(line, "\n") {
			text.WriteString("\\ No newline at end of file\n")
		}
	}
	for _, line := range newLines {
		fmt.Fprintf(&text, "+%s\n", strings.TrimSuffix(line, "\n"))
		if !strings.HasSuffix(line, "\n") {
			text.WriteString("\\ No newline at end of file\n")
		}
	}
	preview, _ := boundedText([]byte(text.String()), 8192)
	return preview
}

func previewLines(data []byte) []string {
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func boundedText(data []byte, limit int) (string, bool) {
	if len(data) <= limit {
		return string(data), false
	}
	marker := "\n[output truncated]"
	if limit <= len(marker) {
		marker = ""
	}
	end := limit - len(marker)
	for end > 0 && !utf8.RuneStart(data[end]) {
		end--
	}
	return string(data[:end]) + marker, true
}
