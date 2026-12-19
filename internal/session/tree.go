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
	return j.checkpoint(id) && kind != Model && kind != Summary && kind != Shell && kind != ContextEdit && kind != PromptCheckpoint && kind != CacheWarm
}

// Draft holds the editable text and already-captured images of a user message.
type Draft struct {
	Text   string
	Images []model.Block
}

func (d Draft) Empty() bool { return d.Text == "" && len(d.Images) == 0 }

// NavigateTree switches to an entry, or to its parent when editing a user message.
func (j *Journal) NavigateTree(id string) (Draft, error) {
	target, draft, err := j.navigationTarget(id)
	if err != nil || target == j.head {
		return draft, err
	}
	return draft, j.selectBranch(target)
}

// NavigateWithSummary commits both the switch and the summary in one record.
func (j *Journal) NavigateWithSummary(id, text string, usage *model.Usage) (Draft, error) {
	target, draft, err := j.navigationTarget(id)
	if err != nil || target == j.head {
		return draft, err
	}
	rec := Record{Kind: BranchSummary, Parent: target, SwitchFrom: j.head, TargetID: j.head, Value: text, Usage: usage}
	return draft, j.append(rec)
}

func (j *Journal) navigationTarget(id string) (string, Draft, error) {
	if !j.treeCheckpoint(id) {
		return "", Draft{}, errors.New("choose a message or checkpoint ID from /tree, or root")
	}
	kind := j.nodes[id].Kind
	if kind == User || kind == Steering {
		return j.ForkPoint(id)
	}
	return id, Draft{}, nil
}

// BranchSummaryMessages projects only the active branch after its common
// ancestor with the resolved destination. Apply context edits and pair tool
// results before cutting the branch so boundary records retain their meaning.
func (j *Journal) BranchSummaryMessages(id string) ([]model.Message, error) {
	target, _, err := j.navigationTarget(id)
	if err != nil || target == j.head {
		return nil, err
	}
	chain := j.chain()
	positions := make(map[string]int, len(chain))
	for i, record := range chain {
		positions[record.ID] = i + 1
	}
	for target != rootID && positions[target] == 0 {
		target = j.nodes[target].Parent
	}
	start := positions[target]
	var summary *Compaction
	if compacted, through := latestSummary(chain); compacted != nil && positions[compacted.From] > start {
		summary, start = compacted, through+1
	}
	return project(contextRecords(chain)[start:], summary), nil
}

func (j *Journal) leavingDraft(target string) bool {
	leaf := j.nodes[j.head]
	return (leaf.Kind == User || leaf.Kind == Steering) && leaf.Parent == target
}

// ForkPoint returns the position before a selected user message and its draft.
func (j *Journal) ForkPoint(id string) (string, Draft, error) {
	rec, ok := j.nodes[id]
	if !ok || (rec.Kind != User && rec.Kind != Steering) {
		return "", Draft{}, errors.New("choose a user message ID")
	}
	var text []string
	var draft Draft
	for _, block := range rec.Message.Blocks {
		if block.Image != nil {
			draft.Images = append(draft.Images, block)
		} else if block.Value != "" && block.Attachment == "" {
			text = append(text, block.Value)
		}
	}
	draft.Text = strings.Join(text, "\n")
	if len(draft.Images) != 0 && draft.Text == "[Screenshot attached]" {
		draft.Text = ""
	}
	return rec.Parent, draft, nil
}
