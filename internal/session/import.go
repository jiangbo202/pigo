package session

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
)

// Import validates and converts in memory, then publishes a new private journal.
// Neither native imports nor Pi imports execute recorded tools.
func (s Store) Import(reader io.Reader, workspace string) (*Journal, error) {
	if !filepath.IsAbs(workspace) {
		return nil, errors.New("import workspace must be absolute")
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxRecoveryJournal+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxRecoveryJournal {
		return nil, errors.New("import exceeds the session storage limit")
	}
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	if len(lines) == 0 {
		return nil, errors.New("empty session import")
	}
	var format struct {
		Schema  int    `json:"schema_version"`
		Type    string `json:"type"`
		Version int    `json:"version"`
	}
	if json.Unmarshal(lines[0], &format) != nil {
		return nil, errors.New("invalid session import header")
	}
	source := NewMemory(workspace)
	if format.Schema != 0 {
		var header Header
		if json.Unmarshal(lines[0], &header) != nil {
			return nil, errors.New("invalid session header")
		}
		if _, err := parseHeader(lines[0], header.ID); err != nil {
			return nil, err
		}
		for i, line := range lines[1:] {
			var rec Record
			if len(line) > maxRecord || json.Unmarshal(line, &rec) != nil {
				return nil, fmt.Errorf("invalid import record at line %d", i+2)
			}
			if rec.Workspace != "" {
				rec.Workspace = workspace
			}
			pos, err := source.validate(rec)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", i+2, err)
			}
			source.apply(rec, pos)
		}
	} else if format.Type == "session" && format.Version == 3 {
		if err := source.importPi(lines[1:]); err != nil {
			return nil, err
		}
	} else {
		return nil, errors.New("expected a Pigo JSONL session or Pi version 3 session")
	}
	if _, err := source.Recover(); err != nil {
		return nil, err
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
	stage, err := os.MkdirTemp(dir, ".import-")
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
	for _, rec := range source.entries {
		pos, err := target.validate(rec)
		if err != nil {
			return nil, err
		}
		if err := target.writeReplay(rec); err != nil {
			return nil, err
		}
		target.apply(rec, pos)
	}
	path := filepath.Join(dir, target.Header.ID+".jsonl")
	if err := os.Link(target.Path(), path); err != nil {
		return nil, err
	}
	if err := syncDir(dir); err != nil {
		os.Remove(path)
		return nil, err
	}
	target.storagePath = path
	published = true
	return target, nil
}

type piContent struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	MimeType  string          `json:"mimeType"`
	Data      string          `json:"data"`
}

func piBlocks(raw json.RawMessage) ([]model.Block, string, error) {
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return []model.Block{{Value: plain}}, "", nil
	}
	var content []piContent
	if json.Unmarshal(raw, &content) != nil {
		return nil, "", errors.New("unsupported Pi message content")
	}
	var blocks []model.Block
	var thinking string
	for _, part := range content {
		switch part.Type {
		case "text":
			if part.Text != "" {
				blocks = append(blocks, model.Block{Value: part.Text})
			}
		case "thinking":
			thinking += part.Thinking
		case "toolCall":
			if len(part.Arguments) == 0 {
				part.Arguments = json.RawMessage("{}")
			}
			blocks = append(blocks, model.Block{Call: &model.ToolCall{ID: part.ID, Name: part.Name, Arguments: part.Arguments}})
		case "image":
			if len(part.Data) > 24<<20 {
				return nil, "", errors.New("imported image exceeds size limit")
			}
			data, err := base64.StdEncoding.DecodeString(part.Data)
			if err != nil {
				return nil, "", err
			}
			img, err := model.NormalizeImage(data)
			if err != nil {
				return nil, "", err
			}
			blocks = append(blocks, model.Block{Image: img, Attachment: "Imported Pi image"})
		default:
			return nil, "", fmt.Errorf("unsupported Pi content type %q", part.Type)
		}
	}
	return blocks, thinking, nil
}

func toolResultContent(blocks []model.Block) (string, []model.Image) {
	var text strings.Builder
	var images []model.Image
	for _, block := range blocks {
		text.WriteString(block.Value)
		if block.Image != nil {
			images = append(images, *block.Image)
		}
	}
	return text.String(), images
}

type piSystemMessage struct {
	Content      json.RawMessage `json:"content"`
	Sections     json.RawMessage `json:"sections"`
	ToolsAdded   []model.Tool    `json:"toolsAdded"`
	ToolsRemoved []model.Tool    `json:"toolsRemoved"`
}

func (j *Journal) importPiSystem(message piSystemMessage, full bool) error {
	var snapshot PromptSnapshot
	if previous := j.LatestPromptSnapshot(); previous != nil && !full {
		snapshot = *previous
		snapshot.Sections = slices.Clone(previous.Sections)
		snapshot.Tools = slices.Clone(previous.Tools)
	}
	if len(message.Content) != 0 {
		blocks, _, err := piBlocks(message.Content)
		if err != nil {
			return err
		}
		var parts []string
		for _, block := range blocks {
			if block.Value != "" {
				parts = append(parts, block.Value)
			}
		}
		if len(parts) != 0 {
			if snapshot.Prompt != "" {
				snapshot.Prompt += "\n\n"
			}
			snapshot.Prompt += strings.Join(parts, "\n")
		}
	}
	if raw := bytes.TrimSpace(message.Sections); len(raw) != 0 && !bytes.Equal(raw, []byte("null")) {
		// Pi joins sections in declaration order. Keep that order across updates.
		decoder := json.NewDecoder(bytes.NewReader(raw))
		if first, err := decoder.Token(); err != nil || first != json.Delim('{') {
			return errors.New("invalid Pi prompt sections")
		}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name := key.(string)
			var value *string
			if err := decoder.Decode(&value); err != nil {
				return err
			}
			index := slices.IndexFunc(snapshot.Sections, func(s PromptSection) bool { return s.Name == name })
			switch {
			case value == nil && index >= 0:
				snapshot.Sections = slices.Delete(snapshot.Sections, index, index+1)
			case value != nil && index >= 0:
				snapshot.Sections[index].Text = *value
			case value != nil:
				snapshot.Sections = append(snapshot.Sections, PromptSection{Name: name, Text: *value})
			}
		}
	}
	for _, tool := range message.ToolsRemoved {
		snapshot.Tools = slices.DeleteFunc(snapshot.Tools, func(t model.Tool) bool { return t.Name == tool.Name })
	}
	for _, tool := range message.ToolsAdded {
		if index := slices.IndexFunc(snapshot.Tools, func(t model.Tool) bool { return t.Name == tool.Name }); index >= 0 {
			snapshot.Tools[index] = tool
		} else {
			snapshot.Tools = append(snapshot.Tools, tool)
		}
	}
	return j.recordPromptSnapshot(snapshot)
}

func (j *Journal) importPi(lines [][]byte) error {
	heads := map[string]string{"": rootID}
	starts := make(map[string]string)
	messageIDs := make(map[string]string)
	var currentModel string
	var thinking model.Thinking
	for i, line := range lines {
		var entry struct {
			ID            string           `json:"id"`
			Parent        string           `json:"parentId"`
			Type          string           `json:"type"`
			Provider      string           `json:"provider"`
			ModelID       string           `json:"modelId"`
			Thinking      string           `json:"thinkingLevel"`
			Summary       string           `json:"summary"`
			FirstKept     string           `json:"firstKeptEntryId"`
			Replacement   json.RawMessage  `json:"replacement"`
			Target        string           `json:"targetId"`
			Label         string           `json:"label"`
			Name          string           `json:"name"`
			SystemMessage *piSystemMessage `json:"systemMessage"`
			Message       struct {
				Usage *struct {
					Input       int `json:"input"`
					Output      int `json:"output"`
					CacheRead   int `json:"cacheRead"`
					CacheWrite  int `json:"cacheWrite"`
					TotalTokens int `json:"totalTokens"`
					Cost        *struct {
						Total float64 `json:"total"`
					} `json:"cost"`
				} `json:"usage"`
				Role       string          `json:"role"`
				Content    json.RawMessage `json:"content"`
				ToolCallID string          `json:"toolCallId"`
				ToolName   string          `json:"toolName"`
				IsError    bool            `json:"isError"`
				Details    json.RawMessage `json:"details"`
				DurationMS int64           `json:"durationMs"`
				Command    string          `json:"command"`
				Output     string          `json:"output"`
				ExitCode   *int            `json:"exitCode"`
				Cancelled  bool            `json:"cancelled"`
				Exclude    bool            `json:"excludeFromContext"`
			} `json:"message"`
		}
		if len(line) > maxRecord || json.Unmarshal(line, &entry) != nil || entry.ID == "" {
			return fmt.Errorf("invalid Pi entry at line %d", i+2)
		}
		if _, exists := heads[entry.ID]; exists {
			return errors.New("duplicate Pi entry ID")
		}
		parent, exists := heads[entry.Parent]
		if !exists {
			return fmt.Errorf("unknown Pi parent at line %d", i+2)
		}
		if j.head != parent {
			if _, err := j.Recover(); err != nil {
				return err
			}
			if parent != rootID && !j.checkpoint(parent) {
				return errors.New("Pi branch point cannot be represented")
			}
			if err := j.append(Record{Kind: Select, Value: parent}); err != nil {
				return err
			}
			currentModel, thinking, _ = j.ModelSettings()
		}
		start := len(j.entries)
		switch entry.Type {
		case "model_change":
			if _, err := j.Recover(); err != nil {
				return err
			}
			currentModel = entry.Provider + "/" + entry.ModelID
			if err := j.RecordModelSettings(currentModel, thinking, false); err != nil {
				return err
			}
		case "thinking_level_change":
			if _, err := j.Recover(); err != nil {
				return err
			}
			thinking = model.Thinking(entry.Thinking)
			if currentModel != "" {
				if err := j.RecordModelSettings(currentModel, thinking, false); err != nil {
					return err
				}
			}
		case "message":
			if entry.Message.Role == "system" {
				var system struct {
					Message piSystemMessage `json:"message"`
				}
				if err := json.Unmarshal(line, &system); err != nil {
					return err
				}
				if err := j.importPiSystem(system.Message, false); err != nil {
					return fmt.Errorf("Pi system message at line %d: %w", i+2, err)
				}
				break
			}
			if entry.Message.Role == "bashExecution" {
				if _, err := j.Recover(); err != nil {
					return err
				}
				if !entry.Message.Exclude {
					status := model.ToolOK
					if entry.Message.Cancelled {
						status = model.ToolInterrupted
					} else if entry.Message.ExitCode != nil && *entry.Message.ExitCode != 0 {
						status = model.ToolFailed
					}
					if err := (Service{Journal: j}).DirectShell(entry.Message.Command, model.Outcome{Status: status, Output: entry.Message.Output, ExitCode: entry.Message.ExitCode}); err != nil {
						return err
					}
				}
				break
			}
			blocks, reasoning, err := piBlocks(entry.Message.Content)
			if err != nil {
				return fmt.Errorf("Pi message at line %d: %w", i+2, err)
			}
			switch entry.Message.Role {
			case "user", "custom":
				if _, err := j.Recover(); err != nil {
					return err
				}
				if len(blocks) == 0 {
					blocks = []model.Block{{Value: "[Empty imported user message]"}}
				}
				if err := (Service{Journal: j}).BeginBlocks(blocks, j.Header.Workspace); err != nil {
					return err
				}
				messageIDs[entry.ID] = j.head
			case "assistant":
				if !j.pos.running {
					if err := (Service{Journal: j}).Begin("[Imported conversation continuation]", j.Header.Workspace); err != nil {
						return err
					}
				}
				if len(blocks) == 0 {
					blocks = []model.Block{{Value: "[Empty imported assistant response]"}}
				}
				msg := model.Message{Role: model.Assistant, Blocks: blocks, Reasoning: reasoning}
				var usage *model.Usage
				if u := entry.Message.Usage; u != nil {
					usage = &model.Usage{InputTokens: u.Input + u.CacheRead + u.CacheWrite, OutputTokens: u.Output, CacheReadTokens: u.CacheRead, CacheWriteTokens: u.CacheWrite, CacheReported: true}
					usage.TotalTokens = usage.InputTokens + usage.OutputTokens
					if u.Cost != nil {
						cost := u.Cost.Total
						usage.EstimatedCostUSD = &cost
					}
				}
				if err := j.append(Record{Kind: Assistant, Message: &msg, Usage: usage}); err != nil {
					return err
				}
				messageIDs[entry.ID] = j.head
				if j.pos.finished {
					if err := j.append(Record{Kind: End, Value: "succeeded"}); err != nil {
						return err
					}
				}
			case "toolResult":
				text, images := toolResultContent(blocks)
				status := model.ToolOK
				if entry.Message.IsError {
					status = model.ToolFailed
				}
				if !j.pos.intent {
					if err := j.append(Record{Kind: Intent, CallID: entry.Message.ToolCallID}); err != nil {
						return err
					}
				}
				result := model.Outcome{ID: entry.Message.ToolCallID, Name: entry.Message.ToolName, Status: status, Output: text, Images: images, Details: entry.Message.Details, DurationMS: entry.Message.DurationMS}
				if err := j.append(Record{Kind: ToolResult, CallID: result.ID, ToolName: result.Name, Outcome: &result}); err != nil {
					return err
				}
				messageIDs[entry.ID] = j.head
			default:
				return fmt.Errorf("unsupported Pi message role %q", entry.Message.Role)
			}
		case "context_edit":
			var replacement *model.Message
			if !bytes.Equal(bytes.TrimSpace(entry.Replacement), []byte("null")) {
				var edit struct{ Content json.RawMessage }
				if json.Unmarshal(entry.Replacement, &edit) != nil || len(edit.Content) == 0 || string(edit.Content) == "null" {
					return fmt.Errorf("invalid Pi context edit at line %d", i+2)
				}
				blocks, reasoning, err := piBlocks(edit.Content)
				if err != nil {
					return err
				}
				replacement = &model.Message{Blocks: blocks, Reasoning: reasoning}
			}
			if err := j.append(Record{Kind: ContextEdit, TargetID: messageIDs[entry.Target], Message: replacement}); err != nil {
				return fmt.Errorf("Pi context edit at line %d: %w", i+2, err)
			}
		case "compaction":
			firstKept := messageIDs[entry.FirstKept]
			if firstKept == "" && entry.FirstKept != "" && entry.FirstKept != entry.ID {
				firstKept = starts[entry.FirstKept]
				if firstKept == "" && heads[entry.FirstKept] != "" {
					previous := heads[entry.FirstKept]
					for _, record := range j.chain() {
						if record.Parent == previous {
							firstKept = record.ID
							break
						}
					}
				}
			}
			if firstKept == "" && entry.FirstKept != entry.ID {
				return fmt.Errorf("Pi compaction at line %d: cannot resolve firstKeptEntryId %q", i+2, entry.FirstKept)
			}
			if j.pos.intent || j.pos.next < len(j.pos.calls) {
				if _, err := j.Recover(); err != nil {
					return err
				}
			}
			if entry.SystemMessage != nil {
				if err := j.importPiSystem(*entry.SystemMessage, true); err != nil {
					return fmt.Errorf("Pi compaction system message at line %d: %w", i+2, err)
				}
			}
			if err := j.append(Record{Kind: Summary, Compaction: &Compaction{
				Version: 3, FirstKept: firstKept, Text: entry.Summary, Model: currentModel,
			}}); err != nil {
				return fmt.Errorf("Pi compaction at line %d: %w", i+2, err)
			}
		case "branch_summary":
			if _, err := j.Recover(); err != nil {
				return err
			}
			if entry.Summary != "" {
				if err := j.AddBranchSummary(entry.Parent, entry.Summary, nil); err != nil {
					return err
				}
			}
		case "label":
			if _, err := j.Recover(); err != nil {
				return err
			}
			id := messageIDs[entry.Target]
			if id == "" {
				id = heads[entry.Target]
			}
			if id != "" && id != rootID {
				if err := j.LabelEntry(id, entry.Label); err != nil {
					return err
				}
			}
		case "session_info":
			if _, err := j.Recover(); err != nil {
				return err
			}
			if entry.Name != "" {
				if err := j.SetName(entry.Name); err != nil {
					return err
				}
			}
		case "custom_message":
			var custom struct {
				Content json.RawMessage `json:"content"`
			}
			if err := json.Unmarshal(line, &custom); err != nil {
				return err
			}
			blocks, _, err := piBlocks(custom.Content)
			if err != nil {
				return err
			}
			if _, err := j.Recover(); err != nil {
				return err
			}
			if len(blocks) > 0 {
				if err := (Service{Journal: j}).BeginBlocks(blocks, j.Header.Workspace); err != nil {
					return err
				}
				messageIDs[entry.ID] = j.head
			}
		case "usage", "custom": // Provider/extension metadata has no executable effect.
		default:
			return fmt.Errorf("unsupported Pi entry type %q", entry.Type)
		}
		heads[entry.ID] = j.head
		if len(j.entries) > start && j.head != parent {
			starts[entry.ID] = j.entries[start].ID
		}
	}
	return nil
}
