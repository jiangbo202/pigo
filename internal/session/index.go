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
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".jsonl")
		if !ok || !validID.MatchString(id) || !entry.Type().IsRegular() {
			continue
		}
		item, err := readItem(filepath.Join(dir, entry.Name()), id)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("session %s: %v", id, err))
			continue
		}
		items = append(items, item)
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

func readItem(path, id string) (Item, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Item{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return Item{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return Item{}, errors.New("session must be a private regular file (chmod 600)")
	}
	reader := bufio.NewReaderSize(file, 64<<10)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return Item{}, errors.New("cannot read session header")
	}
	header, err := parseHeader(line[:len(line)-1], id)
	item := Item{Header: header, Updated: info.ModTime()}
	if err != nil {
		return item, err
	}
	lines := bufio.NewScanner(io.LimitReader(reader, maxRecoveryJournal-int64(len(line))))
	lines.Buffer(make([]byte, 64<<10), maxRecord+1)
	lines.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if atEOF && len(data) != 0 && bytes.IndexByte(data, '\n') < 0 {
			// Open only replays records that ended with a newline.
			return len(data), nil, nil
		}
		return bufio.ScanLines(data, atEOF)
	})
	previewRead := false
	for lines.Scan() {
		line := lines.Bytes()
		if !bytes.Contains(line, []byte(`"session_name"`)) &&
			(previewRead || !bytes.Contains(line, []byte(`"user"`))) &&
			!bytes.Contains(line, []byte(`\u`)) {
			continue
		}
		var record Record
		if json.Unmarshal(line, &record) != nil {
			continue
		}
		switch {
		case record.Kind == Name && validSessionName(record.Value):
			item.Name = record.Value
		case record.Kind == User && !previewRead && record.Message != nil && len(record.Message.Blocks) != 0:
			runes := []rune(record.Message.Blocks[0].Value)
			item.Preview = string(runes[:min(160, len(runes))])
			previewRead = true
		}
	}
	if err := lines.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		return item, err
	}
	// Keep recoverable journals visible even if an incomplete tail exceeds the scan limit.
	return item, nil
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
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncDir(dir)
}
