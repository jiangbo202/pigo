package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
)

// EditContext replaces model-visible content on this branch. A nil replacement
// omits the target while leaving its original record in the journal.
func (j *Journal) EditContext(target string, replacement *model.Message) error {
	chain := j.chain()
	_, through := latestSummary(chain)
	for _, rec := range chain[:through+1] {
		if rec.ID == target {
			return errors.New("message is already compacted on the current branch; navigate to an earlier checkpoint before editing")
		}
	}
	if original := j.nodes[target].Message; original != nil && replacement != nil {
		for _, block := range replacement.Blocks {
			if block.Call != nil && !matchingCall(original, block.Call) {
				return errors.New("context edits cannot change historical tool call arguments")
			}
		}
	}
	return j.append(Record{Kind: ContextEdit, TargetID: target, Message: replacement})
}

func (j *Journal) validContextEdit(edit Record) bool {
	target := j.nodes[edit.TargetID]
	switch target.Kind {
	case User, Steering, Assistant, ToolResult:
	default:
		return false
	}
	for id := j.head; id != rootID; id = j.nodes[id].Parent {
		if id == edit.TargetID {
			return validReplacement(target, edit.Message)
		}
	}
	return false
}

func validReplacement(target Record, replacement *model.Message) bool {
	if replacement == nil {
		return true
	}
	if replacement.Outcome != nil || (target.Kind != Assistant && replacement.Reasoning != "") {
		return false
	}
	if target.Kind == ToolResult {
		_, images := toolResultContent(replacement.Blocks)
		if !(model.Outcome{Images: images}).ValidPayload() {
			return false
		}
	}
	seen := map[string]bool{}
	for _, block := range replacement.Blocks {
		switch {
		case block.Image != nil:
			if target.Kind == Assistant || block.Call != nil || block.Value != "" || !block.Image.Valid() {
				return false
			}
		case block.Call != nil:
			call := block.Call
			if target.Kind != Assistant || block.Value != "" || seen[call.ID] || !json.Valid(call.Arguments) ||
				!slices.ContainsFunc(target.Message.Blocks, func(b model.Block) bool {
					return b.Call != nil && b.Call.ID == call.ID && b.Call.Name == call.Name
				}) {
				return false
			}
			seen[call.ID] = true
		}
	}
	return true
}

func matchingCall(original *model.Message, call *model.ToolCall) bool {
	for _, block := range original.Blocks {
		if block.Call == nil || block.Call.ID != call.ID || block.Call.Name != call.Name {
			continue
		}
		left := json.NewDecoder(bytes.NewReader(block.Call.Arguments))
		right := json.NewDecoder(bytes.NewReader(call.Arguments))
		left.UseNumber()
		right.UseNumber()
		var a, b any
		return json.Valid(call.Arguments) && left.Decode(&a) == nil && right.Decode(&b) == nil && reflect.DeepEqual(a, b)
	}
	return false
}

// contextRecords keeps the raw index of each record so compaction can still
// save an original journal boundary after applying branch-local edits.
func contextRecords(raw []Record) []Record {
	edits := make(map[string]*model.Message)
	for _, record := range raw {
		if record.Kind == ContextEdit {
			edits[record.TargetID] = record.Message
		}
	}
	visible := slices.Clone(raw)
	for i, record := range raw {
		if replacement, ok := edits[record.ID]; ok {
			visible[i] = replaceContent(record, replacement)
		}
	}
	// Keep the surviving calls alongside their results. An
	// omitted result removes its call and an omitted call removes its result.
	assistant := -1
	var results []int
	flush := func() {
		if assistant >= 0 && (len(results) != 0 || slices.ContainsFunc(raw[assistant].Message.Blocks, func(b model.Block) bool { return b.Call != nil })) {
			reconcileToolMessages(&visible[assistant], visible, results)
		} else {
			for _, index := range results {
				visible[index].Kind = ""
			}
		}
		assistant, results = -1, results[:0]
	}
	for i, record := range raw {
		switch record.Kind {
		case User, Steering, ExtensionMessage, End, BranchSummary:
			flush()
		case Assistant:
			flush()
			assistant = i
		case ToolResult:
			results = append(results, i)
		}
	}
	flush()
	return visible
}

// RecentReviewRecords takes a bounded snapshot of the active branch and applies
// its context edits before any historical text is shared with a reviewer.
func (j *Journal) RecentReviewRecords() []Record {
	const maxRecords = 192
	var recent []Record
	for id := j.head; id != rootID && len(recent) < maxRecords; id = j.nodes[id].Parent {
		recent = append(recent, j.nodes[id])
	}
	slices.Reverse(recent)
	return contextRecords(recent)
}

func replaceContent(record Record, replacement *model.Message) Record {
	if replacement == nil {
		record.Kind = ""
		return record
	}
	if record.Kind == ToolResult {
		outcome := *record.Outcome
		outcome.Output, outcome.Images = toolResultContent(replacement.Blocks)
		record.Message = nil
		record.Outcome = &outcome
		return record
	}
	message := *record.Message
	message.Blocks = slices.DeleteFunc(slices.Clone(replacement.Blocks), func(block model.Block) bool {
		// Older journals could contain argument-changing edits. Keep them
		// readable without associating a historical result with changed input.
		return block.Call != nil && !matchingCall(record.Message, block.Call)
	})
	message.Reasoning = replacement.Reasoning
	message.Replay, message.ReplayKey = nil, [32]byte{}
	if !slices.ContainsFunc(message.Blocks, func(b model.Block) bool {
		return strings.TrimSpace(b.Value) != "" || b.Image != nil || b.Call != nil
	}) {
		record.Kind = ""
	}
	record.Message = &message
	return record
}

func reconcileToolMessages(assistant *Record, visible []Record, results []int) {
	resultIDs := map[string]bool{}
	for _, index := range results {
		if visible[index].Kind == ToolResult {
			resultIDs[visible[index].CallID] = true
		}
	}
	calls := map[string]bool{}
	if assistant.Kind == Assistant {
		msg := *assistant.Message
		msg.Blocks = nil
		for _, block := range assistant.Message.Blocks {
			if block.Call == nil || resultIDs[block.Call.ID] {
				msg.Blocks = append(msg.Blocks, block)
				if block.Call != nil {
					calls[block.Call.ID] = true
				}
			}
		}
		if len(msg.Blocks) == 0 {
			assistant.Kind = ""
		}
		if len(msg.Blocks) != len(assistant.Message.Blocks) {
			msg.Replay, msg.ReplayKey = nil, [32]byte{}
		}
		assistant.Message = &msg
	}
	for _, index := range results {
		if !calls[visible[index].CallID] {
			visible[index].Kind = ""
		}
	}
}
