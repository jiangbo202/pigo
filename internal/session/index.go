package session

import (
	"bufio"
	"bytes"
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
)

type Item struct {
	Header  Header
	Updated time.Time
	Preview string
	Name    string
	path    string
}

func List(dir string) ([]Item, []string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var items []Item
	var warnings []string
	cache := readIndex(dir)
	next := make(map[string]indexEntry)
	changed := false
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".jsonl")
		if !ok || !validID.MatchString(id) || !entry.Type().IsRegular() {
			continue
		}
		saved := cache[id]
		path := filepath.Join(dir, entry.Name())
		item, updated, err := readItem(path, id, saved)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("session %s: %v", id, err))
			continue
		}
		item.path = path
		items = append(items, item)
		if updated.Header.Size != 0 {
			next[id] = updated
			changed = changed || updated != saved
		}
	}
	if changed || len(next) != len(cache) {
		writeIndex(dir, next)
	}
	sortItems(items)
	return items, warnings, nil
}

func sortItems(items []Item) {
	slices.SortFunc(items, func(a, b Item) int {
		if order := b.Updated.Compare(a.Updated); order != 0 {
			return order
		}
		return strings.Compare(a.Header.ID, b.Header.ID)
	})
}

func privateJournal(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0
}

func readItem(path, id string, cached indexEntry) (Item, indexEntry, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Item{}, indexEntry{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return Item{}, indexEntry{}, err
	}
	if !privateJournal(info) {
		return Item{}, indexEntry{}, errors.New("session must be a private regular file (chmod 600)")
	}
	key := indexKey(info)
	if cached.File == key {
		if item, ok := readIndexedItem(file, id, info.ModTime(), cached); ok {
			return item, cached, nil
		}
	}
	item, offsets, err := scanItem(file, id, info.ModTime())
	if current, statErr := file.Stat(); statErr == nil && indexKey(current) == key {
		offsets.File = key
	} else {
		offsets = indexEntry{}
	}
	return item, offsets, err
}

func scanItem(file io.Reader, id string, updated time.Time) (Item, indexEntry, error) {
	reader := bufio.NewReaderSize(file, 64<<10)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return Item{}, indexEntry{}, errors.New("cannot read session header")
	}
	header, err := parseHeader(line[:len(line)-1], id)
	item := Item{Header: header, Updated: updated}
	if err != nil {
		return item, indexEntry{}, err
	}
	offsets := indexEntry{Header: indexSpan{Size: len(line) - 1}}
	cursor := int64(len(line))
	var span indexSpan
	lines := bufio.NewScanner(io.LimitReader(reader, maxRecoveryJournal-cursor))
	lines.Buffer(make([]byte, 64<<10), maxRecord+1)
	lines.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if atEOF && len(data) != 0 && bytes.IndexByte(data, '\n') < 0 {
			// Open only replays records that ended with a newline.
			return len(data), nil, nil
		}
		advance, token, err := bufio.ScanLines(data, atEOF)
		if advance > 0 {
			span = indexSpan{Offset: cursor, Size: len(token)}
			cursor += int64(advance)
		}
		return advance, token, err
	})
	for lines.Scan() {
		line := lines.Bytes()
		if !bytes.Contains(line, []byte(`"session_name"`)) &&
			(offsets.Preview.Size != 0 || !bytes.Contains(line, []byte(`"user"`))) &&
			!bytes.Contains(line, []byte(`\u`)) {
			continue
		}
		var record Record
		if json.Unmarshal(line, &record) != nil {
			continue
		}
		if record.Kind == Name && validSessionName(record.Value) {
			item.Name, offsets.Name = record.Value, span
		}
		if offsets.Preview.Size == 0 {
			if preview, ok := itemPreview(record); ok {
				item.Preview, offsets.Preview = preview, span
			}
		}
	}
	if err := lines.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		return item, indexEntry{}, err
	}
	// An oversized tail may still be recoverable.
	return item, offsets, nil
}

func itemPreview(record Record) (string, bool) {
	if record.Kind != User || record.Message == nil || len(record.Message.Blocks) == 0 {
		return "", false
	}
	value := record.Message.Blocks[0].Value
	count := 0
	for i := range value {
		if count == 160 {
			return value[:i], true
		}
		count++
	}
	return value, true
}

func Delete(dir, id string) error {
	if !validID.MatchString(id) {
		return errors.New("invalid session ID")
	}
	path := filepath.Join(dir, id+".jsonl")
	f, err := openLocked(path, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.RemoveAll(changesPath(path)); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncDir(dir)
}
