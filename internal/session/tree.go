package session

import (
	"errors"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
)

type TreeEntry struct {
	ID      string `json:"id"`
	Parent  string `json:"parent_id"`
	Kind    Kind   `json:"type"`
	Text    string `json:"text"`
	Label   string `json:"label,omitempty"`
	Current bool   `json:"current"`
	Depth   int    `json:"depth"`
}

func (j *Journal) Tree(filter string) []TreeEntry {
	labels := map[string]string{}
	for _, rec := range j.entries {
		if rec.Kind == Label {
			labels[rec.TargetID] = rec.Value
		}
	}
	var items []TreeEntry
	nearest := map[string]string{rootID: rootID}
	depths := map[string]int{rootID: 0}
	for _, rec := range j.entries {
		parent := nearest[rec.Parent]
		if parent == "" {
			parent = rootID
		}
		nearest[rec.ID] = parent
		if !j.treeCheckpoint(rec.ID) {
			continue
		}
		if filter == "user" && rec.Kind != User && rec.Kind != Steering {
			continue
		}
		if filter == "labeled" && labels[rec.ID] == "" {
			continue
		}
		if filter == "no-tools" && (rec.Kind == ToolResult || rec.Kind == End) {
			continue
		}
		text := rec.Value
		if rec.Message != nil {
			var parts []string
			for _, b := range rec.Message.Blocks {
				if b.Value != "" {
					parts = append(parts, b.Value)
				}
				if b.Call != nil {
					parts = append(parts, "["+b.Call.Name+"]")
				}
				if b.Image != nil {
					parts = append(parts, "[Image: "+b.Attachment+"]")
				}
			}
			text = strings.Join(parts, " ")
		}
		if rec.Outcome != nil {
			text = rec.ToolName + " · " + rec.Outcome.Output
		}
		nearest[rec.ID] = rec.ID
		depths[rec.ID] = depths[parent] + 1
		items = append(items, TreeEntry{ID: rec.ID, Parent: parent, Kind: rec.Kind, Text: text, Label: labels[rec.ID], Depth: depths[parent] + 1})
	}
	for i := range items {
		items[i].Current = items[i].ID == nearest[j.head]
	}
	return items
}

func (j *Journal) LabelEntry(id, label string) error {
	if !j.checkpoint(id) || id == rootID {
		return errors.New("choose a message ID from /tree")
	}
	return j.append(Record{Kind: Label, TargetID: id, Value: label})
}

func (j *Journal) AddBranchSummary(from, text string, usage *model.Usage) error {
	return j.append(Record{Kind: BranchSummary, TargetID: from, Value: text, Usage: usage})
}

func (j *Journal) Head() string { return j.head }

func (j *Journal) treeCheckpoint(id string) bool {
	kind := j.nodes[id].Kind
	return j.checkpoint(id) && kind != Model && kind != Summary && kind != Shell && kind != ContextEdit && kind != PromptCheckpoint
}

// NavigateTree switches to an entry, or to its parent when editing a user message.
func (j *Journal) NavigateTree(id string) (draft string, err error) {
	if !j.treeCheckpoint(id) {
		return "", errors.New("choose a message or checkpoint ID from /tree, or root")
	}
	if id == j.head {
		return "", nil
	}
	kind := j.nodes[id].Kind
	if kind == User || kind == Steering {
		id, draft, err = j.ForkPoint(id)
		if err != nil {
			return "", err
		}
	}
	return draft, j.selectBranch(id)
}

// ForkPoint returns the position before a selected user message and its draft.
func (j *Journal) ForkPoint(id string) (string, string, error) {
	rec, ok := j.nodes[id]
	if !ok || (rec.Kind != User && rec.Kind != Steering) {
		return "", "", errors.New("choose a user message ID")
	}
	var text []string
	for _, block := range rec.Message.Blocks {
		if block.Value != "" {
			text = append(text, block.Value)
		}
	}
	return rec.Parent, strings.Join(text, "\n"), nil
}
