package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

const rpcVersion = 1
const rpcMaxInput = 1 << 20

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcFrame struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Result any             `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
	Method string          `json:"method,omitempty"`
	Params any             `json:"params,omitempty"`
}

type rpcError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type rpcApproval struct {
	ID      string          `json:"approval_id"`
	Name    string          `json:"tool"`
	Preview string          `json:"preview"`
	CallID  string          `json:"tool_call_id"`
	Ticket  json.RawMessage `json:"request_id"`
	answer  chan bool
	ctx     context.Context
}

type rpcUpdate struct {
	event        *jsonEvent
	approval     *rpcApproval
	exit         *int
	journal      *session.Journal
	operation    string
	operationErr error
	draft        session.Draft
	worker       *invocation
}

func (r invocation) rpc(parent context.Context, active *session.Journal) int {
	if r.Input == nil {
		return r.fail(exitUsage, errors.New("RPC requires stdin"))
	}
	ctx, stop := context.WithCancel(parent)
	defer stop()
	r.reviewContext = ctx
	defer func() {
		if active != nil {
			active.Close()
		}
	}()
	requests, readFailure := readRPC(ctx, r.Input)
	output := make(chan rpcFrame, 16)
	written := make(chan error, 1)
	go func() {
		encoder := json.NewEncoder(r.Output)
		encoder.SetEscapeHTML(false)
		for frame := range output {
			if err := encoder.Encode(frame); err != nil {
				written <- err
				stop()
				return
			}
		}
		written <- nil
	}()
	defer func() {
		close(output)
		select {
		case <-written:
		case <-time.After(250 * time.Millisecond):
		}
	}()
	send := func(frame rpcFrame) bool {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case output <- frame:
			return true
		case <-ctx.Done():
			return false
		case <-timer.C:
			stop()
			return false
		}
	}
	methodError := func(id json.RawMessage, code, message string) bool {
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		return send(rpcFrame{ID: id, Error: &rpcError{Code: code, Message: terminalText(message)}})
	}
	success := func(id json.RawMessage, result any) bool { return send(rpcFrame{ID: id, Result: result}) }
	updates := make(chan rpcUpdate, 16)
	pending := &messageQueue{}
	queues := map[string]*messageQueue{}
	if active != nil {
		queues[active.Header.ID] = pending
	}
	r.pending = pending
	var draftImages []model.Block
	var busy context.CancelFunc
	var approval *rpcApproval
	var ticket json.RawMessage
	var history []jsonEvent
	var runText rpcRunText
	var currentRun, sessionID string
	var terminal *jsonEvent
	var seq int
	initialized := false
	closing := false
	canceling := false
	branchInProgress := false
	defer func() {
		if busy != nil {
			busy()
			for update := range updates {
				if update.exit != nil {
					active = update.journal
					break
				}
			}
		}
	}()
	resetRun := func() {
		history, seq, currentRun, terminal = nil, 0, "", nil
		runText = rpcRunText{}
	}
	selectQueue := func(previous, id string) {
		if previous != "" && len(pending.snapshot()) == 0 {
			delete(queues, previous)
		}
		pending = queues[id]
		if pending == nil {
			pending = &messageQueue{}
			queues[id] = pending
		}
		r.pending = pending
	}
	start := func(req rpcRequest, prompt string, images []model.Block) {
		runCtx, cancel := context.WithCancel(ctx)
		busy = cancel
		canceling = false
		ticket = req.ID
		approval = nil
		resetRun()
		if active != nil {
			sessionID = active.Header.ID
		} else {
			sessionID = ""
		}
		initial := active
		worker := r
		worker.Output = io.Discard
		begin := time.Now()
		secrets := r.secrets("", "")
		worker.observer = func(_ context.Context, event agent.Event) error {
			wire := eventRecord(event, secrets, time.Since(begin))
			select {
			case updates <- rpcUpdate{event: &wire}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		go func() {
			result := worker.runPromptWithAttachments(runCtx, &initial, prompt, false, func(ctx context.Context, call model.ToolCall, preview string) (bool, error) {
				wait := &rpcApproval{ID: rand.Text(), Name: redact(call.Name, secrets), Preview: redact(preview, secrets), CallID: redact(call.ID, secrets), Ticket: req.ID, answer: make(chan bool, 1), ctx: ctx}
				select {
				case updates <- rpcUpdate{approval: wait}:
				case <-ctx.Done():
					return false, ctx.Err()
				}
				select {
				case accepted := <-wait.answer:
					return accepted, nil
				case <-ctx.Done():
					return false, ctx.Err()
				}
			}, images)
			updates <- rpcUpdate{exit: &result, journal: initial}
		}()
	}
	for {
		select {
		case <-ctx.Done():
			return exitCanceled
		case failure := <-readFailure:
			if failure != nil {
				methodError(nil, "invalid_frame", failure.Error())
				return exitUsage
			}
			readFailure = nil
		case update := <-updates:
			switch {
			case update.event != nil:
				event := *update.event
				currentRun, sessionID, seq = event.RunID, event.SessionID, event.Seq
				runText.observe(event)
				if len(history) == 64 {
					copy(history, history[1:])
					history = history[:63]
				}
				history = append(history, event)
				if event.Type == agent.RunFinished {
					terminal = &event
					continue
				}
				if !send(rpcFrame{Method: "run/event", Params: struct {
					RequestID json.RawMessage `json:"request_id"`
					Event     jsonEvent       `json:"event"`
				}{ticket, event}}) {
					return exitRun
				}
			case update.approval != nil:
				if canceling || closing {
					continue
				}
				approval = update.approval
				if !send(rpcFrame{Method: "tool/confirmation", Params: approval}) {
					return exitRun
				}
			case update.exit != nil:
				busy()
				busy = nil
				approval = nil
				active = update.journal
				if update.worker != nil {
					r.modelOverride = update.worker.modelOverride
					r.thinkingOverride = update.worker.thinkingOverride
					r.fastOverride = update.worker.fastOverride
				}
				if update.operation != "" {
					branchInProgress = false
					state := map[string]any{"request_id": ticket, "operation": update.operation, "completed": update.operationErr == nil}
					if active != nil {
						state["session_id"] = active.Header.ID
						state["head"] = active.Head()
					}
					if update.operationErr != nil {
						state["error"] = terminalText(update.operationErr.Error())
					} else {
						resetRun()
						draftImages = update.draft.Images
						state["draft"], state["draft_image_count"] = update.draft.Text, len(draftImages)
					}
					send(rpcFrame{Method: "session/operation", Params: state})
				}
				if active != nil {
					sessionID = active.Header.ID
					queues[sessionID] = pending
				}
				if terminal != nil {
					if !send(rpcFrame{Method: "run/event", Params: struct {
						RequestID json.RawMessage `json:"request_id"`
						Event     jsonEvent       `json:"event"`
					}{ticket, *terminal}}) {
						return exitRun
					}
					terminal = nil
				}
				if update.operation == "" && *update.exit != exitOK && seq == 0 {
					if !send(rpcFrame{Method: "run/rejected", Params: map[string]any{"request_id": ticket, "exit_code": *update.exit}}) {
						return exitRun
					}
				}
				if closing {
					return exitOK
				}
				if !canceling && update.operation == "" {
					next := pending.take("follow-up", r.settings.FollowUpMode == "all")
					if len(next) > 0 {
						start(rpcRequest{ID: json.RawMessage(fmt.Sprintf("%q", "queued-"+next[0].ID))}, queueText(next), nil)
						continue
					}
				}
				if active != nil && !send(rpcFrame{Method: "session/idle", Params: map[string]any{
					"request_id": ticket, "session_id": sessionID, "run_id": currentRun,
					"pending_count": len(pending.snapshot()),
				}}) {
					return exitRun
				}
			}
		case request, ok := <-requests:
			if !ok {
				return exitOK
			}
			req, err := parseRPC(request)
			if err != nil {
				if !methodError(nil, "invalid_request", err.Error()) {
					return exitRun
				}
				continue
			}
			if closing {
				methodError(req.ID, "shutting_down", "RPC is shutting down")
				continue
			}
			if !initialized && req.Method != "initialize" && req.Method != "shutdown" {
				methodError(req.ID, "not_initialized", "send initialize first")
				continue
			}
			if busy != nil {
				switch req.Method {
				case "prompt", "session/resume":
					methodError(req.ID, "busy", "a prompt is already running")
					continue
				case "model/set", "session/tree", "session/context_edit", "session/branch", "session/fork", "session/label":
					methodError(req.ID, "busy", "wait for the current task")
					continue
				}
			}
			switch req.Method {
			case "initialize":
				var params struct {
					Version int `json:"protocol_version"`
				}
				if !rpcParams(req.Params, &params) || params.Version != rpcVersion {
					methodError(req.ID, "incompatible_version", "supported RPC protocol version is 1")
					continue
				}
				if initialized {
					methodError(req.ID, "already_initialized", "already initialized")
					continue
				}
				initialized = true
				success(req.ID, map[string]any{"protocol_version": rpcVersion, "version": Version, "commit": Commit,
					"capabilities": []string{"prompt", "steer", "follow_up", "queue/add", "queue/mode", "queue/list", "queue/update", "queue/delete", "model/list", "model/set", "session/tree", "session/branch", "session/fork", "session/label", "session/context_edit", "cancel", "session/list", "session/resume", "session/snapshot", "session/snapshot/run_text", "session/idle", "tool/approve", "tool/deny", "shutdown"}})
			case "prompt":
				var params struct {
					Text           string `json:"text"`
					UseDraftImages bool   `json:"use_draft_images"`
				}
				if !rpcParams(req.Params, &params) || (strings.TrimSpace(params.Text) == "" && !params.UseDraftImages) || len(params.Text) > 512<<10 {
					methodError(req.ID, "invalid_params", "provide non-empty prompt text of at most 512 KiB")
					continue
				}
				var images []model.Block
				if params.UseDraftImages {
					if len(draftImages) == 0 {
						methodError(req.ID, "invalid_params", "no images in the restored draft")
						continue
					}
					images = draftImages
				}
				if !success(req.ID, map[string]bool{"accepted": true}) {
					return exitRun
				}
				draftImages = nil
				start(req, params.Text, images)
			case "steer", "follow_up", "queue/add":
				var params struct {
					Text string `json:"text"`
					Kind string `json:"kind"`
				}
				if !rpcParams(req.Params, &params) {
					methodError(req.ID, "invalid_params", "provide text and kind")
					continue
				}
				if req.Method == "steer" {
					params.Kind = "steering"
				}
				if req.Method == "follow_up" || params.Kind == "" {
					params.Kind = "follow-up"
				}
				if busy == nil || canceling || branchInProgress {
					methodError(req.ID, "not_running", "queue messages while a prompt is running")
					continue
				}
				id, err := pending.add(params.Kind, params.Text)
				if err != nil {
					methodError(req.ID, "queue_error", err.Error())
					continue
				}
				success(req.ID, map[string]string{"id": id, "kind": params.Kind})
			case "queue/mode":
				var params struct {
					Steering string `json:"steering"`
					FollowUp string `json:"follow_up"`
				}
				if !rpcParams(req.Params, &params) {
					methodError(req.ID, "invalid_params", "invalid queue mode")
					continue
				}
				valid := func(value string) bool { return value == "" || value == "all" || value == "one-at-a-time" }
				if !valid(params.Steering) || !valid(params.FollowUp) {
					methodError(req.ID, "invalid_params", "mode must be all or one-at-a-time")
					continue
				}
				if busy != nil {
					methodError(req.ID, "busy", "wait for the current task")
					continue
				}
				if params.Steering != "" {
					r.settings.SteeringMode = params.Steering
				}
				if params.FollowUp != "" {
					r.settings.FollowUpMode = params.FollowUp
				}
				success(req.ID, map[string]string{"steering": r.settings.SteeringMode, "follow_up": r.settings.FollowUpMode})
			case "queue/list":
				success(req.ID, pending.snapshot())
			case "queue/update", "queue/delete":
				var params struct {
					ID   string `json:"id"`
					Text string `json:"text"`
				}
				if !rpcParams(req.Params, &params) {
					methodError(req.ID, "invalid_params", "provide message id")
					continue
				}
				_, err := pending.change(params.ID, params.Text, req.Method == "queue/delete")
				if err != nil {
					methodError(req.ID, "queue_error", err.Error())
					continue
				}
				success(req.ID, map[string]bool{"updated": true})
			case "model/list":
				rows := make([]map[string]any, 0)
				for _, entry := range r.Models.Catalog() {
					controls := entry.Model.Controls()
					rows = append(rows, map[string]any{"model": entry.Name, "protocol": entry.Protocol, "context_tokens": entry.Model.ContextTokens, "max_output_tokens": entry.Model.MaxOutputTokens, "tools": entry.Model.SupportsTools, "images": entry.Model.SupportsImages, "thinking_levels": controls.ThinkingLevels, "fast_mode": controls.FastMode})
				}
				success(req.ID, rows)
			case "model/set":
				var params struct {
					Model    string         `json:"model"`
					Thinking model.Thinking `json:"thinking"`
					Fast     *bool          `json:"fast"`
				}
				if !rpcParams(req.Params, &params) {
					methodError(req.ID, "invalid_params", "provide model")
					continue
				}
				selection, err := r.Models.Lookup(params.Model)
				if err != nil {
					methodError(req.ID, "model_error", err.Error())
					continue
				}
				candidate := r
				candidate.thinkingOverride = params.Thinking
				candidate.fastOverride = params.Fast
				if err := candidate.validateModelOptions(params.Model, selection.Model); err != nil {
					methodError(req.ID, "model_error", err.Error())
					continue
				}
				thinking, fast := candidate.modelOptions(nil, params.Model, selection.Model)
				if active != nil {
					if err := active.RecordModelSettings(params.Model, thinking, fast); err != nil {
						methodError(req.ID, "session_error", err.Error())
						continue
					}
				}
				r.modelOverride = params.Model
				r.thinkingOverride = params.Thinking
				r.fastOverride = params.Fast
				success(req.ID, map[string]any{"model": params.Model, "thinking": thinking, "fast": fast})
			case "session/tree":
				var params struct {
					Filter string `json:"filter"`
				}
				if !rpcParams(req.Params, &params) {
					methodError(req.ID, "invalid_params", "invalid filter")
					continue
				}
				if active == nil {
					success(req.ID, []session.TreeEntry{})
					continue
				}
				tree := active.Tree(params.Filter)
				secrets := r.secrets("", "")
				for i := range tree {
					tree[i].Text = redact(tree[i].Text, secrets)
					tree[i].Label = redact(tree[i].Label, secrets)
				}
				success(req.ID, tree)
			case "session/context_edit":
				var params struct {
					ID   string          `json:"id"`
					Text json.RawMessage `json:"text"`
				}
				if !rpcParams(req.Params, &params) || active == nil || params.ID == "" || len(params.Text) == 0 {
					methodError(req.ID, "invalid_params", "provide a message id and text or null in an active session")
					continue
				}
				var text *string
				if json.Unmarshal(params.Text, &text) != nil {
					methodError(req.ID, "invalid_params", "text must be a string or null")
					continue
				}
				if err := r.editContext(active, params.ID, text); err != nil {
					methodError(req.ID, "session_error", err.Error())
					continue
				}
				success(req.ID, map[string]string{"session_id": active.Header.ID, "head": active.Head()})
			case "session/branch", "session/fork", "session/label":
				var params struct {
					ID      string `json:"id"`
					Label   string `json:"label"`
					Summary bool   `json:"summary"`
				}
				if !rpcParams(req.Params, &params) || active == nil || strings.TrimSpace(params.ID) == "" {
					methodError(req.ID, "invalid_params", "provide a message id in an active session")
					continue
				}
				if req.Method == "session/branch" && params.Summary {
					if !success(req.ID, map[string]bool{"accepted": true}) {
						return exitRun
					}
					runCtx, cancel := context.WithCancel(ctx)
					busy = cancel
					canceling = false
					ticket = req.ID
					branchInProgress = true
					initial := active
					worker := r
					worker.Output = io.Discard
					worker.Diagnostics = io.Discard
					go func() {
						draft, err := worker.navigateTree(runCtx, &initial, params.ID, true)
						code := exitOK
						if err != nil {
							code = exitRun
						}
						updates <- rpcUpdate{exit: &code, journal: initial, operation: "session/branch", operationErr: err, draft: draft, worker: &worker}
					}()
					continue
				}
				var err error
				var draft session.Draft
				oldHead, oldSession := active.Head(), active.Header.ID
				switch req.Method {
				case "session/label":
					err = active.LabelEntry(params.ID, params.Label)
				case "session/branch":
					draft, err = r.navigateTree(ctx, &active, params.ID, false)
				case "session/fork":
					draft, err = r.copySession(&active, "fork", strings.TrimSpace(params.ID))
				}
				if err != nil {
					methodError(req.ID, "session_error", err.Error())
					continue
				}
				sessionID = active.Header.ID
				if sessionID != oldSession {
					selectQueue(oldSession, sessionID)
				}
				if sessionID != oldSession || active.Head() != oldHead {
					resetRun()
					draftImages = nil
				}
				if !draft.Empty() {
					draftImages = draft.Images
				}
				success(req.ID, map[string]any{"session_id": sessionID, "head": active.Head(), "draft": draft.Text, "draft_image_count": len(draft.Images)})
			case "cancel":
				var params struct {
					Run string `json:"run_id"`
				}
				if !rpcParams(req.Params, &params) {
					methodError(req.ID, "invalid_params", "invalid cancellation parameters")
					continue
				}
				if busy == nil || canceling || (params.Run != "" && params.Run != currentRun) {
					methodError(req.ID, "not_running", "no matching run is active")
					continue
				}
				canceling = true
				approval = nil
				busy()
				success(req.ID, map[string]bool{"canceled": true})
			case "tool/approve", "tool/deny":
				var params struct {
					ID string `json:"approval_id"`
				}
				if !rpcParams(req.Params, &params) || params.ID == "" {
					methodError(req.ID, "invalid_params", "provide an approval ID")
					continue
				}
				if approval == nil || params.ID != approval.ID || approval.ctx.Err() != nil {
					methodError(req.ID, "stale_approval", "the decision is no longer pending")
					continue
				}
				approval.answer <- (req.Method == "tool/approve")
				approval = nil
				success(req.ID, map[string]bool{"accepted": true})
			case "session/list":
				items, err := r.list(r.store, r.workspace.CWD)
				if err != nil {
					methodError(req.ID, "session_error", err.Error())
					continue
				}
				type row struct {
					ID        string    `json:"session_id"`
					Workspace string    `json:"workspace"`
					Updated   time.Time `json:"updated_at"`
				}
				rows := make([]row, 0, len(items))
				for _, item := range items {
					if item.Header.Workspace == r.workspace.CWD {
						rows = append(rows, row{ID: item.Header.ID, Workspace: item.Header.Workspace, Updated: item.Updated})
					}
				}
				success(req.ID, rows)
			case "session/resume":
				var params struct {
					ID string `json:"session_id"`
				}
				if !rpcParams(req.Params, &params) || params.ID == "" || r.sf.ephemeral {
					methodError(req.ID, "invalid_params", "provide a saved session ID")
					continue
				}
				if active == nil || active.Header.ID != params.ID {
					j, err := r.openSession(sessionFlags{resume: params.ID}, r.workspace.CWD, r.store)
					if err != nil {
						methodError(req.ID, "session_error", err.Error())
						continue
					}
					var oldSession string
					if active != nil {
						oldSession = active.Header.ID
					}
					r.switchSession(&active, j)
					selectQueue(oldSession, j.Header.ID)
					draftImages = nil
				}
				sessionID = params.ID
				resetRun()
				success(req.ID, map[string]string{"session_id": sessionID})
			case "session/snapshot":
				var params struct {
					IncludeRunText bool `json:"include_run_text"`
				}
				// Older clients can continue sending the original parameter shape.
				includeRunText := rpcParams(req.Params, &params) && params.IncludeRunText
				if sessionID == "" && active != nil {
					sessionID = active.Header.ID
				}
				state := map[string]any{"session_id": sessionID, "run_id": currentRun, "seq": seq, "busy": busy != nil,
					"events": slices.Clone(history), "approval": approval}
				if includeRunText {
					state["run_text"] = runText.snapshot()
					if len(history) != 0 {
						state["first_event_seq"] = history[0].Seq
					}
				}
				if busy == nil && active != nil {
					secrets := r.secrets("", "")
					state["messages"] = rpcHistory(active.Messages(), secrets)
					if snapshot := active.LatestPromptSnapshot(); snapshot != nil {
						state["prompt_snapshot"] = (session.Service{Secrets: secrets}).RedactPromptSnapshot(*snapshot)
					}
				}
				success(req.ID, state)
			case "shutdown":
				if !success(req.ID, map[string]bool{"shutting_down": true}) {
					return exitRun
				}
				if busy == nil {
					return exitOK
				}
				closing, canceling = true, true
				approval = nil
				busy()
			default:
				methodError(req.ID, "unknown_method", "unknown RPC method")
			}
		}
	}
}

func parseRPC(data []byte) (rpcRequest, error) {
	var req rpcRequest
	if json.Unmarshal(data, &req) != nil || req.Method == "" || len(req.ID) == 0 {
		return req, errors.New("provide an ID and method")
	}
	var id any
	if json.Unmarshal(req.ID, &id) != nil {
		return req, errors.New("invalid request ID")
	}
	switch id.(type) {
	case float64, string:
		return req, nil
	default:
		return req, errors.New("request ID must be a string or number")
	}
}

func rpcParams(raw json.RawMessage, target any) bool {
	if len(raw) == 0 {
		return true
	}
	text := strings.TrimSpace(string(raw))
	return strings.HasPrefix(text, "{") && json.Unmarshal(raw, target) == nil
}

func readRPC(ctx context.Context, in io.Reader) (<-chan []byte, <-chan error) {
	lines := make(chan []byte)
	failures := make(chan error, 1)
	go func() {
		defer close(lines)
		s := bufio.NewScanner(in)
		s.Buffer(make([]byte, 4096), rpcMaxInput)
		for s.Scan() {
			select {
			case lines <- append([]byte(nil), s.Bytes()...):
			case <-ctx.Done():
				return
			}
		}
		if err := s.Err(); err != nil {
			failures <- fmt.Errorf("RPC input could not be read or exceeded 1 MiB")
		}
		close(failures)
	}()
	return lines, failures
}

func rpcHistory(messages []model.Message, secrets []string) []map[string]any {
	if len(messages) > 64 {
		messages = messages[len(messages)-64:]
	}
	out := make([]map[string]any, 0, len(messages))
	for _, message := range messages {
		record := map[string]any{"role": message.Role}
		var text strings.Builder
		for _, block := range message.Blocks {
			text.WriteString(block.Value)
		}
		value := text.String()
		if len(value) > 4096 {
			value = strings.ToValidUTF8(value[:4096], "?")
		}
		if value != "" {
			record["text"] = redact(value, secrets)
		}
		if o := message.Outcome; o != nil {
			result := (session.Service{Secrets: secrets}).RedactOutcome(*o)
			record["tool"] = result.Name
			record["status"] = result.Status
			record["tool_call_id"] = result.ID
			if len(result.Images) != 0 {
				record["image_count"] = len(result.Images)
			}
			if len(result.Details) != 0 {
				record["details"] = result.Details
			}
		}
		out = append(out, record)
	}
	return out
}
