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
	"strings"

	"github.com/jiangbo202/pigo/internal/model"
)

// Import validates and converts in memory, then publishes a new private journal.
// Neither native imports nor Pi imports execute recorded tools.
func (s Store) Import(reader io.Reader, workspace string) (*Journal, error) {
	if !filepath.IsAbs(workspace) {
		return nil, errors.New("import workspace must be absolute")
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxJournal+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxJournal {
		return nil, errors.New("import exceeds 64 MiB")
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
		if err := target.write(rec); err != nil {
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

func (j *Journal) importPi(lines [][]byte) error {
	heads := map[string]string{"": rootID}
	var currentModel string
	var thinking model.Thinking
	for i, line := range lines {
		var entry struct {
			ID       string `json:"id"`
			Parent   string `json:"parentId"`
			Type     string `json:"type"`
			Provider string `json:"provider"`
			ModelID  string `json:"modelId"`
			Thinking string `json:"thinkingLevel"`
			Summary  string `json:"summary"`
			Target   string `json:"targetId"`
			Label    string `json:"label"`
			Name     string `json:"name"`
			Message  struct {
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
		}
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
			case "user", "custom", "system":
				if _, err := j.Recover(); err != nil {
					return err
				}
				if len(blocks) == 0 {
					blocks = []model.Block{{Value: "[Empty imported user message]"}}
				}
				if err := (Service{Journal: j}).BeginBlocks(blocks, j.Header.Workspace); err != nil {
					return err
				}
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
				if j.pos.finished {
					if err := j.append(Record{Kind: End, Value: "succeeded"}); err != nil {
						return err
					}
				}
			case "toolResult":
				var text strings.Builder
				var images []model.Block
				for _, b := range blocks {
					if b.Image != nil {
						images = append(images, b)
					}

					text.WriteString(b.Value)
				}
				status := model.ToolOK
				if entry.Message.IsError {
					status = model.ToolFailed
				}
				if !j.pos.intent {
					if err := j.append(Record{Kind: Intent, CallID: entry.Message.ToolCallID}); err != nil {
						return err
					}
				}
				result := model.Outcome{ID: entry.Message.ToolCallID, Name: entry.Message.ToolName, Status: status, Output: text.String()}
				var attachment *model.Message
				if len(images) > 0 {
					attachment = &model.Message{Role: model.User, Blocks: append([]model.Block{{Value: "Images from imported tool result " + result.Name + " (historical data)"}}, images...)}
				}
				if err := j.append(Record{Kind: ToolResult, CallID: result.ID, ToolName: result.Name, Outcome: &result, Message: attachment}); err != nil {
					return err
				}
			default:
				return fmt.Errorf("unsupported Pi message role %q", entry.Message.Role)
			}
		case "branch_summary", "compaction":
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
			if id := heads[entry.Target]; id != "" && id != rootID {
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
			}
		case "usage", "custom": // Provider/extension metadata has no executable effect.
		default:
			return fmt.Errorf("unsupported Pi entry type %q", entry.Type)
		}
		heads[entry.ID] = j.head
	}
	return nil
}
