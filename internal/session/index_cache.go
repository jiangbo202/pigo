package session

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const sessionIndexName = ".index-v1.json"
const sessionIndexSize = 8 << 20

type indexFile struct {
	Device   uint64
	Inode    uint64
	Size     int64
	Modified int64
}

type indexSpan struct {
	Offset int64
	Size   int
}

type indexEntry struct {
	File                  indexFile
	Header, Name, Preview indexSpan
}

func readIndexedItem(file *os.File, id string, updated time.Time, index indexEntry) (Item, bool) {
	read := func(span indexSpan) ([]byte, bool) {
		if span.Size <= 0 || span.Size > maxRecord || span.Offset < 0 || span.Offset > index.File.Size-int64(span.Size) {
			return nil, false
		}
		line := make([]byte, span.Size)
		_, err := file.ReadAt(line, span.Offset)
		return line, err == nil
	}
	line, ok := read(index.Header)
	if !ok || index.Header.Offset != 0 {
		return Item{}, false
	}
	header, err := parseHeader(line, id)
	if err != nil {
		return Item{}, false
	}
	item := Item{Header: header, Updated: updated}
	if index.Name.Size != 0 {
		line, ok := read(index.Name)
		var rec Record
		if !ok || json.Unmarshal(line, &rec) != nil || rec.Kind != Name || !validSessionName(rec.Value) {
			return Item{}, false
		}
		item.Name = rec.Value
	}
	if index.Preview.Size != 0 {
		line, ok := read(index.Preview)
		var rec Record
		if !ok || json.Unmarshal(line, &rec) != nil {
			return Item{}, false
		}
		item.Preview, ok = itemPreview(rec)
		if !ok {
			return Item{}, false
		}
	}
	return item, true
}

func indexKey(info os.FileInfo) indexFile {
	stat := info.Sys().(*syscall.Stat_t)
	return indexFile{Device: uint64(stat.Dev), Inode: stat.Ino, Size: info.Size(), Modified: info.ModTime().UnixNano()}
}

// The cache is disposable. The journals remain the authority for validation,
// recovery and export. It stores offsets and file metadata only.
func readIndex(dir string) map[string]indexEntry {
	f, err := os.OpenFile(filepath.Join(dir, sessionIndexName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !privateJournal(info) || info.Size() > sessionIndexSize {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, sessionIndexSize+1))
	if err != nil || len(data) > sessionIndexSize {
		return nil
	}
	var entries map[string]indexEntry
	if json.Unmarshal(data, &entries) != nil {
		return nil
	}
	return entries
}

func writeIndex(dir string, entries map[string]indexEntry) {
	data, err := json.Marshal(entries)
	if err != nil || len(data) > sessionIndexSize {
		return
	}
	f, err := os.CreateTemp(dir, ".index-")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	n, err := f.Write(data)
	closeErr := f.Close()
	if err == nil && n == len(data) && closeErr == nil {
		// Concurrent writers may replace the cache. Their entries are checked
		// against current files when read, so stale entries are rebuilt.
		_ = os.Rename(f.Name(), filepath.Join(dir, sessionIndexName))
	}
}
