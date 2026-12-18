package cli

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// A render span is a panel, image, help block, or group of chunks wrapped
// together. Its chunk index distinguishes even identical parts of the history.
type transcriptSpan struct {
	chunk int
	panel transcriptPanel
	row   int
	lines []string
}

type transcriptLayout struct {
	spans []transcriptSpan
	from  int
}

func (l *transcriptLayout) start(chunk int, panel transcriptPanel, rendered string) {
	row := 0
	if n := len(l.spans); n != 0 {
		previous := &l.spans[n-1]
		text := rendered[l.from:]
		if text != "" {
			previous.lines = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		}
		row = previous.row + strings.Count(text, "\n")
	}
	l.from = len(rendered)
	if chunk >= 0 {
		l.spans = append(l.spans, transcriptSpan{chunk: chunk, panel: panel, row: row})
	}
}

type transcriptAnchor struct {
	chunk      int
	textBefore int
	blank      bool
	blankAbove int
}

func (s transcriptSpan) textCount(line string) int {
	line = ansi.Strip(line)
	switch s.panel {
	case userPanel:
		line = strings.TrimPrefix(line, "› ")
	case commandPanel, commandOKPanel, commandErrorPanel:
		line = strings.TrimPrefix(line, "│ ")
	}
	count := 0
	for _, r := range line {
		if !unicode.IsSpace(r) {
			count++
		}
	}
	return count
}

func (l transcriptLayout) anchorAt(row int) *transcriptAnchor {
	for _, span := range l.spans {
		offset := row - span.row
		if offset < 0 || offset >= len(span.lines) {
			continue
		}
		anchor := &transcriptAnchor{chunk: span.chunk, blank: span.textCount(span.lines[offset]) == 0}
		for _, line := range span.lines[:offset] {
			count := span.textCount(line)
			anchor.textBefore += count
			if count == 0 {
				anchor.blankAbove++
			} else {
				anchor.blankAbove = 0
			}
		}
		return anchor
	}
	return nil
}

func (l transcriptLayout) rowOf(anchor *transcriptAnchor) (int, bool) {
	for _, span := range l.spans {
		if span.chunk != anchor.chunk || len(span.lines) == 0 {
			continue
		}
		row, count := 0, 0
		if anchor.blank {
			for row < len(span.lines) && count < anchor.textBefore {
				count += span.textCount(span.lines[row])
				row++
			}
			for blank := 0; blank < anchor.blankAbove && row+1 < len(span.lines) && span.textCount(span.lines[row+1]) == 0; blank++ {
				row++
			}
		} else {
			for row < len(span.lines) {
				next := count + span.textCount(span.lines[row])
				if next > anchor.textBefore {
					break
				}
				count = next
				row++
			}
		}
		return span.row + min(row, len(span.lines)-1), true
	}
	return 0, false
}
