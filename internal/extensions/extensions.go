package extensions

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/tools"
)

const Version = 1
const maxFrame = 2 << 20

var ErrBashApproval = errors.New("invalid Bash approval extension")

type Manifest struct {
	ChildModels          bool                  `json:"childModels,omitempty"`
	ID                   string                `json:"id"`
	Version              string                `json:"version"`
	ProtocolMin          int                   `json:"protocolMin"`
	ProtocolMax          int                   `json:"protocolMax"`
	HostContext          bool                  `json:"hostContext,omitempty"`
	TaskInspector        bool                  `json:"taskInspector,omitempty"`
	TaskMessages         bool                  `json:"taskMessages,omitempty"`
	ProjectContext       bool                  `json:"projectContext,omitempty"`
	SessionReview        bool                  `json:"sessionReview,omitempty"`
	ReviewMinTurns       int                   `json:"reviewMinTurns,omitempty"`
	Entry                string                `json:"entry"`
	Tools                []tools.ExtensionTool `json:"tools"`
	BashApprovalPatterns []string              `json:"bashApprovalPatterns,omitempty"`
}

// HostContext identifies the dispatching session. It does not contain credentials
// or the conversation. Extensions must opt in via their manifest.
type HostContext struct {
	OpenChildModel func() string `json:"-"`
	ModelSocket    string        `json:"model_socket,omitempty"`
	Workspace      string        `json:"workspace"`
	Model          string        `json:"model"`
	SessionID      string        `json:"session_id"`
	StatusPath     string        `json:"status_path,omitempty"`
	TaskPath       string        `json:"task_path,omitempty"`
	ReviewPath     string        `json:"review_path,omitempty"`
	Capabilities   []string      `json:"capabilities,omitempty"`
	AgentDir       string        `json:"-"`
	Pigo           string        `json:"pigo,omitempty"`
	Thinking       string        `json:"thinking,omitempty"`
	Fast           bool          `json:"fast,omitempty"`
}

type hostContextKey struct{}

func StatusPath(agentDir, extensionID, sessionID string) string {
	if agentDir == "" || !resources.Name.MatchString(extensionID) || !resources.Name.MatchString(sessionID) {
		return ""
	}
	return filepath.Join(agentDir, "extension-status", extensionID, sessionID+".json")
}

func TaskPath(agentDir, extensionID, sessionID string) string {
	path := StatusPath(agentDir, extensionID, sessionID)
	if path == "" {
		return ""
	}
	return strings.TrimSuffix(path, ".json") + ".tasks.json"
}

func WithHostContext(ctx context.Context, value HostContext) context.Context {
	return context.WithValue(ctx, hostContextKey{}, value)
}

type Extension struct {
	Manifest
	Item                 resources.Item
	Executable           string
	bashApprovalPatterns []*regexp.Regexp
}

func Load(item resources.Item) (Extension, error) {
	var m Manifest
	data, err := item.Read()
	if err != nil {
		return Extension{}, err
	}
	if err := json.Unmarshal(data, &m); err != nil || m.ID != item.Name || m.Version == "" || len(m.Version) > 48 || len(m.Tools) > 32 {
		return Extension{}, errors.New("invalid extension manifest")
	}
	if m.ProtocolMin > Version || m.ProtocolMax < Version || m.ProtocolMin < 1 {
		return Extension{}, errors.New("extension host protocol version is incompatible")
	}
	if (m.TaskInspector || m.TaskMessages || m.ChildModels) && (!m.HostContext || m.BashApprovalPatterns != nil) {
		return Extension{}, errors.New("session tasks require an executable extension with host context")
	}
	if (m.ProjectContext || m.SessionReview) && (!m.HostContext || m.BashApprovalPatterns != nil) {
		return Extension{}, errors.New("project context and session review require an executable extension with host context")
	}
	if m.ReviewMinTurns < 0 || m.ReviewMinTurns > MaxReviewTurns || (m.ReviewMinTurns != 0 && !m.SessionReview) {
		return Extension{}, fmt.Errorf("reviewMinTurns requires sessionReview and must be between 1 and %d when set", MaxReviewTurns)
	}
	if m.BashApprovalPatterns != nil {
		if len(m.BashApprovalPatterns) == 0 || len(m.BashApprovalPatterns) > 32 || len(m.Tools) != 0 || m.Entry != "" {
			return Extension{}, ErrBashApproval
		}
		var patterns []*regexp.Regexp
		for index, pattern := range m.BashApprovalPatterns {
			compiled, err := regexp.Compile(pattern)
			if err != nil || pattern == "" {
				return Extension{}, fmt.Errorf("%w: invalid regular expression at position %d", ErrBashApproval, index+1)
			}
			patterns = append(patterns, compiled)
		}
		return Extension{Manifest: m, Item: item, bashApprovalPatterns: patterns}, nil
	}
	if len(m.Tools) == 0 {
		return Extension{}, errors.New("invalid extension manifest")
	}
	executable, err := item.Executable(m.Entry)
	if err != nil {
		return Extension{}, err
	}
	return Extension{Manifest: m, Item: item, Executable: executable}, nil
}

func (e Extension) Probe(ctx context.Context) error {
	_, _, err := e.ProbeProject(ctx, "")
	return err
}

const MaxProjectContextBytes = 2048

// ProbeProject can read optional project context during the usual handshake.
// A context failure does not prevent the caller from registering working tools.
func (e Extension) ProbeProject(ctx context.Context, workspace string) (text string, contextErr, probeErr error) {
	if len(e.bashApprovalPatterns) != 0 {
		if err := e.Item.VerifyCode(); err != nil {
			return "", nil, fmt.Errorf("%w: %w", ErrBashApproval, err)
		}
		return "", nil, nil
	}
	conn, err := e.start(ctx)
	if err != nil {
		return "", nil, err
	}
	defer conn.close()
	if err := conn.handshake(ctx, e.ID); err != nil {
		return "", nil, err
	}
	if e.ProjectContext && workspace != "" {
		readCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		params := map[string]string{"workspace": workspace}
		var result struct {
			Text string `json:"text"`
		}
		contextErr = conn.rpc(readCtx, request{ID: 2, Method: "context/project", Params: params}, &result)
		if contextErr == nil {
			if len(result.Text) > MaxProjectContextBytes || strings.ContainsFunc(result.Text, func(r rune) bool {
				return unicode.IsControl(r) && r != '\n' && r != '\t'
			}) {
				contextErr = errors.New("extension returned invalid project context")
			} else {
				text = strings.TrimSpace(result.Text)
			}
		}
	}
	conn.shutdown()
	return text, contextErr, nil
}

// InspectTask requests read-only detail for a task in the active session.
func (e Extension) InspectTask(ctx context.Context, sessionID, taskID string) (string, error) {
	if !e.TaskInspector || !e.Item.AutoStart || !resources.Name.MatchString(sessionID) || !resources.Name.MatchString(taskID) {
		return "", errors.New("extension task details unavailable")
	}
	ctx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	conn, err := e.start(ctx)
	if err != nil {
		return "", err
	}
	defer conn.close()
	if err := conn.handshake(ctx, e.ID); err != nil {
		return "", err
	}
	var result struct {
		Text string `json:"text"`
	}
	params := map[string]string{"session_id": sessionID, "task_id": taskID}
	if err := conn.rpc(ctx, request{ID: 2, Method: "task/inspect", Params: params}, &result); err != nil {
		return "", err
	}
	if strings.TrimSpace(result.Text) == "" || len(result.Text) > 16<<10 {
		return "", errors.New("extension returned invalid task details")
	}
	conn.shutdown()
	return result.Text, nil
}

func (e Extension) Register(r *tools.Registry) error {
	if len(e.bashApprovalPatterns) != 0 {
		r.AddBashApprovalPatterns(e.bashApprovalPatterns)
		return nil
	}
	items := make([]tools.ExtensionTool, 0, len(e.Tools))
	for _, entry := range e.Tools {
		local := entry.Name
		entry.Name = e.ID + "__" + local
		entry.Run = func(ctx context.Context, args json.RawMessage) model.Outcome { return e.call(ctx, local, args) }
		items = append(items, entry)
	}
	if err := r.AddTools(items); err != nil {
		return fmt.Errorf("extension %s: %w", e.ID, err)
	}
	return nil
}

type request struct {
	ID     int    `json:"id,omitempty"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type response struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code string `json:"code"`
	} `json:"error"`
}

type process struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     io.ReadCloser
	dir     string
	lines   <-chan response
	stopped chan struct{}
}

// Only approved user packages with task reporting may outlive a tool call.
func (e Extension) backgroundWorker() bool {
	return e.Item.AutoStart && strings.HasPrefix(e.Item.Origin, "package ") && e.TaskMessages && e.TaskInspector
}

func (e Extension) start(ctx context.Context) (*process, error) {
	if e.Item.AutoStart && (e.ProjectContext || e.SessionReview || e.ChildModels || e.backgroundWorker()) {
		if err := e.Item.VerifyActivation(); err != nil {
			return nil, err
		}
	}
	if err := e.Item.VerifyCode(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "pigo-extension-")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(e.Executable)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.Stderr = io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		os.RemoveAll(dir)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		os.RemoveAll(dir)
		return nil, fmt.Errorf("could not start extension %s", e.ID)
	}
	lines := make(chan response, 1)
	conn := &process{cmd: cmd, in: in, out: out, dir: dir, lines: lines, stopped: make(chan struct{})}
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 4096), maxFrame)
		for scanner.Scan() {
			var item response
			if json.Unmarshal(scanner.Bytes(), &item) != nil || item.ID < 0 || (item.ID == 0 && item.Method == "") {
				return
			}
			select {
			case lines <- item:
			case <-conn.stopped:
				return
			}
		}
	}()
	return conn, nil
}

func (p *process) send(ctx context.Context, req request) error {
	done := make(chan error, 1)
	go func() { done <- json.NewEncoder(p.in).Encode(req) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if err != nil {
			return errors.New("extension input closed")
		}
		return nil
	}
}

func (p *process) rpc(ctx context.Context, req request, dst any) error {
	return p.rpcWithProgress(ctx, req, dst, false)
}

func (p *process) rpcWithProgress(ctx context.Context, req request, dst any, progress bool) error {
	if err := p.send(ctx, req); err != nil {
		return err
	}
	updates := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case item, ok := <-p.lines:
			if !ok {
				return errors.New("extension exited or sent an invalid response")
			}
			if item.ID == 0 && progress && item.Method == "tool/progress" {
				updates++
				var update struct {
					RequestID int    `json:"request_id"`
					Text      string `json:"text"`
				}
				if updates > 64 || json.Unmarshal(item.Params, &update) != nil || update.RequestID != req.ID ||
					len(update.Text) > 512 || strings.TrimSpace(update.Text) == "" || strings.ContainsFunc(update.Text, unicode.IsControl) {
					return errors.New("extension returned invalid tool progress")
				}
				if err := tools.ReportProgress(ctx, update.Text); err != nil {
					return err
				}
				continue
			}
			if item.ID != req.ID || item.Method != "" || item.Error != nil || len(item.Result) == 0 || json.Unmarshal(item.Result, dst) != nil {
				return errors.New("extension returned a mismatched or failed response")
			}
			return nil
		}
	}
}

func (p *process) handshake(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var result struct {
		Version int    `json:"protocol_version"`
		ID      string `json:"extension_id"`
	}
	if err := p.rpc(ctx, request{ID: 1, Method: "initialize", Params: map[string]int{"protocol_version": Version}}, &result); err != nil {
		return err
	}
	if result.Version != Version || result.ID != id {
		return errors.New("extension handshake ID or version mismatch")
	}
	return nil
}

func (p *process) close() {
	close(p.stopped)
	_ = p.in.Close()
	_ = p.out.Close()
	reaped := make(chan struct{})
	go func() {
		_ = p.cmd.Wait()
		close(reaped)
	}()
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-reaped:
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	case <-timer.C:
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		<-reaped
	}
	_ = os.RemoveAll(p.dir)
}

func (p *process) shutdown() {
	ctx, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	_ = p.send(ctx, request{Method: "shutdown"})
}

func (e Extension) call(ctx context.Context, name string, args json.RawMessage) model.Outcome {
	fail := func(err error) model.Outcome {
		status := model.ToolFailed
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			status = model.ToolInterrupted
		}
		return model.Outcome{Status: status, Output: "extension " + e.ID + ": " + err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	p, err := e.start(ctx)
	if err != nil {
		return fail(err)
	}
	defer p.close()
	if err := p.handshake(ctx, e.ID); err != nil {
		return fail(err)
	}
	var out model.Outcome
	params := struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Host      *HostContext    `json:"host,omitempty"`
	}{Name: name, Arguments: args}
	if e.HostContext {
		if host, ok := ctx.Value(hostContextKey{}).(HostContext); ok {
			host.Capabilities = []string{"tool_progress", "child_session_rpc"}
			if !e.Item.AutoStart || !strings.HasPrefix(e.Item.Origin, "package ") || !e.ChildModels {
				host.Pigo, host.Thinking, host.Fast = "", "", false
			}
			if e.Item.AutoStart {
				if host.Pigo != "" && host.AgentDir != "" {
					host.Capabilities = append(host.Capabilities, "child_model_profile")
					if host.OpenChildModel != nil {
						host.ModelSocket = host.OpenChildModel()
					}
				}
				host.StatusPath = StatusPath(host.AgentDir, e.ID, host.SessionID)
				host.TaskPath = TaskPath(host.AgentDir, e.ID, host.SessionID)
				if e.SessionReview {
					host.ReviewPath = reviewPath(host.AgentDir, e.ID, host.Workspace)
				}
				if e.backgroundWorker() {
					host.Capabilities = append(host.Capabilities, "background_worker")
				}
				if e.TaskMessages {
					host.Capabilities = append(host.Capabilities, "task_messages", "task_steering")
				}
			}
			params.Host = &host
		}
	}
	if err := p.rpcWithProgress(ctx, request{ID: 2, Method: "tool/call", Params: params}, &out, params.Host != nil); err != nil {
		if ctx.Err() != nil {
			notify, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
			_ = p.send(notify, request{Method: "cancel", Params: map[string]int{"request_id": 2}})
			stop()
		}
		return fail(err)
	}
	if out.Status != model.ToolOK && out.Status != model.ToolFailed {
		return fail(errors.New("invalid tool result status"))
	}
	if len(out.Output) > 16<<10 {
		out.Output = strings.ToValidUTF8(out.Output[:16<<10], "?")
		out.Truncated = true
	}
	p.shutdown()
	return out
}
