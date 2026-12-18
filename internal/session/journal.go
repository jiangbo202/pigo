package session

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jiangbo202/pigo/internal/model"
)

const (
	schemaVersion = 1
	maxRecord     = 4 << 20
	maxJournal    = 64 << 20
	// Older writers could fill the journal without reserving room for recovery.
	maxRecoveryJournal = maxJournal + maxRecord
	rootID             = "root"
)

type Kind string

const (
	User             Kind = "user"
	Steering         Kind = "steering"
	ExtensionMessage Kind = "extension_message"
	Assistant        Kind = "assistant"
	Intent           Kind = "tool_intent"
	ToolResult       Kind = "tool_result"
	End              Kind = "run_end"
	Model            Kind = "model"
	Summary          Kind = "summary"
	Select           Kind = "select"
	Shell            Kind = "direct_shell"
	Name             Kind = "session_name"
	Label            Kind = "label"
	BranchSummary    Kind = "branch_summary"
	ContextEdit      Kind = "context_edit"
	PromptCheckpoint Kind = "prompt_snapshot"
)

func (r Record) opensRun() bool {
	return r.Kind == User || (r.Kind == ExtensionMessage && r.TriggerTurn)
}

type Header struct {
	Version   int       `json:"schema_version"`
	ID        string    `json:"session_id"`
	Created   time.Time `json:"created_at"`
	Workspace string    `json:"workspace"`
}

type Record struct {
	TriggerTurn    bool            `json:"trigger_turn,omitempty"`
	TargetID       string          `json:"target_id,omitempty"`
	SwitchFrom     string          `json:"switch_from,omitempty"`
	ID             string          `json:"id"`
	Parent         string          `json:"parent_id"`
	Kind           Kind            `json:"type"`
	At             time.Time       `json:"time"`
	Message        *model.Message  `json:"message,omitempty"`
	Fast           bool            `json:"fast,omitempty"`
	Thinking       model.Thinking  `json:"thinking,omitempty"`
	Usage          *model.Usage    `json:"usage,omitempty"`
	CallID         string          `json:"tool_call_id,omitempty"`
	ToolName       string          `json:"tool_name,omitempty"`
	Outcome        *model.Outcome  `json:"outcome,omitempty"`
	Value          string          `json:"value,omitempty"`
	Workspace      string          `json:"workspace,omitempty"`
	RunID          string          `json:"run_id,omitempty"`
	Compaction     *Compaction     `json:"compaction,omitempty"`
	PromptSnapshot *PromptSnapshot `json:"prompt_snapshot,omitempty"`
}

type Compaction struct {
	Version   int    `json:"version"`
	From      string `json:"from"`
	Through   string `json:"through"`
	Model     string `json:"model"`
	Text      string `json:"text"`
	FirstKept string `json:"first_kept,omitempty"`
}

type position struct {
	running  bool
	finished bool
	calls    []model.ToolCall
	next     int
	intent   bool
}

type durableWriter interface {
	io.Writer
	Sync() error
}

type Journal struct {
	Header      Header
	file        *os.File
	storagePath string
	writer      durableWriter
	nodes       map[string]Record
	entries     []Record
	head        string
	name        string
	pos         position
	size        int
	poison      error
	Notices     []string
}

func (j *Journal) Path() string {
	if j.storagePath != "" {
		return j.storagePath
	}
	if j.file == nil {
		return ""
	}
	return j.file.Name()
}

func memory(header Header) *Journal {
	return &Journal{Header: header, nodes: make(map[string]Record), head: rootID}
}

func NewMemory(workspace string) *Journal {
	return memory(Header{Version: schemaVersion, ID: rand.Text(), Created: time.Now().UTC(), Workspace: workspace})
}

var validID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func Create(dir, workspace string) (*Journal, error) {
	j := NewMemory(workspace)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, j.Header.ID+".jsonl")
	f, err := openLocked(path, os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, err
	}
	j.file, j.writer = f, f
	if err := j.write(j.Header); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	if err := syncDir(dir); err != nil {
		f.Close()
		os.Remove(path)
		return nil, fmt.Errorf("sync session directory: %w", err)
	}
	return j, nil
}

func openLocked(path string, flags int) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*os.File, error) {
		f.Close()
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return fail(errors.New("session is in use by another process"))
		}
		return fail(err)
	}
	info, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	current, err := os.Lstat(path)
	if err != nil {
		return fail(err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(info, current) || info.Mode().Perm()&0077 != 0 {
		return fail(errors.New("session must be a private regular file (chmod 600)"))
	}
	return f, nil
}

func Open(dir, id string) (*Journal, error) {
	if !validID.MatchString(id) {
		return nil, errors.New("invalid session ID")
	}
	f, err := openLocked(filepath.Join(dir, id+".jsonl"), 0)
	if err != nil {
		return nil, err
	}
	j, err := load(context.Background(), f, id, true)
	if err != nil {
		f.Close()
		return nil, err
	}
	return j, nil
}

func load(ctx context.Context, f *os.File, id string, writable bool) (*Journal, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	sizeError := errors.New("session exceeds storage limit; export the original file and start a new session")
	if info.Size() > maxRecoveryJournal {
		return nil, sizeError
	}
	var buffer bytes.Buffer
	// Leave room for ReadFrom's final read to detect EOF without growing the buffer.
	buffer.Grow(int(info.Size()) + bytes.MinRead)
	if _, err := buffer.ReadFrom(io.LimitReader(f, maxRecoveryJournal+1)); err != nil {
		return nil, err
	}
	data := buffer.Bytes()
	if len(data) > maxRecoveryJournal {
		return nil, sizeError
	}
	last := bytes.LastIndexByte(data, '\n') + 1
	headerLine, rest, found := bytes.Cut(data[:last], []byte("\n"))
	if !found {
		return nil, errors.New("session header is incomplete; original file preserved")
	}
	header, err := parseHeader(headerLine, id)
	if err != nil {
		return nil, err
	}
	j := memory(header)
	for number := 2; len(rest) != 0; number++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var line []byte
		line, rest, _ = bytes.Cut(rest, []byte("\n"))
		var rec Record
		if len(line) == 0 || len(line) > maxRecord || json.Unmarshal(line, &rec) != nil {
			return nil, fmt.Errorf("invalid session record at line %d; original file preserved", number)
		}
		pos, err := j.validate(rec)
		if err != nil {
			return nil, fmt.Errorf("invalid session record at line %d: %w; original file preserved", number, err)
		}
		j.apply(rec, pos)
	}
	if !writable {
		return j, nil
	}
	j.file, j.writer, j.size = f, f, last
	if last != len(data) {
		backup := f.Name() + ".recovery-" + rand.Text() + ".bak"
		if err := backupFile(backup, data); err != nil {
			return nil, fmt.Errorf("backup before tail repair: %w", err)
		}
		if err := f.Truncate(int64(last)); err != nil {
			return nil, fmt.Errorf("truncate incomplete session tail: %w", err)
		}
		if err := f.Sync(); err != nil {
			return nil, fmt.Errorf("sync repaired session: %w", err)
		}
		j.Notices = append(j.Notices, "repaired an incomplete session tail; backup: "+backup)
	}
	if _, err := f.Seek(int64(last), io.SeekStart); err != nil {
		return nil, err
	}
	return j, nil
}

func parseHeader(line []byte, id string) (Header, error) {
	var h Header
	if len(line) > maxRecord || json.Unmarshal(line, &h) != nil {
		return h, errors.New("invalid session header; original file preserved")
	}
	if h.Version != schemaVersion {
		return h, fmt.Errorf("unsupported session schema %d; original file preserved", h.Version)
	}
	if h.ID != id || h.Created.IsZero() || !filepath.IsAbs(h.Workspace) {
		return h, errors.New("invalid session metadata; original file preserved")
	}
	return h, nil
}

func backupFile(path string, contents []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(contents); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (j *Journal) Close() error {
	if j.file == nil {
		return nil
	}
	return j.file.Close()
}

var errStorageLimit = errors.New("session storage limit reached")

// Keep space for interrupted outcomes and a terminal record before accepting
// an active position. An intent additionally reserves one full result record.
func recoveryReserve(p position) int {
	if !p.running {
		return 0
	}
	reserve := 512
	for _, call := range p.calls[p.next:] {
		id, _ := json.Marshal(call.ID)
		name, _ := json.Marshal(call.Name)
		reserve += len(id) + len(name) + 512
	}
	if p.intent {
		reserve += maxRecord + 1
	}
	return reserve
}

func (j *Journal) append(rec Record) error {
	return j.appendWithLimit(rec, maxJournal)
}

func (j *Journal) appendWithLimit(rec Record, limit int) error {
	rec.ID, rec.At = rand.Text(), time.Now().UTC()
	if rec.Kind != BranchSummary || rec.SwitchFrom == "" {
		rec.Parent = j.head
	}
	pos, err := j.validate(rec)
	if err != nil {
		return err
	}
	if err := j.writeReserved(rec, recoveryReserve(pos), limit); err != nil {
		return err
	}
	j.apply(rec, pos)
	return nil
}

func (j *Journal) write(value any) error {
	return j.writeReserved(value, 0, maxJournal)
}

func (j *Journal) replay(records []Record) error {
	for _, rec := range records {
		pos, err := j.validate(rec)
		if err != nil {
			return err
		}
		limit := maxJournal
		if rec.Kind == End || (rec.Kind == ToolResult && rec.Outcome != nil && rec.Outcome.Status == model.ToolInterrupted) {
			limit = maxRecoveryJournal
		}
		if err := j.writeReserved(rec, 0, limit); err != nil {
			return err
		}
		j.apply(rec, pos)
	}
	return nil
}

func (j *Journal) writeReserved(value any, reserve, limit int) error {
	if j.poison != nil {
		return j.poison
	}
	if j.writer == nil {
		return nil
	}
	line, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(line) > maxRecord || j.size+len(line)+1+reserve > limit {
		return errStorageLimit
	}
	line = append(line, '\n')
	n, err := j.writer.Write(line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = j.writer.Sync()
	}
	if err != nil {
		j.poison = fmt.Errorf("session write failed; reopen the session before continuing: %w", err)
		return j.poison
	}
	j.size += n
	return nil
}

func (j *Journal) apply(rec Record, pos position) {
	j.entries = append(j.entries, rec)
	j.nodes[rec.ID] = rec
	if rec.Kind == Name {
		j.name = rec.Value
		return
	}
	if rec.Kind == Label {
		return
	}
	j.pos = pos
	j.head = rec.ID
	if rec.Kind == Select {
		j.head = rec.Value
	}
}

func (j *Journal) validate(rec Record) (position, error) {
	p := j.pos
	switching := rec.Kind == BranchSummary && rec.SwitchFrom != ""
	if !validID.MatchString(rec.ID) || rec.At.IsZero() ||
		(rec.Parent != j.head && (!switching || rec.SwitchFrom != j.head || !j.checkpoint(rec.Parent))) {
		return p, errors.New("invalid record identity or parent")
	}
	if _, exists := j.nodes[rec.ID]; exists {
		return p, errors.New("duplicate record ID")
	}
	pending := p.next < len(p.calls)
	switch rec.Kind {
	case User, Steering:
		if (rec.Kind == User && p.running) || (rec.Kind == Steering && (!p.running || pending)) || !filepath.IsAbs(rec.Workspace) || !validUserMessage(rec.Message) {
			break
		}
		return position{running: true}, nil
	case ExtensionMessage:
		steering := rec.RunID != ""
		if steering == p.running && !pending && (!steering || !rec.TriggerTurn) &&
			filepath.IsAbs(rec.Workspace) && validUserMessage(rec.Message) && rec.Value != "" && len(rec.Value) <= 97 {
			return position{running: steering || rec.TriggerTurn}, nil
		}
	case Assistant:
		if !p.running || p.finished || pending || !validMessage(rec.Message, model.Assistant) {
			break
		}
		var calls []model.ToolCall
		seen := map[string]bool{}
		for _, block := range rec.Message.Blocks {
			if block.Call == nil {
				continue
			}
			call := *block.Call
			if call.ID == "" || call.Name == "" || seen[call.ID] || !json.Valid(call.Arguments) || block.Value != "" {
				return p, errors.New("invalid assistant tool call")
			}
			seen[call.ID] = true
			calls = append(calls, call)
		}
		return position{running: true, calls: calls, finished: len(calls) == 0}, nil
	case Intent:
		if pending && !p.intent && rec.CallID == p.calls[p.next].ID {
			p.intent = true
			return p, nil
		}
	case ToolResult:
		if pending && rec.CallID == p.calls[p.next].ID && rec.ToolName == p.calls[p.next].Name && rec.Outcome != nil && validStatus(rec.Outcome.Status) && rec.Outcome.ValidPayloadSize() && (rec.Message == nil || validUserMessage(rec.Message)) {
			if rec.Outcome.Status == model.ToolOK && !p.intent {
				break
			}
			p.next++
			p.intent = false
			return p, nil
		}
	case End:
		if p.running && !pending && validRunStatus(rec.Value) && (rec.Value != "succeeded" || p.finished) {
			return position{}, nil
		}
	case Name:
		if !p.running && validSessionName(rec.Value) {
			return p, nil
		}
	case Model:
		if !p.running && strings.Contains(rec.Value, "/") {
			return p, nil
		}
	case Summary:
		if !pending && j.validCompaction(rec.Compaction) {
			return p, nil
		}
	case PromptCheckpoint:
		if !pending && rec.PromptSnapshot.valid() {
			return p, nil
		}
	case ContextEdit:
		if j.validContextEdit(rec) {
			return p, nil
		}
	case Label:
		if !p.running && j.nodes[rec.TargetID].ID != "" && (rec.Value == "" || validSessionName(rec.Value)) {
			return p, nil
		}
	case BranchSummary:
		if strings.TrimSpace(rec.Value) != "" && len(rec.Value) <= maxRecord/2 {
			if switching && (rec.Parent == j.head || !p.running || j.leavingDraft(rec.Parent)) {
				// The destination's in-progress turn is closed by the summary.
				return position{}, nil
			}
			if !switching && !p.running {
				return p, nil
			}
		}
	case Select:
		if (!p.running || j.leavingDraft(rec.Value)) && j.checkpoint(rec.Value) {
			return j.positionAt(rec.Value)
		}

	case Shell:
		if !p.running && strings.TrimSpace(rec.Value) != "" && rec.Outcome != nil && validStatus(rec.Outcome.Status) {
			return p, nil
		}
	}
	return p, fmt.Errorf("invalid %s record in this position", rec.Kind)
}

func validMessage(msg *model.Message, role model.Role) bool {
	return msg != nil && msg.Role == role && msg.Outcome == nil && len(msg.Blocks) != 0
}

func validUserMessage(message *model.Message) bool {
	if !validMessage(message, model.User) {
		return false
	}
	for _, block := range message.Blocks {
		if block.Call != nil || (block.Image != nil && (!block.Image.Valid() || block.Value != "")) ||
			(block.Image == nil && strings.TrimSpace(block.Value) == "") {
			return false
		}
	}
	return true
}

func validStatus(status model.ToolStatus) bool {
	switch status {
	case model.ToolOK, model.ToolFailed, model.ToolDenied, model.ToolInvalid, model.ToolInterrupted:
		return true
	}
	return false
}

func validRunStatus(status string) bool {
	switch status {
	case "succeeded", "failed", "canceled", "timed_out", "interrupted":
		return true
	}
	return false
}

func (j *Journal) checkpoint(id string) bool {
	if id == rootID {
		return true
	}
	switch j.nodes[id].Kind {
	case User, Steering, ExtensionMessage, Assistant, ToolResult, End, BranchSummary, Model, Summary, Shell, ContextEdit, PromptCheckpoint:
		return true
	}
	return false
}

func (j *Journal) positionAt(id string) (position, error) {
	var records []Record
	for id != rootID {
		rec, ok := j.nodes[id]
		if !ok {
			return position{}, errors.New("unknown message")
		}
		records = append(records, rec)
		id = rec.Parent
	}
	slices.Reverse(records)
	replay := memory(j.Header)
	for _, rec := range records {
		pos, err := replay.validate(rec)
		if err != nil {
			return pos, err
		}
		replay.apply(rec, pos)
	}
	return replay.pos, nil
}

func (j *Journal) Branch(id string) error {
	if !j.treeCheckpoint(id) {
		return errors.New("choose a message or checkpoint ID from /tree, or root")
	}
	return j.selectBranch(id)
}

func (j *Journal) selectBranch(id string) error {
	if err := j.append(Record{Kind: Select, Value: id}); err != nil {
		return err
	}
	_, err := j.Recover()
	return err
}

func (j *Journal) chain() []Record {
	var chain []Record
	for id := j.head; id != rootID; id = j.nodes[id].Parent {
		chain = append(chain, j.nodes[id])
	}
	slices.Reverse(chain)
	return chain
}

// Usage reports cumulative recorded usage for the session and the latest turn
// on the active branch. Journals written before usage was stored are readable.
func (j *Journal) Usage() (total, latest model.Usage, recorded bool) {
	for _, rec := range j.entries {
		if rec.Usage != nil && (rec.Kind == Assistant || rec.Kind == Summary || rec.Kind == BranchSummary) {
			recorded = true
			total.InputTokens += rec.Usage.InputTokens
			total.OutputTokens += rec.Usage.OutputTokens
			total.TotalTokens += rec.Usage.TotalTokens
			total.CacheReadTokens += rec.Usage.CacheReadTokens
			total.CacheWriteTokens += rec.Usage.CacheWriteTokens
		}
	}
	for id := j.head; id != rootID; {
		rec := j.nodes[id]
		if rec.Kind == Assistant {
			if rec.Usage != nil {
				latest = *rec.Usage
			}
			break
		}
		id = rec.Parent
	}
	return total, latest, recorded
}

func validSessionName(name string) bool {
	return name == strings.TrimSpace(name) && name != "" && utf8.RuneCountInString(name) <= 120 &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

func (j *Journal) Name() string { return j.name }

func (j *Journal) SetName(name string) error {
	name = strings.TrimSpace(name)
	if !validSessionName(name) {
		return errors.New("session name must be a single line of 1–120 characters")
	}
	if j.name == name {
		return nil
	}
	return j.append(Record{Kind: Name, Value: name})
}

func (j *Journal) EstimatedCost() (total float64, partial, known bool) {
	for _, entry := range j.entries {
		if entry.Kind != Assistant && entry.Kind != Summary && entry.Kind != BranchSummary {
			continue
		}
		if entry.Usage == nil || entry.Usage.EstimatedCostUSD == nil {
			partial = true
			continue
		}
		total += *entry.Usage.EstimatedCostUSD
		known = true
	}
	return total, partial, known
}

func (j *Journal) ModelSettings() (string, model.Thinking, bool) {
	for id := j.head; id != rootID; id = j.nodes[id].Parent {
		if rec := j.nodes[id]; rec.Kind == Model {
			return rec.Value, rec.Thinking, rec.Fast
		}
	}
	return "", "", false
}

func (j *Journal) PreferredModel() string {
	name, _, _ := j.ModelSettings()
	return name
}

func (j *Journal) RecordModel(name string) error {
	if j.PreferredModel() == name {
		return nil
	}
	return j.RecordModelSettings(name, "", false)
}

func (j *Journal) RecordModelSettings(name string, thinking model.Thinking, fast bool) error {
	previous, level, wasFast := j.ModelSettings()
	if previous == name && level == thinking && wasFast == fast {
		return nil
	}
	return j.append(Record{Kind: Model, Value: name, Thinking: thinking, Fast: fast})
}

func (j *Journal) History(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "session %s workspace %q head %s\n", j.Header.ID, j.Header.Workspace, j.head); err != nil {
		return err
	}
	for _, rec := range j.entries {
		switch rec.Kind {
		case End:
			if _, err := fmt.Fprintf(w, "%s %s %s\n", rec.ID, rec.At.Format(time.RFC3339), rec.Value); err != nil {
				return err
			}
		case Select:
			if _, err := fmt.Fprintf(w, "branch %s -> %s\n", rec.Parent, rec.Value); err != nil {
				return err
			}
		}
	}
	return nil
}

func (j *Journal) Export(w io.Writer) error {
	if j.file == nil {
		return errors.New("this session is not stored on disk")
	}
	if _, err := j.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err := io.CopyN(w, j.file, int64(j.size))
	return err
}
