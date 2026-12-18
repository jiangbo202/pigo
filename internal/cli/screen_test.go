package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/session"
)

func TestScreenApprovalRequiresExplicitKey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newScreen(ctx, invocation{App: App{Env: func(string) string { return "1" }}}, nil, resources.Theme{})
	answer := make(chan bool, 1)
	request := confirmation{name: "write", answer: answer}

	m.Update(request)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}, Paste: true})
	if m.review == nil || len(answer) != 0 {
		t.Fatal("pasted y answered the confirmation")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(answer) != 1 || <-answer {
		t.Fatal("Enter must deny a pending request")
	}

	m.Update(request)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if len(answer) != 1 || !<-answer {
		t.Fatal("the explicit y key must approve")
	}

	m.canceling = true
	m.Update(request)
	if m.review != nil {
		t.Fatal("a pending confirmation reappeared after cancellation")
	}
}

func TestScreenDisplaysSavedUserAndAssistantMessages(t *testing.T) {
	journal := session.NewMemory(t.TempDir())
	service := session.Service{Journal: journal}
	if err := service.Begin("之前的提问", journal.Header.Workspace); err != nil {
		t.Fatal(err)
	}
	reply := model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: "之前的回答"}}, Reasoning: "internal model reasoning"}
	if err := service.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &reply}); err != nil {
		t.Fatal(err)
	}
	if err := service.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}); err != nil {
		t.Fatal(err)
	}

	agentDir := t.TempDir()
	run := invocation{App: App{Env: func(string) string { return "1" }}, agentDir: agentDir}
	m := newScreen(t.Context(), run, journal, resources.Theme{})
	if view := m.View(); !strings.Contains(view, "之前的提问") || !strings.Contains(view, "之前的回答") || !strings.Contains(view, reply.Reasoning) {
		t.Fatalf("unexpected resumed view: %q", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := m.editor.Value(); got != "之前的提问" {
		t.Fatalf("up after resume = %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if got := m.editor.Value(); got != "" {
		t.Fatalf("down after resume = %q", got)
	}
	if strings.Contains(m.log.latestReply, reply.Reasoning) {
		t.Fatal("copyable reply contains thinking text")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if view := m.View(); !strings.Contains(view, "Thinking...") || strings.Contains(view, reply.Reasoning) {
		t.Fatalf("unexpected collapsed view: %q", view)
	}
	settings, _, err := config.LoadSettings(agentDir, config.Workspace{CWD: journal.Header.Workspace, Root: journal.Header.Workspace}, func(string) string { return "" }, "fixture/model")
	if err != nil || !settings.HideThinkingBlock {
		t.Fatalf("thinking visibility was not saved: %v", err)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if view := m.View(); !strings.Contains(view, reply.Reasoning) {
		t.Fatalf("thinking did not expand: %q", view)
	}
}

func TestScreenModelControlsFollowSelectedModel(t *testing.T) {
	registry, err := model.NewRegistry(model.Provider{
		ID: "fixture", Protocol: "test", Credential: "FIXTURE_KEY", Client: modeClient(nil),
		Models: []model.Metadata{
			{ID: "plain", ContextTokens: 10000, MaxOutputTokens: 100},
			{ID: "options", ContextTokens: 10000, MaxOutputTokens: 100, Capabilities: &model.Capabilities{
				ThinkingLevels: []model.Thinking{"low", "high"}, FastMode: true,
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	run := invocation{App: App{Env: func(string) string { return "1" }, Models: registry}, modelOverride: "fixture/options"}
	m := newScreen(t.Context(), run, nil, resources.Theme{})
	if view := m.View(); !strings.Contains(view, "thinking low") || !strings.Contains(view, "fast off") {
		t.Fatalf("supported options missing from status: %q", view)
	}
	if _, opened := m.openPreference("/thinking"); !opened || strings.Join(m.preferences.items, ",") != "low,high" {
		t.Fatal("thinking picker must only offer the selected model's levels")
	}

	run.modelOverride = "fixture/plain"
	m = newScreen(t.Context(), run, nil, resources.Theme{})
	if view := m.View(); strings.Contains(view, "thinking") || strings.Contains(view, "fast off") {
		t.Fatalf("unsupported options shown in status: %q", view)
	}
	for _, command := range []string{"/thinking", "/fast"} {
		if _, opened := m.openPreference(command); opened {
			t.Fatalf("opened unsupported %s picker", command)
		}
	}
}

func TestScreenMarkdownCanSwitchToSource(t *testing.T) {
	run := invocation{App: App{Env: func(string) string { return "1" }}}
	m := newScreen(t.Context(), run, nil, resources.Theme{})
	reply := "## 标题\n\n**加粗**和 `fmt.Println`\n\n- 一个项目\n\n```go\npackage main\n```\n"
	m.log.append(screenOutput{text: reply, markdown: true})
	m.append("tool output **literal**\n")
	m.refresh(true)
	view := m.View()
	for _, expected := range []string{"标题", "加粗", "fmt.Println", "•", "package main", "**literal**"} {
		if !strings.Contains(view, expected) {
			t.Fatalf("preview is missing %q: %q", expected, view)
		}
	}
	if strings.Contains(view, "**加粗**") || strings.Contains(view, "```go") || strings.Contains(view, "\x1b[") {
		t.Fatalf("unexpected markup or escape in colorless preview: %q", view)
	}

	m.Update(tea.MouseMsg{X: m.width - 3, Y: 0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if view := m.View(); !strings.Contains(view, "**加粗**") || !strings.Contains(view, "```go") {
		t.Fatalf("click did not switch to Markdown source: %q", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyF2})
	if !strings.Contains(m.View(), "[ Source") || strings.Contains(m.View(), "**加粗**") {
		t.Fatal("F2 did not return to the preview")
	}
}

func TestScreenArrowsRecallEditableInputAndPreserveMultilineNavigation(t *testing.T) {
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "1" }}}, nil, resources.Theme{})
	m.editor.Focus()
	m.history = []string{"第一条", "第二条"}
	m.recall = len(m.history)
	m.editor.SetValue("草稿\n第二行")
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }

	press(tea.KeyUp)
	if m.editor.Line() != 0 || m.editor.Value() != "草稿\n第二行" {
		t.Fatal("up should move within the draft")
	}
	m.editor.CursorStart()
	press(tea.KeyUp)
	press(tea.KeyUp)
	if got := m.editor.Value(); got != "第一条" {
		t.Fatalf("older input = %q", got)
	}
	press(tea.KeyDown)
	if got := m.editor.Value(); got != "第二条" {
		t.Fatalf("newer input = %q", got)
	}
	press(tea.KeyDown)
	if got := m.editor.Value(); got != "草稿\n第二行" {
		t.Fatalf("restored draft = %q", got)
	}
	m.resetEditor()
	press(tea.KeyUp)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("补充")})
	press(tea.KeyDown)
	if got := m.editor.Value(); got != "第二条补充" || m.history[1] != "第二条" {
		t.Fatalf("edited input = %q, history = %q", got, m.history)
	}
}

func TestScreenJumpToLatestAppearsOnlyAboveBottom(t *testing.T) {
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "1" }}}, nil, resources.Theme{})
	m.append(strings.Repeat("earlier message\n", 65) + "latest message\n")
	m.refresh(true)
	hint := "Latest message · " + latestShortcut()
	if strings.Contains(m.View(), hint) {
		t.Fatal("jump hint is visible at the bottom")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	divider := m.pager.Height + 2
	rows := strings.Split(m.View(), "\n")
	if !strings.Contains(rows[divider], hint) {
		t.Fatal("jump hint is missing above the editor")
	}
	offset := m.pager.YOffset
	m.Update(screenOutput{text: "streamed after scrolling\n"})
	if m.pager.YOffset != offset || m.pager.AtBottom() {
		t.Fatal("stream output displaced a reader in scrollback")
	}

	_, start := m.latestButton(m.width - 1)
	m.Update(tea.MouseMsg{Y: divider, X: start - 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.pager.AtBottom() {
		t.Fatal("click outside the hint jumped to the bottom")
	}
	m.Update(tea.MouseMsg{Y: divider, X: start + 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.pager.AtBottom() || strings.Contains(m.View(), hint) {
		t.Fatal("click did not return to the latest message")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlEnd})
	if !m.pager.AtBottom() {
		t.Fatal("Ctrl+End did not return to the latest message")
	}
}

func TestTranscriptPanelsFillEachVisualRow(t *testing.T) {
	var log transcriptLog
	log.append(screenOutput{panel: userPanel, text: "中文🙂\n"})
	log.append(screenOutput{panel: commandOKPanel, text: "Success\n\n" + strings.Repeat("中", 28) + "\n"})
	log.append(screenOutput{markdown: true, text: "normal reply\n"})
	for _, width := range []int{14, 70} {
		rows := strings.Split(strings.TrimSuffix(log.render(width, true, true, false, true), "\n"), "\n")
		if len(rows) < 5 {
			t.Fatalf("width %d: missing tool rows: %q", width, rows)
		}
		for i, row := range rows[:len(rows)-1] {
			if ansi.StringWidth(row) != width || !strings.HasSuffix(row, "\x1b[0m") ||
				!strings.Contains(row, "48;") {
				t.Fatalf("row %d at width %d is not a complete color block: %q", i, width, row)
			}
		}
		if strings.TrimSpace(ansi.Strip(rows[2])) != "│" {
			t.Fatalf("blank tool line lost its background or prefix: %q", rows[2])
		}
		if rows[len(rows)-1] != "normal reply" {
			t.Fatalf("background leaked into the reply: %q", rows[len(rows)-1])
		}
	}
}

func TestScreenHelpAlignsAndReflows(t *testing.T) {
	run := invocation{App: App{Env: func(string) string { return "1" }}}
	m := newScreen(t.Context(), run, nil, resources.Theme{})
	text := run.screenHelp(nil)
	wide := renderHelp(text, 126, true)
	for _, label := range []string{"Commands", "Keyboard shortcuts", "/model [provider/model-id]", latestShortcut()} {
		if !strings.Contains(wide, label) {
			t.Fatalf("missing %q in help", label)
		}
	}
	if !strings.Contains(wide, "\x1b[95mCommands") || !strings.Contains(wide, "\x1b[96mEnter") {
		t.Fatal("help headings and keys were not highlighted")
	}
	for _, width := range []int{26, 80, 126} {
		for _, line := range strings.Split(renderHelp(text, width, true), "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatalf("width %d: overlong help row: %q", width, line)
			}
		}
	}
	if !strings.Contains(strings.Split(wide, "\n")[1], "Keyboard shortcuts") {
		t.Fatal("wide help headings are not on the same row")
	}
	narrow := renderHelp(text, 80, false)
	for _, command := range []string{"/new", "/resume [id]", "/tree", "/fork", "/clone", "/login", "/logout"} {
		found := false
		for _, row := range strings.Split(narrow, "\n") {
			if strings.HasPrefix(row, command+"    ") {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("command %s does not have its own row", command)
		}
	}

	m.Update(screenOutput{help: true, text: text})
	if !strings.Contains(m.View(), "Commands") {
		t.Fatal("overflowing help should open at the first section")
	}
	m.resize(130, 24)
	m.pager.GotoTop()
	if !strings.Contains(m.View(), "Keyboard shortcuts") {
		t.Fatal("help did not reflow on resize")
	}
}

func TestScreenCompletesSlashCommandsWithoutSubmitting(t *testing.T) {
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "1" }}}, nil, resources.Theme{})
	m.editor.Focus()
	typeText := func(text string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)}) }
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
	typeText("/h")
	if !strings.Contains(m.View(), "/help") || !strings.Contains(m.View(), "Show commands and shortcuts") {
		t.Fatal("missing displayed /help completion")
	}
	press(tea.KeyTab)
	if m.editor.Value() != "/help" || m.cancel != nil || len(m.completion.matches) != 0 {
		t.Fatal("Tab should fill the command without submitting")
	}
	m.resetEditor()
	typeText("/lo")
	press(tea.KeyDown)
	press(tea.KeyTab)
	typeText(" deepseek")
	if m.editor.Value() != "/logout deepseek" || len(m.completion.matches) != 0 {
		t.Fatal("selected command can be edited with arguments")
	}
	m.resetEditor()
	typeText("/h")
	press(tea.KeyEsc)
	if m.editor.Value() != "/h" || len(m.completion.matches) != 0 {
		t.Fatal("Escape should dismiss suggestions and keep the draft")
	}
}

func TestWorkingStatusDistinguishesSteeringAndFollowUps(t *testing.T) {
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "1" }}}, nil, resources.Theme{})
	if status := m.workingStatus(130); !strings.Contains(status, "Enter steer") ||
		!strings.Contains(status, altShortcut("Enter")+" run after current") {
		t.Fatalf("missing queue shortcut descriptions: %q", status)
	}
	m.pending = &messageQueue{}
	if _, err := m.pending.add("steering", "redirect"); err != nil {
		t.Fatal(err)
	}
	m.followUps = []session.Draft{{Text: "next"}, {Text: "later"}}
	if status := m.workingStatus(140); !strings.Contains(status, "Steering pending: 1") ||
		!strings.Contains(status, "Follow-ups queued: 2") || !strings.Contains(status, altShortcut("↑")+" retrieve") {
		t.Fatalf("missing queue status: %q", status)
	}
}

func TestTranscriptRenderCacheMatchesFullRenderAfterChanges(t *testing.T) {
	var log transcriptLog
	log.append(screenOutput{text: "首个问题\n", panel: userPanel})
	log.append(screenOutput{text: "Some **Markdown**\n\n", markdown: true})
	log.append(screenOutput{text: "Second question\n", panel: userPanel})
	log.append(screenOutput{text: "Reasoning about the reply\n", thinking: true})
	log.append(screenOutput{text: "Streaming ", markdown: true})

	check := func(width int, color, source, hideThinking bool) {
		t.Helper()
		got := log.render(width, color, source, hideThinking, true)
		want := log.render(width, color, source, hideThinking, false)
		if got != want {
			t.Fatalf("cached and full rendering differ at width %d", width)
		}
	}
	check(80, false, false, false)
	if log.prefix.chunks == 0 {
		t.Fatal("no completed transcript prefix was cached")
	}
	log.append(screenOutput{text: "reply\n", markdown: true})
	check(80, false, false, false)
	check(40, false, false, false)
	check(40, true, false, true)
	check(40, true, true, true)
	log.append(screenOutput{text: strings.Repeat("Tool output\n", screenScrollback/11), panel: commandPanel})
	check(40, true, true, true)
}

func TestRegularViewUpdatesCachedTailWhenOutputArrives(t *testing.T) {
	m := newScreen(t.Context(), invocation{
		App:      App{Env: func(string) string { return "1" }},
		settings: config.Settings{TUIMode: "regular"},
	}, nil, resources.Theme{})
	m.Update(screenOutput{text: "first streamed reply", markdown: true})
	if view := m.View(); !strings.Contains(view, "first streamed reply") {
		t.Fatalf("initial transcript missing: %q", view)
	}
	m.Update(screenOutput{text: " with more text", markdown: true})
	if view := m.View(); !strings.Contains(view, "first streamed reply with more text") {
		t.Fatalf("new output did not replace the cached rows: %q", view)
	}
}

func TestTranscriptFrameReusesHistoryAndMatchesFullRender(t *testing.T) {
	var log transcriptLog
	log.append(screenOutput{text: "历史消息\n", panel: userPanel})
	log.append(screenOutput{text: strings.Repeat("工具输出和中文文件名。\n", 18), panel: commandOKPanel})
	log.append(screenOutput{text: "\n**正在生成**", markdown: true})

	check := func(width int, source bool) transcriptFrame {
		t.Helper()
		frame := log.renderFrame(width, true, source, false, nil)
		var layout transcriptLayout
		full := log.renderLayout(width, true, source, false, true, &layout)
		rows := strings.Split(full, "\n")
		if frame.len() != len(rows) {
			t.Fatalf("frame has %d rows, full render has %d", frame.len(), len(rows))
		}
		for i, row := range rows {
			if frame.row(i) != row {
				t.Fatalf("row %d differs: %q vs %q", i, frame.row(i), row)
			}
		}
		p := transcriptViewport{Width: width, Height: 12}
		p.setFrame(frame)
		reference := viewport.New(width, p.Height)
		reference.SetContent(full)
		for _, offset := range []int{0, 5, len(rows) - 1} {
			p.SetYOffset(offset)
			reference.SetYOffset(offset)
			if got, want := p.View(), reference.View(); got != want {
				t.Fatalf("viewport at %d: got %q, want %q", p.YOffset, got, want)
			}
		}
		plain := strings.Split(strings.Trim(ansi.Strip(full), "\n"), "\n")
		plain = plain[max(0, len(plain)-10):]
		for i, row := range plain {
			plain[i] = ansi.Truncate(row, width, "…")
		}
		if got := frame.plainTail(width, 10); strings.Join(got, "\n") != strings.Join(plain, "\n") {
			t.Fatalf("plain tail differs: %q vs %q", got, plain)
		}
		return frame
	}
	before := check(80, false)
	log.append(screenOutput{text: " 输出更新\n\n", markdown: true})
	after := check(80, false)
	if len(before.prefix) == 0 || len(after.prefix) != len(before.prefix) || &before.prefix[0] != &after.prefix[0] {
		t.Fatal("a streamed reply rebuilt unchanged historical rows")
	}
	check(41, true)
	log.append(screenOutput{text: strings.Repeat("移出旧历史\n", screenScrollback/len("移出旧历史\n")), panel: commandPanel})
	log.append(screenOutput{text: "最新输出\n", markdown: true})
	if frame := check(41, true); strings.Contains(frame.row(0), "历史消息") {
		t.Fatal("the frame retained an evicted history row")
	}
}

func TestFullscreenResizeKeepsReadingPosition(t *testing.T) {
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "1" }}}, nil, resources.Theme{})
	resize := func(width, height int) { m.Update(tea.WindowSizeMsg{Width: width, Height: height}) }
	resize(120, 20)
	for i := range 40 {
		m.log.append(screenOutput{panel: userPanel, text: fmt.Sprintf("消息%02d %s\n", i, strings.Repeat("中文", 16))})
	}
	m.refresh(false)
	m.pager.SetYOffset(20)
	top := func() string { return strings.SplitN(m.pager.View(), "\n", 2)[0] }
	for _, width := range []int{120, 45, 77, 120} {
		resize(width, 20)
		if !strings.Contains(top(), "消息20") {
			t.Fatalf("width %d moved away from message 20: %q", width, top())
		}
	}
	resize(120, 120)
	if !m.pager.AtBottom() || m.followingLatest() {
		t.Fatal("a resize that exposes the end should preserve the reader's anchor")
	}
	resize(120, 20)
	if !strings.Contains(top(), "消息20") {
		t.Fatalf("restoring the height moved away from message 20: %q", top())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlEnd})
	resize(45, 20)
	if !m.followingLatest() {
		t.Fatal("resizing after Ctrl+End should keep following the latest message")
	}
}

func TestTranscriptAnchorWithinWrappedRows(t *testing.T) {
	for _, panel := range []transcriptPanel{noPanel, userPanel, commandOKPanel} {
		var log transcriptLog
		log.append(screenOutput{panel: panel, text: "甲甲甲甲甲甲甲甲甲甲乙乙乙乙乙乙乙乙乙乙\n\n\n后续\n"})
		var narrow, wide transcriptLayout
		log.renderLayout(12, true, false, false, true, &narrow)
		log.renderLayout(24, true, false, false, true, &wide)
		for row := range narrow.spans[0].lines {
			anchor := narrow.anchorAt(row)
			mapped, ok := wide.rowOf(anchor)
			if !ok {
				t.Fatalf("panel %d lost anchor at row %d", panel, row)
			}
			back, ok := narrow.rowOf(anchor)
			if !ok || back != row {
				t.Fatalf("panel %d row %d mapped to %d and back to %d", panel, row, mapped, back)
			}
		}
	}
}
