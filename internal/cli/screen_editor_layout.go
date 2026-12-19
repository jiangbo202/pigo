package cli

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Bubbles owns the draft and editing commands. Share a visual layout while
// navigating and drawing multiline drafts or drafts with wide spaces.
type promptEditor struct {
	textarea.Model
	prompt        func(int) string
	value         string
	valueKnown    bool
	layout        *editorLayout
	layoutChecked bool
	top           int
	preferredCell int
	keepCell      bool
}

type editorLayout struct {
	value      string
	width      int
	rows       []editorRow
	lineStarts []int
	wrapped    map[string][]editorRow
}

type editorRow struct {
	text        string
	line, start int // Logical line and rune offset in that line.
	cells       int
}

func (e *promptEditor) SetPromptFunc(width int, prompt func(int) string) {
	e.prompt = prompt
	e.Model.SetPromptFunc(width, prompt)
}

func (e *promptEditor) SetWidth(width int) {
	previous := e.Width()
	e.Model.SetWidth(width)
	if previous != e.Width() {
		e.layoutChecked, e.keepCell = false, false
	}
}

func (e *promptEditor) SetValue(value string) {
	e.Model.SetValue(value)
	e.valueKnown = false
	e.layoutChecked, e.keepCell, e.top = false, false, 0
}

func (e *promptEditor) Value() string {
	if !e.valueKnown {
		e.value, e.valueKnown = e.Model.Value(), true
	}
	return e.value
}

func (e *promptEditor) Reset() {
	e.Model.Reset()
	e.value, e.valueKnown = "", true
	e.layout, e.layoutChecked, e.keepCell, e.top = nil, false, false, 0
}

func (e *promptEditor) SetPosition(line, column int) {
	// Start at the correct edge before crossing a logical newline through
	// the underlying editor. Its own soft wrapping remains internal.
	for e.Line() > line {
		e.Model.CursorStart()
		e.Model.CursorUp()
	}
	for e.Line() < line {
		e.Model.CursorEnd()
		e.Model.CursorDown()
	}
	e.SetCursor(column)
}

func (e *promptEditor) SetCursor(column int) {
	e.Model.SetCursor(column)
	e.keepCell = false
}

func (e *promptEditor) CursorStart() {
	e.SetCursor(0)
}

func (e *promptEditor) CursorEnd() {
	e.Model.CursorEnd()
	e.keepCell = false
}

func (e *promptEditor) CursorUp() {
	if !e.moveVisual(-1) {
		e.Model.CursorUp()
	}
}

func (e *promptEditor) Update(msg tea.Msg) tea.Cmd {
	if keys, ok := msg.(tea.KeyMsg); ok && e.Focused() {
		switch {
		case key.Matches(keys, e.KeyMap.LinePrevious):
			if e.moveVisual(-1) {
				return nil
			}
		case key.Matches(keys, e.KeyMap.LineNext):
			if e.moveVisual(1) {
				return nil
			}
		case key.Matches(keys, e.KeyMap.CharacterBackward):
			if e.moveCharacter(-1) {
				return nil
			}
		case key.Matches(keys, e.KeyMap.CharacterForward):
			if e.moveCharacter(1) {
				return nil
			}
		}
		e.keepCell = false
	}
	var cmd tea.Cmd
	e.Model, cmd = e.Model.Update(msg)
	e.valueKnown, e.layoutChecked = false, false
	return cmd
}

func (e *promptEditor) visualLayout() *editorLayout {
	if e.layoutChecked {
		return e.layout
	}
	e.layoutChecked = true
	value := e.Value()
	if e.LineCount() == 1 && !strings.ContainsRune(value, '\u3000') {
		e.layout, e.top = nil, 0
		return nil
	}
	if e.layout != nil && e.layout.value == value && e.layout.width == e.Width() {
		return e.layout
	}
	layout := &editorLayout{value: value, width: e.Width(), wrapped: make(map[string][]editorRow)}
	var previous map[string][]editorRow
	if e.layout != nil && e.layout.width == layout.width {
		previous = e.layout.wrapped
	}
	line := 0
	for text := range strings.SplitSeq(value, "\n") {
		layout.lineStarts = append(layout.lineStarts, len(layout.rows))
		rows := layout.wrapped[text]
		if rows == nil {
			rows = previous[text]
			if rows == nil {
				// A reused row should retain only its line, not a previous draft.
				rows = wrapEditorLine(strings.Clone(text), layout.width)
			}
			layout.wrapped[text] = rows
		}
		for _, row := range rows {
			row.line = line
			layout.rows = append(layout.rows, row)
		}
		line++
	}
	layout.lineStarts = append(layout.lineStarts, len(layout.rows))
	e.layout = layout
	return layout
}

// Wrap before a grapheme would overflow. A preceding space is a break
// opportunity, but is kept verbatim and counted at its actual cell width.
func wrapEditorLine(text string, width int) []editorRow {
	var rows []editorRow
	start, startRune, position, cells := 0, 0, 0, 0
	breakAt, breakRune, breakCells := 0, 0, 0
	state := -1
	for rest := text; rest != ""; {
		at := len(text) - len(rest)
		cluster, remaining, clusterWidth, nextState := ansi.FirstGraphemeCluster(rest, state)
		rest, state = remaining, nextState
		if cells+clusterWidth > width && at > start {
			if breakAt > start && cells-breakCells+clusterWidth <= width {
				rows = append(rows, editorRow{text: text[start:breakAt], start: startRune, cells: breakCells})
				start, startRune, cells = breakAt, breakRune, cells-breakCells
			} else {
				rows = append(rows, editorRow{text: text[start:at], start: startRune, cells: cells})
				start, startRune, cells = at, position, 0
			}
			breakAt = 0
		}
		position += utf8.RuneCountInString(cluster)
		cells += clusterWidth
		if first, _ := utf8.DecodeRuneInString(cluster); unicode.IsSpace(first) {
			breakAt, breakRune, breakCells = len(text)-len(rest), position, cells
		}
	}
	rows = append(rows, editorRow{text: text[start:], start: startRune, cells: cells})
	if cells >= width {
		// A cursor at the end of a full row needs its own terminal cell.
		rows = append(rows, editorRow{start: position})
	}
	return rows
}

func (l *editorLayout) cursor(line, column int) (int, int) {
	first, end := l.lineStarts[line], l.lineStarts[line+1]
	row := first + sort.Search(end-first, func(i int) bool {
		return l.rows[first+i].start > column
	}) - 1
	return row, column - l.rows[row].start
}

func (r editorRow) cursorText(column int) (before, cursor, after string) {
	state := -1
	for rest := r.text; rest != ""; {
		cluster, next, _, nextState := ansi.FirstGraphemeCluster(rest, state)
		length := utf8.RuneCountInString(cluster)
		if column < length {
			return r.text[:len(r.text)-len(rest)], cluster, next
		}
		column -= length
		rest, state = next, nextState
	}
	return r.text, " ", ""
}

func (r editorRow) columnAtCell(cell int) int {
	col, state := r.start, -1
	for rest := r.text; rest != ""; {
		cluster, next, width, nextState := ansi.FirstGraphemeCluster(rest, state)
		if width > cell {
			break
		}
		cell -= width
		col += utf8.RuneCountInString(cluster)
		rest, state = next, nextState
	}
	return col
}

func (e *promptEditor) LineInfo() textarea.LineInfo {
	base := e.Model.LineInfo()
	layout := e.visualLayout()
	if layout == nil {
		return base
	}
	line := e.Line()
	index, column := layout.cursor(line, base.StartColumn+base.ColumnOffset)
	row := layout.rows[index]
	before, _, _ := row.cursorText(column)
	first, end := layout.lineStarts[line], layout.lineStarts[line+1]
	return textarea.LineInfo{
		Width: utf8.RuneCountInString(row.text), CharWidth: row.cells,
		Height: end - first, RowOffset: index - first, StartColumn: row.start,
		ColumnOffset: column, CharOffset: ansi.StringWidth(before),
	}
}

func (e *promptEditor) moveVisual(delta int) bool {
	layout := e.visualLayout()
	if layout == nil {
		return false
	}
	base := e.Model.LineInfo()
	index, column := layout.cursor(e.Line(), base.StartColumn+base.ColumnOffset)
	target := index + delta
	if target < 0 || target >= len(layout.rows) {
		return true
	}
	cell := e.preferredCell
	if !e.keepCell {
		before, _, _ := layout.rows[index].cursorText(column)
		cell = ansi.StringWidth(before)
	}
	row := layout.rows[target]
	col := cell
	if target+1 < layout.lineStarts[row.line+1] {
		// The position after a soft-wrapped row belongs to its next row.
		col = min(col, max(0, row.cells-1))
	}
	e.SetPosition(row.line, row.columnAtCell(col))
	e.preferredCell, e.keepCell = cell, true
	return true
}

func (e *promptEditor) moveCharacter(delta int) bool {
	layout := e.visualLayout()
	if layout == nil {
		return false
	}
	base := e.Model.LineInfo()
	line, column := e.Line(), base.StartColumn+base.ColumnOffset+delta
	lineEnd := func(line int) int {
		last := layout.rows[layout.lineStarts[line+1]-1]
		return last.start + utf8.RuneCountInString(last.text)
	}
	if column < 0 && line > 0 {
		line--
		column = lineEnd(line)
	} else if column > lineEnd(line) && line+1 < e.LineCount() {
		line++
		column = 0
	}
	e.SetPosition(line, column)
	return true
}

func (e *promptEditor) View() string {
	layout := e.visualLayout()
	if layout == nil {
		return e.Model.View()
	}
	base := e.Model.LineInfo()
	index, column := layout.cursor(e.Line(), base.StartColumn+base.ColumnOffset)
	height := e.Height()
	e.top = min(e.top, index)
	e.top = max(e.top, index-height+1)
	style := e.BlurredStyle
	if e.Focused() {
		style = e.FocusedStyle
	}
	var out strings.Builder
	for i := e.top; i < e.top+height; i++ {
		if i != e.top {
			out.WriteByte('\n')
		}
		prompt := style.Prompt.Inherit(style.Base).Inline(true).Render(e.prompt(i))
		out.WriteString(prompt)
		textStyle := style.Text.Inherit(style.Base).Inline(true)
		text := ""
		if i < len(layout.rows) {
			row := layout.rows[i]
			if row.line == e.Line() {
				textStyle = style.CursorLine.Inherit(style.Base).Inline(true)
			}
			text = textStyle.Render(row.text)
			if i == index {
				before, char, after := row.cursorText(column)
				cursor := e.Cursor
				cursor.TextStyle = textStyle
				cursor.SetChar(char)
				text = textStyle.Render(before) + cursor.View() + textStyle.Render(after)
			}
		}
		text = ansi.Truncate(text, layout.width, "")
		out.WriteString(text)
		out.WriteString(textStyle.Render(strings.Repeat(" ", max(0, layout.width-ansi.StringWidth(text)))))
	}
	return out.String()
}
