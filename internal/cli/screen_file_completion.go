package cli

import (
	"cmp"
	"context"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
)

var fileDraft = regexp.MustCompile(`(?:^|` + fileReferenceBoundary + `)(@(?:"(` + quotedPathChar + `*)|(` + unquotedPathChar + `*)))$`)
var fileDraftTail = regexp.MustCompile(`^` + unquotedPathChar + `*`)
var quotedFileDraftTail = regexp.MustCompile(`^` + quotedPathChar + `*"`)
var escapeFileReference = strings.NewReplacer(`\`, `\\`, " ", `\ `, "'", `\'`, `"`, `\"`)
var escapeQuotedFileReference = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func (m *screen) updateFileCompletion() bool {
	value := m.editor.Value()
	if !strings.Contains(value, "@") || strings.HasPrefix(strings.TrimSpace(value), "!") {
		return false
	}
	line := strings.Split(value, "\n")[m.editor.Line()]
	position := m.editor.LineInfo()
	runes := []rune(line)
	column := min(len(runes), position.StartColumn+position.ColumnOffset)
	cursor := len(string(runes[:column]))
	match := fileDraft.FindStringSubmatchIndex(line[:cursor])
	if match == nil {
		return false
	}

	end := cursor
	var query string
	if match[4] >= 0 {
		query = escapedQuotedPathChar.ReplaceAllString(line[match[4]:match[5]], "$1")
		end += len(quotedFileDraftTail.FindString(line[cursor:]))
	} else {
		query = escapedPathChar.ReplaceAllString(line[match[6]:match[7]], "$1")
		end += len(fileDraftTail.FindString(line[cursor:]))
	}
	dir, _ := splitFileQuery(query)
	dir = strings.TrimSuffix(dir, "/")
	if dir == "" {
		dir = "."
	}
	if m.fileEntries == nil || m.fileDir != dir {
		m.fileDir = dir
		limit := maxWorkspacePaths
		if dir == "." {
			limit = 256
		}
		m.fileEntries = directoryEntries(m.run.workspace.CWD, dir, limit)
	}
	paths := m.fileEntries
	if dir == "." && m.filePaths != nil {
		paths = m.filePaths
	}
	prior := m.completion
	m.completion = slashCompletion{file: true, start: match[2], end: end, matches: fileMatches(paths, query)}
	if prior.file && prior.start == match[2] && prior.end == end && len(prior.matches) != 0 {
		selected := prior.matches[prior.selected].description
		for i, candidate := range m.completion.matches {
			if candidate.description == selected {
				m.completion.selected = i
				break
			}
		}
	}
	return true
}

func splitFileQuery(query string) (dir, term string) {
	query = strings.TrimPrefix(query, "./")
	if split := strings.LastIndexByte(query, '/'); split >= 0 {
		return query[:split+1], query[split+1:]
	}
	return "", query
}

type workspaceFileScan struct{ cancel context.CancelFunc }

type workspaceFileResult struct {
	scan  *workspaceFileScan
	paths []string
}

func (m *screen) scanWorkspaceFiles() tea.Cmd {
	if m.fileScan != nil || m.filePaths != nil || m.fileDir != "." {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	scan := &workspaceFileScan{cancel: cancel}
	m.fileScan = scan
	cwd := m.run.workspace.CWD
	return func() tea.Msg {
		defer cancel()
		local := directoryEntries(cwd, ".", maxWorkspacePaths)
		for _, name := range workspacePaths(ctx, cwd) {
			if strings.Contains(strings.TrimSuffix(name, "/"), "/") {
				local = append(local, name)
			}
		}
		return workspaceFileResult{scan: scan, paths: local}
	}
}

func (m *screen) clearFileCompletion() {
	if m.fileScan != nil {
		m.fileScan.cancel()
		m.fileScan = nil
	}
	m.filePaths, m.fileEntries = nil, nil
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
		if skipWorkspaceEntry(item) {
			continue
		}
		name := path.Join(dir, item.Name())
		if item.IsDir() {
			name += "/"
		}
		paths = append(paths, name)
	}
	return paths
}

func fileMatches(paths []string, query string) []slashCommand {
	dir, term := splitFileQuery(query)
	term = strings.ToLower(term)

	type match struct {
		path  string
		score int
		depth int
	}
	compare := func(a, b match) int {
		if order := cmp.Compare(a.score, b.score); order != 0 {
			return order
		}
		if order := cmp.Compare(a.depth, b.depth); order != 0 {
			return order
		}
		return strings.Compare(a.path, b.path)
	}
	const limit = 20
	matches := make([]match, 0, limit)
	for _, name := range paths {
		relative, inDir := strings.CutPrefix(name, dir)
		if !inDir || relative == "" {
			continue
		}
		relative = strings.TrimSuffix(relative, "/")
		depth := strings.Count(relative, "/")
		// Show immediate children of a folder. A bare query can also find
		// files and folders elsewhere in the workspace by name.
		if depth != 0 && (term == "" || dir != "") {
			continue
		}
		label := strings.ToLower(path.Base(relative))
		score := 0
		switch {
		case strings.HasPrefix(label, term):
		case strings.Contains(label, term):
			score = 1
		case strings.Contains(strings.ToLower(relative), term):
			score = 2
		default:
			continue
		}
		if !strings.HasSuffix(name, "/") {
			score = score*2 + 1
		} else {
			score *= 2
		}
		hit := match{path: name, score: score, depth: depth}
		if len(matches) == limit && compare(hit, matches[limit-1]) >= 0 {
			continue
		}
		index, _ := slices.BinarySearchFunc(matches, hit, compare)
		if len(matches) < limit {
			matches = append(matches, match{})
		}
		copy(matches[index+1:], matches[index:])
		matches[index] = hit
	}
	result := make([]slashCommand, 0, len(matches))
	for _, hit := range matches {
		label := path.Base(hit.path)
		if strings.HasSuffix(hit.path, "/") {
			label += "/"
		}
		result = append(result, slashCommand{name: label, description: hit.path})
	}
	return result
}

func (m *screen) applyFileCompletion(path string) {
	row := m.editor.Line()
	lines := strings.Split(m.editor.Value(), "\n")
	line := lines[row]
	suffix := line[m.completion.end:]
	directory := strings.HasSuffix(path, "/")
	last, _ := utf8.DecodeLastRuneInString(path)
	quoted := strings.HasPrefix(line[m.completion.start:], `@"`) || unicode.IsSpace(last)
	replacement := "@" + escapeFileReference.Replace(path)
	if quoted {
		// A closing quote also protects trailing filename whitespace from
		// the editor's whitespace trim when the prompt is sent.
		replacement = `@"` + escapeQuotedFileReference.Replace(path) + `"`
	}
	if !directory {
		if strings.HasPrefix(suffix, " ") {
			suffix = suffix[1:]
		}
		replacement += " "
	}
	beforeCursor := line[:m.completion.start] + replacement
	lines[row] = beforeCursor + suffix
	m.editor.SetValue(strings.Join(lines, "\n"))
	for m.editor.Line() > row {
		m.editor.CursorUp()
	}
	cursor := utf8.RuneCountInString(beforeCursor)
	if directory && quoted {
		cursor-- // Keep searching inside the closing quote.
	}
	m.editor.SetCursor(cursor)
	m.recall, m.draft = len(m.history), ""
	m.completion = slashCompletion{}
	if directory {
		m.updateCompletion()
	}
}
