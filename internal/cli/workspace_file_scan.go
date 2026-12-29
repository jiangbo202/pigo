package cli

import (
	"context"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const maxWorkspacePaths = 25000
const workspaceFileBatch = 256

type workspaceFileScan struct {
	ctx     context.Context
	cancel  context.CancelFunc
	batches chan []string
}

type workspaceFileResult struct {
	scan  *workspaceFileScan
	paths []string
	done  bool
}

func (scan *workspaceFileScan) next() tea.Msg {
	select {
	case <-scan.ctx.Done():
		return workspaceFileResult{scan: scan, done: true}
	case paths, more := <-scan.batches:
		return workspaceFileResult{scan: scan, paths: paths, done: !more}
	}
}

func (m *screen) scanWorkspaceFiles() tea.Cmd {
	if m.fileScan != nil || m.filePaths != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	scan := &workspaceFileScan{ctx: ctx, cancel: cancel, batches: make(chan []string, 1)}
	m.fileScan = scan
	cwd, dir := m.run.workspace.CWD, m.fileDir
	return func() tea.Msg {
		go scan.walk(cwd, dir)
		return scan.next()
	}
}

func (scan *workspaceFileScan) walk(cwd, dir string) {
	defer close(scan.batches)
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return
	}
	defer root.Close()

	// Visit directories breadth-first so large subtrees do not delay shallow matches.
	dirs := []string{dir}
	visited := 0
	batch := make([]string, 0, workspaceFileBatch)
	lastPublish := time.Now()
	publish := func() bool {
		if len(batch) == 0 {
			return true
		}
		select {
		case <-scan.ctx.Done():
			return false
		case scan.batches <- batch:
			batch = make([]string, 0, workspaceFileBatch)
			lastPublish = time.Now()
			return true
		}
	}
	for len(dirs) > 0 && visited < maxWorkspacePaths && scan.ctx.Err() == nil {
		current := dirs[0]
		dirs = dirs[1:]
		file, err := root.Open(current)
		if err != nil {
			continue
		}
		for visited < maxWorkspacePaths && scan.ctx.Err() == nil {
			entries, err := file.ReadDir(min(workspaceFileBatch, maxWorkspacePaths-visited))
			visited += len(entries)
			for _, entry := range entries {
				name := workspaceEntryName(current, entry)
				if name == "" {
					continue
				}
				batch = append(batch, name)
				if dir == "." && entry.IsDir() {
					dirs = append(dirs, strings.TrimSuffix(name, "/"))
				}
			}
			// The first read supersedes the synchronous preview. Publish at least
			// once per batch or time slice as the rest of the scan progresses.
			if len(batch) >= workspaceFileBatch || time.Since(lastPublish) >= 25*time.Millisecond || current == dir {
				if !publish() {
					break
				}
			}
			if err != nil {
				break
			}
		}
		file.Close()
	}
	publish()
}

func directoryEntries(cwd, dir string, limit int) []string {
	paths := []string{}
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return paths
	}
	defer root.Close()
	file, err := root.Open(dir)
	if err != nil {
		return paths
	}
	defer file.Close()
	items, _ := file.ReadDir(limit)
	for _, item := range items {
		if name := workspaceEntryName(dir, item); name != "" {
			paths = append(paths, name)
		}
	}
	return paths
}

func workspaceEntryName(dir string, entry fs.DirEntry) string {
	name := entry.Name()
	if strings.ContainsAny(name, "\r\n\t") {
		return ""
	}
	if entry.IsDir() {
		if slices.Contains([]string{".git", ".pigo", "node_modules", ".venv"}, name) {
			return ""
		}
		return path.Join(dir, name) + "/"
	}
	if entry.Type().IsRegular() {
		return path.Join(dir, name)
	}
	return ""
}
