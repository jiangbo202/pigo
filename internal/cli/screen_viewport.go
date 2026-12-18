package cli

import (
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

// The stable prefix and the changing tail share a single row index without
// copying the prefix's row slice into each frame.
type transcriptFrame struct {
	prefix []string
	tail   []string
}

func (f transcriptFrame) len() int {
	return len(f.prefix) + len(f.tail)
}

func (f transcriptFrame) row(index int) string {
	if index < len(f.prefix) {
		return f.prefix[index]
	}
	return f.tail[index-len(f.prefix)]
}

type transcriptViewport struct {
	Width, Height   int
	YOffset         int
	MouseWheelDelta int
	frame           transcriptFrame
	view            transcriptViewportView
}

type transcriptViewportView struct {
	width, height, offset int
	text                  string
}

func (p *transcriptViewport) setFrame(frame transcriptFrame) {
	p.frame = frame
	p.view = transcriptViewportView{}
}

func (p transcriptViewport) TotalLineCount() int { return p.frame.len() }
func (p transcriptViewport) maxOffset() int      { return max(0, p.TotalLineCount()-p.Height) }
func (p transcriptViewport) AtBottom() bool      { return p.YOffset >= p.maxOffset() }
func (p *transcriptViewport) GotoBottom()        { p.YOffset = p.maxOffset() }
func (p *transcriptViewport) GotoTop()           { p.YOffset = 0 }

func (p *transcriptViewport) SetYOffset(offset int) {
	p.YOffset = min(max(0, offset), p.maxOffset())
}

func (p transcriptViewport) ScrollPercent() float64 {
	if bottom := p.maxOffset(); bottom > 0 {
		return min(1, float64(p.YOffset)/float64(bottom))
	}
	return 1
}

func (p *transcriptViewport) scrollMouse(msg tea.MouseMsg) {
	if msg.Action != tea.MouseActionPress || msg.Shift {
		return
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		p.SetYOffset(p.YOffset - p.MouseWheelDelta)
	case tea.MouseButtonWheelDown:
		p.SetYOffset(p.YOffset + p.MouseWheelDelta)
	}
}

func (p *transcriptViewport) View() string {
	if p.view.width == p.Width && p.view.height == p.Height && p.view.offset == p.YOffset {
		return p.view.text
	}
	// Let Bubbles size and clip the visible content. Its SetContent measures
	// each supplied line, so only pass rows that are actually on screen.
	visible := viewport.Model{Width: p.Width, Height: p.Height}
	var rows strings.Builder
	for i := p.YOffset; i < min(p.YOffset+p.Height, p.TotalLineCount()); i++ {
		if i > p.YOffset {
			rows.WriteByte('\n')
		}
		rows.WriteString(p.frame.row(i))
	}
	visible.SetContent(rows.String())
	p.view = transcriptViewportView{width: p.Width, height: p.Height, offset: p.YOffset, text: visible.View()}
	return p.view.text
}
