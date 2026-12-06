package session

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/jiangbo202/pigo/internal/model"
)

// PromptSnapshot records the instructions and tool definitions sent on a
// branch. It is historical data and is never used to configure the runner.
type PromptSnapshot struct {
	Prompt   string          `json:"prompt"`
	Tools    []model.Tool    `json:"tools"`
	Sections []PromptSection `json:"sections,omitempty"`
}

type PromptSection struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

func (s *PromptSnapshot) valid() bool {
	if s == nil {
		return false
	}
	data, err := json.Marshal(s)
	return err == nil && len(data) <= maxRecord/2
}

func (j *Journal) LatestPromptSnapshot() *PromptSnapshot {
	for id := j.head; id != rootID; id = j.nodes[id].Parent {
		if record := j.nodes[id]; record.Kind == PromptCheckpoint {
			return record.PromptSnapshot
		}
	}
	return nil
}

func (j *Journal) recordPromptSnapshot(snapshot PromptSnapshot) error {
	if previous := j.LatestPromptSnapshot(); previous != nil {
		old, oldErr := json.Marshal(previous)
		next, nextErr := json.Marshal(snapshot)
		if oldErr == nil && nextErr == nil && bytes.Equal(old, next) {
			return nil
		}
	}
	return j.append(Record{Kind: PromptCheckpoint, PromptSnapshot: &snapshot})
}

func (s Service) RecordPromptSnapshot(prompt string, tools []model.Tool, sections []PromptSection) error {
	return s.Journal.recordPromptSnapshot(s.RedactPromptSnapshot(PromptSnapshot{Prompt: prompt, Tools: tools, Sections: sections}))
}

func (s Service) RedactPromptSnapshot(snapshot PromptSnapshot) PromptSnapshot {
	snapshot.Prompt = s.clean(snapshot.Prompt)
	snapshot.Sections = slices.Clone(snapshot.Sections)
	for i, section := range snapshot.Sections {
		snapshot.Sections[i] = PromptSection{Name: s.clean(section.Name), Text: s.clean(section.Text)}
	}
	snapshot.Tools = slices.Clone(snapshot.Tools)
	for i, tool := range snapshot.Tools {
		snapshot.Tools[i] = model.Tool{
			Name: s.clean(tool.Name), Description: s.clean(tool.Description),
			Parameters: slices.Clone(s.redactJSON(tool.Parameters)),
		}
	}
	return snapshot
}
