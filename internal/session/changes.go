package session

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jiangbo202/pigo/internal/tools"
)

const maxChangeRecord = 16 << 20
const maxChangeStorage = 64 << 20

type Change struct {
	ID        string           `json:"id"`
	RunID     string           `json:"run_id"`
	CallID    string           `json:"call_id"`
	Workspace string           `json:"workspace"`
	At        time.Time        `json:"time"`
	File      tools.FileChange `json:"file"`
	Status    string           `json:"-"`
}

func changesPath(journal string) string { return journal + ".changes" }

func openChanges(path string, create bool) (*os.Root, error) {
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("change history must be a private directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, errors.New("change history directory changed during open")
	}
	return root, nil
}

// RecordFileChange writes a private preimage before the tool executes. It is
// kept outside the session JSONL so model requests and exports do not carry it.
func (s Service) RecordFileChange(workspace, runID, callID string, change tools.FileChange) error {
	if s.Journal.Path() == "" {
		return nil
	}
	entry := Change{ID: rand.Text(), RunID: runID, CallID: s.clean(callID), Workspace: workspace, At: time.Now().UTC(), File: change}
	var data bytes.Buffer
	encode := json.NewEncoder(&data)
	encode.SetEscapeHTML(false)
	if err := encode.Encode(entry); err != nil {
		return err
	}
	if data.Len() > maxChangeRecord {
		return errors.New("file change exceeds checkpoint storage limit")
	}
	dir := changesPath(s.Journal.Path())
	root, err := openChanges(dir, true)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := checkChangeSpace(root, data.Len()); err != nil {
		return err
	}
	name := entry.ID + ".json"
	temporary := "." + name + ".tmp"
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temporary)
	if _, err := file.Write(data.Bytes()); err != nil {
		file.Close()
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := root.Link(temporary, name); err != nil {
		return err
	}
	return errors.Join(syncDir(dir), syncDir(filepath.Dir(dir)))
}

func checkChangeSpace(root *os.Root, additional int) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	files, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	size := int64(additional)
	for _, file := range files {
		// Include interrupted temporary writes in the on-disk budget.
		if !strings.HasSuffix(file.Name(), ".json") && !strings.HasSuffix(file.Name(), ".json.tmp") {
			continue
		}
		info, err := file.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		if size > maxChangeStorage {
			return errors.New("session file-checkpoint limit reached; start a new session to make further changes")
		}
	}
	return nil
}

func readChange(root *os.Root, id string) (Change, error) {
	var entry Change
	file, err := root.OpenFile(id+".json", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return entry, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !privateJournal(info) || info.Size() > maxChangeRecord {
		return entry, errors.New("invalid private change checkpoint")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxChangeRecord+1))
	if err != nil {
		return entry, err
	}
	if len(data) > maxChangeRecord || json.Unmarshal(data, &entry) != nil || entry.ID != id || entry.At.IsZero() || !filepath.IsAbs(entry.Workspace) {
		return Change{}, errors.New("invalid private change checkpoint")
	}
	return entry, nil
}

func (j *Journal) changeStatuses() map[[2]string]string {
	statuses := make(map[[2]string]string)
	for _, rec := range j.entries {
		if rec.Kind == ToolResult && (rec.ToolName == "write" || rec.ToolName == "edit") && rec.Outcome != nil {
			statuses[[2]string{rec.RunID, rec.CallID}] = string(rec.Outcome.Status)
		}
	}
	return statuses
}

func changeStatus(statuses map[[2]string]string, change Change) string {
	if state := statuses[[2]string{change.RunID, change.CallID}]; state != "" && state != "interrupted" {
		if state == "ok" {
			return "applied"
		}
		return state
	}
	return "unknown"
}

func checkpointStatus(root *os.Root, statuses map[[2]string]string, change Change) string {
	if info, err := root.Lstat(change.ID + ".undone"); err == nil && privateJournal(info) && info.Size() == 0 {
		return "undone"
	}
	return changeStatus(statuses, change)
}

func (j *Journal) Changes() ([]Change, error) {
	if j.Path() == "" {
		return nil, nil
	}
	root, err := openChanges(changesPath(j.Path()), false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	files, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	statuses := j.changeStatuses()
	var changes []Change
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !validID.MatchString(id) {
			continue
		}
		entry, err := readChange(root, id)
		if err != nil {
			return nil, fmt.Errorf("read change %s: %w", id, err)
		}
		entry.Status = checkpointStatus(root, statuses, entry)
		entry.File.Before, entry.File.After = "", ""
		changes = append(changes, entry)
	}
	slices.SortFunc(changes, func(a, b Change) int {
		if byTime := b.At.Compare(a.At); byTime != 0 {
			return byTime
		}
		return strings.Compare(a.ID, b.ID)
	})
	return changes, nil
}

func (j *Journal) Change(id string) (Change, error) {
	if j.Path() == "" {
		return Change{}, errors.New("the current session does not record file changes")
	}
	if !validID.MatchString(id) {
		return Change{}, errors.New("invalid change ID")
	}
	root, err := openChanges(changesPath(j.Path()), false)
	if err != nil {
		return Change{}, err
	}
	defer root.Close()
	entry, err := readChange(root, id)
	if err == nil {
		entry.Status = checkpointStatus(root, j.changeStatuses(), entry)
	}
	return entry, err
}

func (j *Journal) MarkChangeUndone(id string) error {
	if !validID.MatchString(id) {
		return errors.New("invalid change ID")
	}
	root, err := openChanges(changesPath(j.Path()), false)
	if err != nil {
		return err
	}
	defer root.Close()
	marker, err := root.OpenFile(id+".undone", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(marker.Sync(), marker.Close(), syncDir(root.Name()))
}
