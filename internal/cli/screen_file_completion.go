package cli

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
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
	row := m.editor.Line()
	line := strings.Split(value, "\n")[row]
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
	if m.fileDir != dir {
		m.clearFileCompletion()
		m.fileDir = dir
		m.filePreview = directoryEntries(m.run.workspace.CWD, dir, workspaceFileBatch)
	}
	paths := m.filePreview
	if m.filePaths != nil {
		paths = m.filePaths
	}
	prior := m.completion
	m.completion = slashCompletion{file: true, row: row, start: match[2], end: end, query: query, matches: fileMatches(paths, query)}
	if prior.file && prior.pinned && prior.row == row && prior.start == match[2] && prior.end == end && prior.query == query {
		selected := prior.matches[prior.selected]
		m.completion.pinned = true
		for i, candidate := range m.completion.matches {
			if candidate.description == selected.description {
				m.completion.selected = i
				return true
			}
		}
		// A later batch can push a manually selected match out of the top 20.
		// Keep it available until the user moves the selection or edits the query.
		if len(m.completion.matches) == fileMatchLimit {
			m.completion.matches = m.completion.matches[:fileMatchLimit-1]
		}
		m.completion.selected = len(m.completion.matches)
		m.completion.matches = append(m.completion.matches, selected)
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

func (m *screen) clearFileCompletion() {
	if m.fileScan != nil {
		m.fileScan.cancel()
		m.fileScan = nil
	}
	m.fileDir = ""
	m.filePaths, m.filePreview = nil, nil
}

const fileMatchLimit = 20

func fileMatches(paths []string, query string) []slashCommand {
	dir, term := splitFileQuery(query)
	term = strings.ToLower(term)
	queryRunes := []rune(term)

	type match struct {
		path               string
		tier, score, depth int
		directory          bool
	}
	compare := func(a, b match) int {
		if order := cmp.Compare(a.tier, b.tier); order != 0 {
			return order
		}
		if order := cmp.Compare(a.score, b.score); order != 0 {
			return order
		}
		if order := cmp.Compare(a.depth, b.depth); order != 0 {
			return order
		}
		if a.directory != b.directory {
			if a.directory {
				return -1
			}
			return 1
		}
		return strings.Compare(a.path, b.path)
	}
	matches := make([]match, 0, fileMatchLimit)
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
		tier, score, ok := fileMatchScore(relative, term, queryRunes)
		if !ok {
			continue
		}
		hit := match{path: name, tier: tier, score: score, depth: depth, directory: strings.HasSuffix(name, "/")}
		if len(matches) == fileMatchLimit && compare(hit, matches[fileMatchLimit-1]) >= 0 {
			continue
		}
		index, _ := slices.BinarySearchFunc(matches, hit, compare)
		if len(matches) < fileMatchLimit {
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

func fileMatchScore(relative, term string, query []rune) (tier, score int, ok bool) {
	label := strings.ToLower(path.Base(relative))
	switch {
	case term == "", label == term:
		return 0, 0, true
	case strings.HasPrefix(label, term):
		return 1, 0, true
	}
	if at := strings.Index(label, term); at >= 0 {
		return 2, at, true
	}
	if score, ok := scoreModelTerm(query, []rune(label)); ok {
		return 3, score, true
	}
	if !strings.Contains(relative, "/") {
		return 0, 0, false
	}
	fullPath := strings.ToLower(relative)
	if at := strings.Index(fullPath, term); at >= 0 {
		return 4, at, true
	}
	score, ok = scoreModelTerm(query, []rune(fullPath))
	return 5, score, ok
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
	cursor := utf8.RuneCountInString(beforeCursor)
	if directory && quoted {
		cursor-- // Keep searching inside the closing quote.
	}
	m.editor.SetPosition(row, cursor)
	m.recall, m.draft = len(m.history), ""
	m.completion = slashCompletion{}
	if directory {
		m.updateCompletion()
	} else {
		m.clearFileCompletion()
	}
}
