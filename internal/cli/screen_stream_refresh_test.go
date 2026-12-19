package cli

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/resources"
)

func TestStreamFrameIntervalUsesRecentMedian(t *testing.T) {
	var f streamFrames
	check := func(want time.Duration) {
		t.Helper()
		if got := f.interval(); got != want {
			t.Fatalf("frame interval %s, want %s", got, want)
		}
	}
	check(16 * time.Millisecond)
	for _, ms := range []int{2, 2, 160, 2, 2} {
		f.record(time.Now(), time.Duration(ms)*time.Millisecond)
	}
	check(16 * time.Millisecond)
	for range 5 {
		f.record(time.Now(), 35*time.Millisecond)
	}
	check(70 * time.Millisecond)
	for range 5 {
		f.record(time.Now(), 60*time.Millisecond)
	}
	check(100 * time.Millisecond)
}

func TestStreamFrameKeepsScrollResponsiveAndFlushesOnCompletion(t *testing.T) {
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "1" }}}, nil, resources.Theme{})
	m.cancel = func() {}
	for i := range 50 {
		m.log.append(screenOutput{text: fmt.Sprintf("历史消息%02d\n", i), panel: userPanel})
	}
	m.refresh(true)
	m.streamFrames.record(time.Now().Add(time.Second), 40*time.Millisecond)
	previous := m.pager.YOffset
	m.Update(screenOutput{text: "流式片段甲", markdown: true})
	tick := m.streamFrames.pending
	if tick == nil {
		t.Fatal("fast-arriving fragment did not wait for a scheduled frame")
	}
	m.Update(screenOutput{text: "和乙", markdown: true})
	if m.streamFrames.pending != tick || strings.Contains(m.pager.View(), "流式片段") {
		t.Fatal("fragments did not coalesce into one content frame")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	pageOffset := m.pager.YOffset
	if pageOffset >= previous || m.streamFrames.pending != tick {
		t.Fatal("PageUp did not move immediately over the current frame")
	}
	m.pager.MouseWheelDelta = 3
	m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	offset, reading := m.pager.YOffset, m.pager.View()
	if offset >= pageOffset || m.streamFrames.pending != tick {
		t.Fatal("the mouse wheel did not move immediately over the current frame")
	}
	m.Update(tick)
	if m.pager.YOffset != offset || m.pager.View() != reading {
		t.Fatal("the streamed frame moved the reading position")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlEnd})
	if !strings.Contains(m.pager.View(), "流式片段甲和乙") {
		t.Fatal("returning to the bottom did not show the merged content")
	}
	m.streamFrames.record(time.Now().Add(time.Second), 40*time.Millisecond)
	m.Update(screenOutput{text: "与最终片段", markdown: true})
	stale := m.streamFrames.pending
	m.result = make(chan screenResult, 1)
	m.result <- screenResult{}
	m.Update(screenDone{})
	if stale == nil || m.streamFrames.pending != nil || !strings.Contains(m.pager.View(), "与最终片段") {
		t.Fatal("run completion did not flush the pending output")
	}
	last := m.streamFrames.last
	m.Update(stale)
	if m.streamFrames.last != last {
		t.Fatal("a retired timer rendered another frame")
	}
}

func TestRegularStreamFrameReusesTailUntilTimer(t *testing.T) {
	m := newScreen(t.Context(), invocation{
		App: App{Env: func(string) string { return "1" }}, settings: config.Settings{TUIMode: "regular"},
	}, nil, resources.Theme{})
	m.cancel = func() {}
	m.Update(screenOutput{text: "初始回复", markdown: true})
	m.streamFrames.record(time.Now().Add(time.Second), 40*time.Millisecond)
	m.Update(screenOutput{text: "的下一段", markdown: true})
	if tick := m.streamFrames.pending; tick == nil || strings.Contains(m.View(), "的下一段") {
		t.Fatal("ordinary mode rendered the pending fragment before its timer")
	}
	m.Update(m.streamFrames.pending)
	if !strings.Contains(m.View(), "初始回复的下一段") {
		t.Fatal("ordinary mode did not render the pending fragment")
	}
}
