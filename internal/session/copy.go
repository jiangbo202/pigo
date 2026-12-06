package session

import (
	"errors"
	"maps"
	"slices"
	"time"
)

type Checkpoint struct {
	ID, Parent, ForkFrom, Prompt, Status string
	UserID                               string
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
			ancestor.ForkFrom, ancestor.Prompt, ancestor.UserID = record.Parent, record.Message.Blocks[0].Value, record.ID
		case ExtensionMessage:
			if record.TriggerTurn {
				ancestor.ForkFrom, ancestor.Prompt, ancestor.UserID = record.Parent, record.Message.Blocks[0].Value, ""
			}
		case End:
			item := Checkpoint{
				ID: record.ID, Parent: ancestor.ID, ForkFrom: ancestor.ForkFrom, Prompt: ancestor.Prompt, UserID: ancestor.UserID,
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
	labels := make(map[string]string)
	ancestors := make(map[string]bool, len(records))
	for _, record := range records {
		ancestors[record.ID] = true
	}
	for _, record := range source.entries {
		if record.Kind == Label && ancestors[record.TargetID] {
			labels[record.TargetID] = record.Value
		}
	}
	if ephemeral {
		target := NewMemory(workspace)
		return target, target.copyAncestry(records, labels)
	}
	return s.publish(workspace, func(target *Journal) error {
		return target.copyAncestry(records, labels)
	})
}

func (j *Journal) copyAncestry(records []Record, labels map[string]string) error {
	if err := j.replay(records); err != nil {
		return err
	}
	if j.pos.running {
		if _, err := j.Recover(); err != nil {
			return err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(labels)) {
		if labels[id] != "" {
			if err := j.LabelEntry(id, labels[id]); err != nil {
				return err
			}
		}
	}
	return nil
}
