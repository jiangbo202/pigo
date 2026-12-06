package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// FileChange is the preimage and intended postimage of a built-in file tool.
// The host stores it privately before the tool modifies the workspace.
type FileChange struct {
	Path    string      `json:"path"`
	Existed bool        `json:"existed"`
	Mode    os.FileMode `json:"mode"`
	Before  string      `json:"before"`
	After   string      `json:"after"`
}

func (c FileChange) valid() bool {
	path, ok := workspacePath(c.Path)
	return ok && path != "." && path == c.Path && c.Mode&^0777 == 0 &&
		len(c.Before) <= maxFileBytes && len(c.After) <= maxFileBytes &&
		utf8.ValidString(c.Before) && utf8.ValidString(c.After) && (c.Existed || c.Before == "")
}

func (c FileChange) Preview() string {
	return changePreview(c.Path, c.Existed, []byte(c.Before), []byte(c.After))
}

// UndoFileChange restores a previously recorded file only if its contents
// and permissions still match the postimage. It leaves unrelated files alone.
func UndoFileChange(ctx context.Context, workspace string, change FileChange) (bool, error) {
	if !change.valid() {
		return false, errors.New("invalid file change")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return false, err
	}
	defer root.Close()
	parent, err := root.OpenRoot(filepath.Dir(change.Path))
	if err != nil {
		return false, err
	}
	defer parent.Close()
	name := filepath.Base(change.Path)
	data, file, err := readFile(parent, name, false)
	if errors.Is(err, os.ErrNotExist) && !change.Existed {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cannot verify %q: %w", change.Path, err)
	}
	if file.Mode().Perm() == change.Mode && change.Existed && string(data) == change.Before {
		return false, nil
	}
	if file.Mode().Perm() != change.Mode || string(data) != change.After {
		return false, fmt.Errorf("%q has changed since the tool ran; the current file was preserved", change.Path)
	}
	if change.Existed {
		return true, commitFile(ctx, parent, name, file, data, []byte(change.Before))
	}
	current, info, err := readFile(parent, name, false)
	if err != nil || !os.SameFile(file, info) || info.Mode() != file.Mode() || string(current) != change.After {
		return false, fmt.Errorf("%q changed during undo", change.Path)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return true, parent.Remove(name)
}
