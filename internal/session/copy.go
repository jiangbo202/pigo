package session

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

type Checkpoint struct {
	ID, Parent, ForkFrom, Prompt, Status string
	At                                   time.Time
	Depth                                int
}

func (j *Journal) Checkpoints() (items []Checkpoint, current string) {
	lineage := map[string]Checkpoint{rootID: {ID: rootID}}
	for _, record := range j.entries {
		if record.Kind == Select || record.Kind == Name || record.Kind == Label {
			continue
		}
		ancestor := lineage[record.Parent]
		switch record.Kind {
		case User:
			ancestor.ForkFrom, ancestor.Prompt = record.Parent, record.Message.Blocks[0].Value
		case End:
			item := Checkpoint{
				ID: record.ID, Parent: ancestor.ID, ForkFrom: ancestor.ForkFrom, Prompt: ancestor.Prompt,
				Status: record.Value, At: record.At, Depth: ancestor.Depth + 1,
			}
			items = append(items, item)
			ancestor = item
		}
		lineage[record.ID] = ancestor
	}
	return items, lineage[j.head].ID
}

// Copy duplicates just the requested ancestry, preserving record IDs for compaction references.
func (s Store) Copy(source *Journal, workspace, through string, ephemeral bool) (*Journal, error) {
	if through == "" {
		through = source.head
	}
	var records []Record
	for id := through; id != rootID; {
		record, ok := source.nodes[id]
		if !ok || record.Kind == Select {
			return nil, errors.New("invalid session copy point")
		}
		records = append(records, record)
		id = record.Parent
	}
	slices.Reverse(records)
	if ephemeral {
		target := NewMemory(workspace)
		return target, target.copyAncestry(records)
	}
	dir := s.workspaceDir(workspace)
	if !s.Flat {
		if _, err := isWorkspaceDir(dir); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(dir, ".copy-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	target, err := Create(stage, workspace)
	if err != nil {
		return nil, err
	}
	published := false
	defer func() {
		if !published {
			target.Close()
		}
	}()
	if err := target.copyAncestry(records); err != nil {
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
	published = true
	return target, nil
}

func (j *Journal) copyAncestry(records []Record) error {
	for _, record := range records {
		position, err := j.validate(record)
		if err != nil {
			return err
		}
		if err := j.write(record); err != nil {
			return err
		}
		j.apply(record, position)
	}
	if j.pos.running {
		_, err := j.Recover()
		return err
	}
	return nil
}
