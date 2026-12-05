package session

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Store keeps new journals in working-directory folders while still finding legacy flat journals.
type Store struct {
	Dir  string
	Flat bool
}

func (s Store) workspaceDir(workspace string) string {
	if s.Flat {
		return s.Dir
	}
	label := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(strings.TrimLeft(workspace, "/\\"))
	if len(label) > 200 {
		label = "workspace"
	}
	digest := sha256.Sum256([]byte(workspace))
	return filepath.Join(s.Dir, fmt.Sprintf("--%s-%x--", label, digest[:8]))
}

func (s Store) Create(workspace string) (*Journal, error) {
	dir := s.workspaceDir(workspace)
	if !s.Flat {
		if _, err := isWorkspaceDir(dir); err != nil {
			return nil, err
		}
	}
	return Create(dir, workspace)
}

// publish builds a private journal in the destination filesystem and exposes
// it only after all records have been written.
func (s Store) publish(workspace string, populate func(*Journal) error) (*Journal, error) {
	dir := s.workspaceDir(workspace)
	if !s.Flat {
		if _, err := isWorkspaceDir(dir); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(dir, ".session-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	target, err := Create(stage, workspace)
	if err != nil {
		return nil, err
	}
	defer func() {
		if target.storagePath == "" {
			target.Close()
		}
	}()
	if err := populate(target); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, target.Header.ID+".jsonl")
	if err := os.Link(target.Path(), path); err != nil {
		return nil, err
	}
	if err := syncDir(dir); err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	target.storagePath = path
	return target, nil
}

func isWorkspaceDir(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("session folder %q must be a directory", path)
	}
	return true, nil
}

func (s Store) folders(workspace string) ([]string, error) {
	dirs := []string{s.Dir}
	if s.Flat {
		return dirs, nil
	}
	if workspace != "" {
		dir := s.workspaceDir(workspace)
		exists, err := isWorkspaceDir(dir)
		if exists {
			dirs = append(dirs, dir)
		}
		return dirs, err
	}
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return dirs, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "--") && strings.HasSuffix(entry.Name(), "--") {
			dirs = append(dirs, filepath.Join(s.Dir, entry.Name()))
		}
	}
	return dirs, nil
}

// List accepts a workspace to scope --continue to its folder and the legacy root.
func (s Store) List(workspace string) ([]Item, []string, error) {
	dirs, err := s.folders(workspace)
	if err != nil {
		return nil, nil, err
	}
	var items []Item
	var warnings []string
	for _, dir := range dirs {
		found, notes, err := List(dir)
		warnings = append(warnings, notes...)
		if err != nil {
			return nil, warnings, err
		}
		for _, item := range found {
			if workspace == "" || item.Header.Workspace == workspace {
				items = append(items, item)
			}
		}
	}
	sortItems(items)
	return items, warnings, nil
}

func (s Store) locate(id string) (string, error) {
	if !validID.MatchString(id) {
		return "", errors.New("invalid session ID")
	}
	dirs, err := s.folders("")
	if err != nil {
		return "", err
	}
	var found string
	for _, dir := range dirs {
		_, err := os.Lstat(filepath.Join(dir, id+".jsonl"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if found != "" {
			return "", fmt.Errorf("session %s exists in multiple folders", id)
		}
		found = dir
	}
	if found == "" {
		return "", fmt.Errorf("session %s: %w", id, os.ErrNotExist)
	}
	return found, nil
}

func (s Store) Open(id string) (*Journal, error) {
	dir, err := s.locate(id)
	if err != nil {
		return nil, err
	}
	return Open(dir, id)
}

func (s Store) Delete(id string) error {
	dir, err := s.locate(id)
	if err != nil {
		return err
	}
	return Delete(dir, id)
}
