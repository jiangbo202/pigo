package cli

import (
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	minStreamFrameInterval = 16 * time.Millisecond
	maxStreamFrameInterval = 100 * time.Millisecond
)

type streamFrameTick struct{ due time.Time }

type streamFrames struct {
	last    time.Time
	costs   [5]time.Duration
	samples int
	pending *streamFrameTick
}

// Content frames wait twice the recent median cost. Keyboard and mouse events
// keep using the rendered viewport while a content frame is pending.
func (f *streamFrames) interval() time.Duration {
	if f.samples == 0 {
		return minStreamFrameInterval
	}
	costs := f.costs
	recent := costs[:min(f.samples, len(costs))]
	slices.Sort(recent)
	return max(minStreamFrameInterval, min(maxStreamFrameInterval, 2*recent[len(recent)/2]))
}

func (f *streamFrames) record(start time.Time, cost time.Duration) {
	f.last = start
	f.costs[f.samples%len(f.costs)] = cost
	f.samples++
}

func (m *screen) scheduleStreamFrame(now time.Time) tea.Cmd {
	if m.streamFrames.pending != nil {
		return nil
	}
	due := m.streamFrames.last.Add(m.streamFrames.interval())
	if !due.After(now) {
		m.renderStreamFrame()
		return nil
	}
	tick := &streamFrameTick{due: due}
	m.streamFrames.pending = tick
	return tea.Tick(tick.due.Sub(now), func(time.Time) tea.Msg { return tick })
}

func (m *screen) renderStreamFrame() {
	start := time.Now()
	m.refresh(m.followingLatest())
	if m.regular {
		m.renderRegularTail()
	}
	m.streamFrames.record(start, time.Since(start))
}

func (chunk screenOutput) streamFragment() bool {
	return (chunk.markdown || chunk.thinking) && !chunk.help && chunk.panel == noPanel && chunk.image == nil
}
