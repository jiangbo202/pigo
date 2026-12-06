package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/extensions"
	"github.com/jiangbo202/pigo/internal/resources"
)

type extensionStatusTick struct{}

type extensionTaskDetail struct {
	sessionID string
	text      string
}

const extensionPanelCommand = "/extension-tasks"

func (m *screen) extensionStatusTick() tea.Cmd {
	if len(m.extensionStatusIDs) == 0 {
		return nil
	}
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return extensionStatusTick{} })
}

func statusExtensions(catalog resources.Catalog) []string {
	var ids []string
	for _, item := range catalog.Items {
		if item.AutoStart {
			if extension, err := extensions.Load(item); err == nil && extension.HostContext && extension.Item.VerifyCode() == nil {
				ids = append(ids, item.Name)
			}
		}
	}
	return ids
}

func readExtensionStatus(agentDir, sessionID string, ids []string) string {
	root, err := os.OpenRoot(agentDir)
	if err != nil {
		return ""
	}
	defer root.Close()

	var status []string
	for _, id := range ids {
		var snapshot struct{ Queued, Running, Finished int }
		path := extensions.StatusPath(agentDir, id, sessionID)
		if !readExtensionSnapshot(root, agentDir, path, 1024, &snapshot) ||
			snapshot.Queued < 0 || snapshot.Running < 0 || snapshot.Finished < 0 ||
			snapshot.Queued > 10000 || snapshot.Running > 10000 || snapshot.Finished > 10000 ||
			snapshot.Queued+snapshot.Running+snapshot.Finished == 0 {
			continue
		}
		status = append(status, fmt.Sprintf("%s: %d queued, %d running, %d finished", id, snapshot.Queued, snapshot.Running, snapshot.Finished))
	}
	return strings.Join(status, "  ·  ")
}

func readExtensionSnapshot(root *os.Root, agentDir, path string, limit int64, dst any) bool {
	if path == "" {
		return false
	}
	relative, err := filepath.Rel(agentDir, path)
	if err != nil || !filepath.IsLocal(relative) {
		return false
	}
	file, err := root.OpenFile(relative, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	return err == nil && int64(len(data)) <= limit && json.Unmarshal(data, dst) == nil
}

type extensionTask struct {
	ID          string `json:"id"`
	Label       string `json:"label,omitempty"`
	State       string `json:"state"`
	CompletedAt int64  `json:"completed_at_ms,omitempty"`
	Delivery    string `json:"delivery,omitempty"`
	Completion  string `json:"completion,omitempty"`
}

type extensionTaskItems struct {
	labels    []string
	ids       map[string]string
	completed map[string]int64
	messages  []extensionMessage
}

type extensionTaskNotice struct {
	sessionID string
	since     time.Time
	seen      map[string]int64
	attempted map[string]bool
	text      string
	expires   time.Time
}

func (m *screen) extensionTaskItems() extensionTaskItems {
	items := extensionTaskItems{ids: map[string]string{}, completed: map[string]int64{}}
	sessionID := m.extensionSessionID()
	if sessionID == "" || len(m.extensionStatusIDs) == 0 {
		return items
	}
	root, err := os.OpenRoot(m.run.agentDir)
	if err != nil {
		return items
	}
	defer root.Close()
	now := time.Now().UnixMilli()
	for _, id := range m.extensionStatusIDs {
		path := extensions.TaskPath(m.run.agentDir, id, sessionID)
		var tasks []extensionTask
		if !readExtensionSnapshot(root, m.run.agentDir, path, 32<<10, &tasks) || len(tasks) > 100 {
			continue
		}
		seen := map[string]bool{}
		for _, task := range tasks {
			if !resources.Name.MatchString(task.ID) || !resources.Name.MatchString(task.State) ||
				len(task.Label) > 128 || seen[task.ID] {
				continue
			}
			seen[task.ID] = true
			label := id + " · " + task.State + " · " + task.ID
			if text := terminalText(strings.Join(strings.Fields(task.Label), " ")); text != "" {
				label = id + " · " + task.State + " · " + text + " · " + task.ID
			}
			key := id + "/" + task.ID
			items.labels = append(items.labels, label)
			items.ids[label] = key
			if task.CompletedAt > 0 && task.CompletedAt <= now {
				items.completed[key] = task.CompletedAt
				if task.Delivery == "steer" || task.Delivery == "follow_up" || task.Delivery == "append" {
					text := fmt.Sprintf("Extension %s reports task %s: %s.", id, task.ID, task.State)
					if task.Completion != "" && len(task.Completion) <= 512 {
						text += "\n" + terminalText(task.Completion)
					}
					items.messages = append(items.messages, extensionMessage{
						id: key, delivery: task.Delivery,
						text: text,
					})
				}
			}
		}
	}
	return items
}

func (m *screen) openExtensionTasks() tea.Cmd {
	items := m.extensionTaskItems()
	cmd := m.openPicker(extensionPanelCommand, items.labels, "")
	m.preferences.values = items.ids
	return cmd
}

func (m *screen) inspectExtensionTask(key string) tea.Cmd {
	id, task, ok := strings.Cut(key, "/")
	if !ok || m.active == nil {
		return nil
	}
	sessionID := m.active.Header.ID
	catalog, ctx := m.run.resources, m.ctx
	m.preferences = nil
	return func() tea.Msg {
		detail := extensionTaskDetail{sessionID: sessionID}
		item, err := catalog.Find("extensions", id)
		if err == nil {
			var extension extensions.Extension
			extension, err = extensions.Load(item)
			if err == nil {
				detail.text, err = extension.InspectTask(ctx, sessionID, task)
			}
		}
		if err != nil {
			detail.text = "Extension task details unavailable: " + err.Error()
		}
		return detail
	}
}

func (m *screen) extensionSessionID() string {
	if m.extensionRunSession != "" {
		return m.extensionRunSession
	}
	if m.active != nil {
		return m.active.Header.ID
	}
	return ""
}

func (m *screen) resetExtensionTaskNotice() {
	m.extensionTaskNotice = extensionTaskNotice{sessionID: m.extensionSessionID(), since: time.Now(), seen: map[string]int64{}, attempted: map[string]bool{}}
}

func (m *screen) refreshExtensionTasks() tea.Cmd {
	if m.extensionTaskNotice.sessionID != m.extensionSessionID() {
		m.resetExtensionTaskNotice()
	}
	items := m.extensionTaskItems()
	notice := &m.extensionTaskNotice
	now := time.Now()
	var completions int
	for id, completed := range items.completed {
		if completed >= notice.since.UnixMilli() && completed <= now.UnixMilli() && notice.seen[id] != completed {
			notice.seen[id] = completed
			completions++
		}
	}
	if completions != 0 {
		notice.text = fmt.Sprintf("Extension tasks completed: %d · %s", completions, extensionPanelCommand)
		notice.expires = now.Add(8 * time.Second)
	}
	p := m.preferences
	if p == nil || p.command != extensionPanelCommand {
		return m.dispatchExtensionMessages(items.messages)
	}
	var selected string
	before := p.matches()
	if p.selected < len(before) {
		selected = p.values[before[p.selected]]
	}
	p.items, p.values = items.labels, items.ids
	after := p.matches()
	p.selected = max(0, min(p.selected, len(after)-1))
	if index := slices.IndexFunc(after, func(label string) bool { return p.values[label] == selected }); index >= 0 {
		p.selected = index
	}
	return m.dispatchExtensionMessages(items.messages)
}
