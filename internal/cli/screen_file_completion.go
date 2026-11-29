package cli

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var fileDraft = regexp.MustCompile(`(?:^|\s)(@(?:"([^"\r\n]*)|((?:[^\s"'\\]|\\[^\r\n])*)))$`)
var fileDraftTail = regexp.MustCompile(`^(?:[^\s"'\\]|\\[^\r\n])*`)
var escapeFileReference = strings.NewReplacer(`\`, `\\`, " ", `\ `, "'", `\'`, `"`, `\"`)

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
		query = line[match[4]:match[5]]
		if quote := strings.IndexByte(line[cursor:], '"'); quote >= 0 {
			end += quote + 1
		}
	} else {
		query = escapedPathChar.ReplaceAllString(line[match[6]:match[7]], "$1")
		end += len(fileDraftTail.FindString(line[cursor:]))
	}
	if m.filePaths == nil {
		m.filePaths = workspacePaths(m.run.workspace.CWD)
		if m.filePaths == nil {
			m.filePaths = []string{}
		}
	}
	m.completion = slashCompletion{file: true, start: match[2], end: end, matches: fileMatches(m.filePaths, query)}
	return true
}

func fileMatches(paths []string, query string) []slashCommand {
	query = strings.TrimPrefix(query, "./")
	dir, term := "", query
	if split := strings.LastIndexByte(query, '/'); split >= 0 {
		dir, term = query[:split+1], query[split+1:]
	}
	term = strings.ToLower(term)

	type match struct {
		path  string
		score int
		depth int
	}
	var matches []match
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
		matches = append(matches, match{path: name, score: score, depth: depth})
	}
	slices.SortFunc(matches, func(a, b match) int {
		if order := cmp.Compare(a.score, b.score); order != 0 {
			return order
		}
		if order := cmp.Compare(a.depth, b.depth); order != 0 {
			return order
		}
		return strings.Compare(a.path, b.path)
	})
	limit := min(20, len(matches))
	result := make([]slashCommand, 0, limit)
	for _, hit := range matches[:limit] {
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
	replacement := "@" + escapeFileReference.Replace(path)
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
	m.editor.SetCursor(utf8.RuneCountInString(beforeCursor))
	m.recall, m.draft = len(m.history), ""
	m.completion = slashCompletion{}
	if directory {
		m.updateCompletion()
	}
}
