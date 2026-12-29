package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/session"
)

const screenScrollback = 128 << 10
const statusMinRows = 8
const inputHistoryLimit = 40

type screen struct {
	regular               bool
	ctx                   context.Context
	run                   invocation
	active                *session.Journal
	model                 string
	stats                 screenStats
	theme                 resources.Theme
	color                 bool
	editor                promptEditor
	pager                 transcriptViewport
	resizeAnchor          *transcriptAnchor
	width                 int
	height                int
	rows                  int
	log                   transcriptLog
	streamFrames          streamFrames
	regularTail           []string
	primaryHistory        string
	sourceMode            bool
	hideThinking          bool
	copyStatus            string
	extensionStatus       string
	extensionStatusIDs    []string
	extensionTaskNotice   extensionTaskNotice
	suppressExtensionWake bool
	extensionRunSession   string
	extensionInbox        *extensionInbox
	history               []string
	recall                int
	draft                 string
	completion            slashCompletion
	filePaths             []string
	fileScan              *workspaceFileScan
	fileDir               string
	filePreview           []string
	pending               *messageQueue
	followUps             []session.Draft

	updates            chan tea.Msg
	result             chan screenResult
	cancel             context.CancelFunc
	canceling          bool
	review             *confirmation
	preferences        *preferencePicker
	modelPickerPending bool
	images             []model.Block
	readingClipboard   bool
	imagePreviewDir    string
	treeFilter         string
	sessionName        string
}

type transcriptPanel uint8

const (
	noPanel transcriptPanel = iota
	userPanel
	commandPanel
	commandOKPanel
	commandErrorPanel
)

type screenOutput struct {
	image        *model.Image
	text         string
	markdown     bool
	thinking     bool
	help         bool
	panel        transcriptPanel
	private      bool
	historyMatch bool
}
type screenHistory struct {
	log          transcriptLog
	inputs       []string
	focus        bool
	focusMissing bool
}
type screenDone struct{ flushed bool }
type screenDraft struct {
	draft        session.Draft
	keepExisting bool
}
type screenSteered string
type screenModelRunStarted string
type screenResult struct {
	chatGPTAccountID string
	models           *model.Registry
	journal          *session.Journal
	modelOverride    string
	thinkingOverride model.Thinking
	fastOverride     *bool
	settings         config.Settings
	model            string
	stats            screenStats
	contextModel     string
	contextOverhead  int
	quit             bool
}

func (r *invocation) interactScreen(parent context.Context, journal **session.Journal, theme resources.Theme) int {
	ctx, stop := context.WithCancelCause(parent)
	m := newScreen(ctx, *r, *journal, theme)
	input := terminalStream{File: r.Input.(*os.File), stop: stop}
	output := terminalStream{File: r.Output.(*os.File), stop: stop}
	options := []tea.ProgramOption{tea.WithContext(ctx), tea.WithInput(input), tea.WithOutput(output), tea.WithoutSignalHandler(), tea.WithFilter(keyboardFilter)}
	if r.settings.TUIMode != "regular" {
		options = append(options, tea.WithAltScreen(), tea.WithMouseCellMotion())
	}
	_, err := tea.NewProgram(m, options...).Run()
	stop(nil)
	if m.imagePreviewDir != "" {
		defer os.RemoveAll(m.imagePreviewDir)
	}
	if m.result != nil {
		*journal = (<-m.result).journal
	} else {
		*journal = m.active
	}
	if errors.Is(context.Cause(ctx), errTerminalDisconnected) || terminalIOError(err) {
		return exitCanceled
	}
	fmt.Fprint(r.Output, "\x1b[>4;0m")
	// Bubble Tea has restored the primary screen before Run returns.
	imageMode := terminalHistoryPreviewMode(r.Env)
	if m.primaryHistory != "" {
		imageMode = colorImagePreview
	}
	m.writePrimaryHistory(r.Output, imageMode)
	if parent.Err() != nil {
		return exitCanceled
	}
	if err != nil {
		return r.fail(exitRun, fmt.Errorf("interactive terminal: %w", err))
	}
	r.showResumeHint(*journal)
	return exitOK
}

func newScreen(ctx context.Context, run invocation, active *session.Journal, theme resources.Theme) *screen {
	editor := promptEditor{Model: textarea.New()}
	editor.Cursor.SetMode(cursor.CursorStatic)
	editor.Prompt = "› "
	editor.ShowLineNumbers = false
	editor.CharLimit = inputLimit + 1
	editor.MaxHeight = 0
	editor.MaxWidth = 0
	editor.Placeholder = "Type a message or /help"
	editor.KeyMap.InsertNewline.SetKeys("alt+enter", "ctrl+j")
	editor.EndOfBufferCharacter = ' '
	color := run.Env("NO_COLOR") == ""
	if !color {
		editor.FocusedStyle = textarea.Style{}
		editor.BlurredStyle = textarea.Style{}
	}
	editor.SetPromptFunc(2, func(line int) string {
		if line != 0 {
			return "  "
		}
		if color {
			return resources.Color("› ", theme.Prompt)
		}
		return "› "
	})
	m := &screen{
		ctx: ctx, run: run, active: active, model: run.effectiveModel(active), regular: run.settings.TUIMode == "regular",
		theme: theme, color: color, editor: editor, hideThinking: run.settings.HideThinkingBlock,
		pager: transcriptViewport{Width: 80, Height: 18}, updates: make(chan tea.Msg, 64),
	}
	m.extensionStatusIDs = statusExtensions(run.resources)
	m.resetExtensionTaskNotice()
	m.log.imageMode = terminalPreviewMode(run.Env)
	m.stats = run.screenStats(active, m.model)
	if active != nil {
		m.sessionName = active.Name()
	}
	restored := m.savedHistory(active, nil)
	m.log, m.history = restored.log, restored.inputs
	m.recall = len(m.history)
	m.append(extensionStartup(run.resources, run.rf.extensions, theme.Status, color))
	m.applySettingsTheme()
	m.resize(80, 24)
	m.pager.GotoBottom()
	return m
}

func (m *screen) Init() tea.Cmd {
	// Enable xterm extended keys and push the Kitty disambiguation flag.
	fmt.Fprint(m.run.Output, "\x1b[>4;2m\x1b[>1u")
	if m.regular {
		text := m.regularTranscript()
		if strings.TrimSpace(text) != "" {
			return tea.Batch(m.editor.Focus(), tea.Println(text), m.extensionStatusTick())
		}
	}
	return tea.Batch(m.editor.Focus(), m.extensionStatusTick())
}

func (m *screen) resize(width, height int) {
	follow := m.followingLatest()
	anchor := m.resizeAnchor
	if !m.regular && !follow && anchor == nil {
		var previous transcriptLayout
		m.log.renderLayout(m.pager.Width, m.color, m.sourceMode, m.hideThinking, true, &previous)
		anchor = previous.anchorAt(m.pager.YOffset)
	}
	m.width, m.height = max(1, width), max(1, height)
	reserved := 4
	if m.height >= statusMinRows {
		reserved += 2
	}
	m.rows = min(3, max(1, m.height-reserved-1))
	m.editor.SetWidth(max(3, m.width-1))
	m.editor.SetHeight(m.rows)
	m.pager.Width = max(1, m.width-1-2*m.run.settings.OutputPadding)
	m.pager.Height = max(1, m.height-m.rows-reserved)
	if m.height <= 5 {
		m.pager.Height = max(1, m.height-2)
	}
	if anchor == nil {
		m.refresh(follow)
		return
	}
	var layout transcriptLayout
	m.refreshLayout(false, &layout)
	if row, ok := layout.rowOf(anchor); ok {
		m.pager.SetYOffset(row)
		m.resizeAnchor = anchor
	}
}

func (m *screen) toggleThinking() {
	m.hideThinking = !m.hideThinking
	if err := config.SaveHideThinkingBlock(m.run.agentDir, m.hideThinking); err != nil {
		m.copyStatus = "Could not save thinking visibility"
	} else if m.hideThinking {
		m.copyStatus = "Thinking blocks: hidden"
	} else {
		m.copyStatus = "Thinking blocks: visible"
	}
	m.run.settings.HideThinkingBlock = m.hideThinking
	m.refresh(m.followingLatest())
}

func (m *screen) followingLatest() bool {
	return m.resizeAnchor == nil && m.pager.AtBottom()
}

func (m *screen) latest() {
	m.resizeAnchor = nil
	m.pager.GotoBottom()
}

func (m *screen) refresh(follow bool) {
	m.refreshLayout(follow, nil)
}

func (m *screen) refreshLayout(follow bool, layout *transcriptLayout) {
	m.streamFrames.pending = nil
	m.resizeAnchor = nil
	mode := terminalPreviewMode(m.run.Env)
	if m.run.settings.ImagePreview == "color" {
		mode = colorImagePreview
	}
	if m.log.imageMode != mode || m.log.previewWidth != m.run.settings.ImageWidth || m.log.previewOff != (m.run.settings.ImagePreview == "off") {
		for i := range m.log.chunks {
			if m.log.chunks[i].image != nil {
				m.log.chunks[i].rendered = ""
			}
		}
	}
	m.log.imageMode = mode
	m.log.previewWidth = m.run.settings.ImageWidth
	m.log.previewOff = m.run.settings.ImagePreview == "off"
	if m.regular {
		m.regularTail = nil
		return
	}
	m.pager.MouseWheelDelta = max(1, m.run.settings.WheelLines)

	m.pager.setFrame(m.log.renderFrame(m.pager.Width, m.color, m.sourceMode, m.hideThinking, layout))
	if follow {
		m.pager.GotoBottom()
	} else {
		m.pager.SetYOffset(m.pager.YOffset)
	}
}

func (m *screen) append(value string) {
	m.log.append(screenOutput{text: value})
}

func (m *screen) savedHistory(active *session.Journal, focus *session.SearchHit) screenHistory {
	if active == nil {
		return screenHistory{log: transcriptLog{imageMode: terminalPreviewMode(m.run.Env), workspace: m.run.workspace.CWD}}
	}
	records := active.ConversationRecords()
	var inputs []string
	for i := len(records) - 1; i >= 0 && len(inputs) < inputHistoryLimit; i-- {
		record := records[i]
		if record.Kind == session.User || record.Kind == session.Steering {
			for _, block := range record.Message.Blocks {
				if line := strings.TrimSpace(block.Value); line != "" {
					inputs = append(inputs, line)
					break
				}
			}
		}
	}
	slices.Reverse(inputs)
	var tail [][]screenOutput
	var entries []screenOutput
	send := func(msg screenOutput) { entries = append(entries, msg) }
	view := transcript{
		out:     screenWriter{styled: true, send: send},
		onImage: func(block model.Block) { send(imageOutput(block)) }, reply: screenWriter{markdown: true, send: send},
		thinking: screenWriter{thinking: true, send: send},
		user:     screenWriter{panel: userPanel, send: send},
		command:  func(panel transcriptPanel) screenWriter { return screenWriter{panel: panel, send: send} },
		theme:    m.theme, color: m.color,
	}
	limit := screenScrollback
	if focus != nil {
		limit -= 8 << 10
	}
	focused := false
	for size, i := 0, len(records)-1; i >= 0 && size < limit; i-- {
		entries = nil
		view.savedRecord(records[i])
		if len(entries) > 0 {
			entrySize := 1
			for _, entry := range entries {
				entrySize += len(entry.text)
			}
			if focus != nil && entrySize > limit-size {
				if size != 0 {
					break
				}
				// Preserve the end of an unusually large latest message.
				entries = savedOutputTail(entries, limit-1)
				entrySize = limit
			}
			if focus != nil && records[i].ID == focus.MessageID {
				entries = append([]screenOutput{historyMatchOutput(*focus)}, entries...)
				focused = true
			}
			tail = append(tail, entries)
			size += entrySize
		}
	}
	slices.Reverse(tail)
	log := transcriptLog{imageMode: terminalPreviewMode(m.run.Env), workspace: m.run.workspace.CWD}
	if focus != nil && !focused {
		for _, record := range records {
			if record.ID == focus.MessageID {
				log.append(historyMatchOutput(*focus))
				entries = nil
				view.savedRecord(record)
				remaining := 6 << 10
				for _, entry := range entries {
					if len(entry.text) > remaining {
						break
					}
					log.append(entry)
					remaining -= len(entry.text)
				}
				if len(tail) != 0 {
					log.append(screenOutput{text: "\n── Recent conversation ──\n\n"})
				}
				focused = true
				break
			}
		}
	}
	for _, parts := range tail {
		for _, part := range parts {
			log.append(part)
		}
		log.append(screenOutput{text: "\n"})
	}
	return screenHistory{log: log, inputs: inputs, focus: focused, focusMissing: focus != nil && !focused}
}

func historyMatchOutput(hit session.SearchHit) screenOutput {
	return screenOutput{text: "Search match · " + terminalText(hit.Excerpt) + "\n", historyMatch: true}
}

func savedOutputTail(entries []screenOutput, limit int) []screenOutput {
	for i := len(entries) - 1; i >= 0; i-- {
		if len(entries[i].text) <= limit {
			limit -= len(entries[i].text)
			continue
		}
		start := len(entries[i].text) - limit
		for start < len(entries[i].text) && !utf8.RuneStart(entries[i].text[start]) {
			start++
		}
		entries[i].text = entries[i].text[start:]
		return entries[i:]
	}
	return entries
}

func (m *screen) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	if m.completion.file {
		if scan := m.scanWorkspaceFiles(); scan != nil {
			return next, tea.Batch(cmd, scan)
		}
	}
	return next, cmd
}

func (m *screen) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case resumeSearchResult:
		m.showResumeResults(msg)
		return m, nil
	case extensionStatusTick:
		m.extensionStatus = ""
		if sessionID := m.extensionSessionID(); sessionID != "" {
			m.extensionStatus = readExtensionStatus(m.run.agentDir, sessionID, m.extensionStatusIDs)
		}
		return m, tea.Batch(m.refreshExtensionTasks(), m.extensionStatusTick())
	case extensionTaskDetail:
		if m.active == nil || m.active.Header.ID != msg.sessionID {
			return m, nil
		}
		m.preferenceNotice(msg.text)
		if m.regular && m.cancel == nil {
			return m, tea.Println(m.regularTranscript())
		}
		return m, nil
	case workspaceFileResult:
		if msg.scan == nil || msg.scan != m.fileScan {
			return m, nil
		}
		firstBatch := m.filePaths == nil
		if firstBatch {
			m.filePaths = []string{}
		}
		m.filePaths = append(m.filePaths, msg.paths...)
		if msg.done {
			msg.scan.cancel()
			m.fileScan = nil
		}
		if m.completion.file && (firstBatch || len(msg.paths) != 0) {
			m.updateCompletion()
		}
		if m.fileScan == msg.scan {
			return m, msg.scan.next
		}
		return m, nil
	case externalEditorResult:
		if msg.err != nil {
			m.copyStatus = msg.err.Error()
		} else {
			m.editor.SetValue(msg.text)
			m.copyStatus = "Draft updated from external editor"
			m.updateCompletion()
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
	case tea.KeyMsg:
		return m, m.key(msg)
	case tea.MouseMsg:
		if m.preferences == nil && m.height > 5 && msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
			width := m.width - 1
			if msg.Y == 0 {
				button := m.sourceButton(width)
				if button != "" && msg.X >= width-ansi.StringWidth(button) && msg.X < width {
					m.toggleSource()
					return m, nil
				}
			}
			if msg.Y == m.pager.Height+2 {
				button, start := m.latestButton(width)
				if button != "" && msg.X >= start && msg.X < start+ansi.StringWidth(button) {
					m.latest()
					return m, nil
				}
			}
		}
		offset := m.pager.YOffset
		m.pager.scrollMouse(msg)
		if m.pager.YOffset != offset || msg.Button == tea.MouseButtonWheelDown {
			m.resizeAnchor = nil
		}
	case clipboardImageResult:
		return m, m.finishImagePaste(msg)
	case openImageResult:
		m.copyStatus = string(msg)
		return m, nil
	case copyReplyResult:
		m.copyStatus = string(msg)
		return m, nil
	case screenSteered:
		m.rememberInput(string(msg))
		return m, m.nextUpdate
	case screenModelRunStarted:
		m.extensionRunSession = string(msg)
		return m, m.nextUpdate
	case screenDraft:
		if !msg.keepExisting || (strings.TrimSpace(m.editor.Value()) == "" && len(m.images) == 0) {
			m.resetEditor()
			m.editor.SetValue(msg.draft.Text)
			m.images = msg.draft.Images
			if len(m.images) != 0 {
				m.copyStatus = fmt.Sprintf("%d image(s) attached · Ctrl+C clear draft", len(m.images))
			}
			m.updateCompletion()
		}
		return m, m.nextUpdate
	case screenHistory:
		m.log, m.history = msg.log, msg.inputs
		m.recall, m.draft = len(m.history), ""
		m.copyStatus = ""
		m.refresh(true)
		if msg.focus && !m.regular {
			m.pager.SetYOffset(m.log.matchLine)
		}
		if msg.focusMissing {
			m.copyStatus = "Search match is no longer on the active branch"
		}
		return m, m.nextUpdate
	case *streamFrameTick:
		if msg == m.streamFrames.pending {
			m.renderStreamFrame()
		}
		return m, nil
	case screenOutput:
		follow := m.followingLatest()
		m.log.append(msg)
		if msg.help {
			m.refresh(true)
			rows := strings.Count(renderHelp(msg.text, m.pager.Width, m.color), "\n")
			if rows > m.pager.Height {
				m.pager.SetYOffset(max(0, m.pager.TotalLineCount()-rows))
			}
			return m, m.nextUpdate
		}
		throttle := m.cancel != nil && msg.streamFragment()
		// Drain fragments already queued before deciding when to render.
		for range cap(m.updates) {
			select {
			case next := <-m.updates:
				if chunk, ok := next.(screenOutput); ok {
					m.log.append(chunk)
					throttle = throttle && chunk.streamFragment()
					continue
				}
				m.refresh(follow)
				return m.Update(next)
			default:
			}
			break
		}
		if throttle {
			if timer := m.scheduleStreamFrame(time.Now()); timer != nil {
				return m, tea.Batch(m.nextUpdate, timer)
			}
			return m, m.nextUpdate
		}
		m.refresh(follow)
		return m, m.nextUpdate
	case confirmation:
		if !m.canceling {
			if m.streamFrames.pending != nil {
				m.refresh(true)
			}
			m.review = &msg
			m.latest()
		}
		return m, m.nextUpdate
	case screenDone:
		if m.streamFrames.pending != nil && !m.regular {
			m.refresh(m.followingLatest())
		}
		if m.regular && !msg.flushed {
			text := m.regularTranscript()
			return m, tea.Sequence(tea.Println(text), func() tea.Msg { return screenDone{flushed: true} })
		}
		result := <-m.result
		m.active, m.model, m.run.modelOverride = result.journal, result.model, result.modelOverride
		m.extensionInbox, m.extensionRunSession = nil, ""
		if m.active == nil || m.extensionTaskNotice.sessionID != m.active.Header.ID {
			m.resetExtensionTaskNotice()
			if !m.canceling {
				m.suppressExtensionWake = false
			}
		}
		m.sessionName = ""
		if m.active != nil {
			m.sessionName = m.active.Name()
		}
		m.run.settings, m.run.Models = result.settings, result.models
		m.run.chatGPTAccountID = result.chatGPTAccountID
		m.run.thinkingOverride = result.thinkingOverride
		m.run.fastOverride = result.fastOverride
		m.stats = result.stats
		m.run.contextModel, m.run.contextOverhead = result.contextModel, result.contextOverhead
		m.cancel()
		canceled := m.canceling
		openModels := m.modelPickerPending
		m.modelPickerPending = false
		m.cancel, m.result, m.review, m.canceling = nil, nil, nil, false
		m.collectUndeliveredSteering()
		m.pending = nil
		if m.preferences != nil && m.preferences.command == "/queue" {
			m.preferences = nil
		}
		if result.quit {
			return m, tea.Quit
		}
		if canceled {
			m.restoreQueuedInput()
		} else if openModels && len(m.followUps) == 0 {
			return m, m.openModelPicker()
		} else if len(m.followUps) != 0 {
			return m, m.sendDraft(m.takeFollowUp())
		}
	default:
		var cmd tea.Cmd
		if m.preferences != nil {
			m.preferences.input, cmd = m.preferences.input.Update(msg)
			return m, cmd
		}
		return m, m.updateEditor(msg)
	}
	return m, nil
}

func (m *screen) key(msg tea.KeyMsg) tea.Cmd {
	if m.preferences != nil {
		return m.preferenceKey(msg)
	}
	switch msg.String() {
	case "ctrl+q":
		return m.openQueue()
	case "ctrl+g":
		return m.externalEditor()
	case "ctrl+v":
		return m.pasteImage()
	case "f2":
		m.toggleSource()
		return nil
	case "f3":
		return m.copyReply()
	case "ctrl+t":
		m.toggleThinking()
		return nil
	}

	switch msg.String() {
	case "pgup":
		m.resizeAnchor = nil
		m.pager.SetYOffset(m.pager.YOffset - m.pager.Height)
		return nil
	case "pgdown":
		m.resizeAnchor = nil
		m.pager.SetYOffset(m.pager.YOffset + m.pager.Height)
		return nil
	case "ctrl+end":
		m.latest()
		return nil
	case "ctrl+c":
		if m.cancel != nil {
			m.stopTask()
		} else {
			m.resetEditor()
		}
		return nil
	}

	if m.review != nil {
		switch msg.String() {
		case "y", "Y":
			if !msg.Paste && m.height > 1 {
				m.answer(true)
			}
		case "n", "N", "enter", "esc":
			m.answer(false)
		}
		return nil
	}

	if m.completeSlashKey(msg) {
		return nil
	}
	if m.cancel != nil {
		switch msg.String() {
		case "alt+enter":
			m.queueInput(true)
			return nil
		case "esc":
			m.stopTask()
			return nil
		}
	}
	switch msg.String() {
	case "ctrl+p":
		if m.cancel == nil {
			return m.cycleModel()
		}
	case "shift+tab":
		if m.cancel == nil && m.run.Models != nil {
			selection, err := m.run.Models.Lookup(m.model)
			if err == nil && len(selection.Model.Controls().ThinkingLevels) > 0 {
				levels := selection.Model.Controls().ThinkingLevels
				current, _ := m.run.modelOptions(m.active, m.model, selection.Model)
				next := levels[(slices.Index(levels, current)+1)%len(levels)]
				return m.changePreference(func(r *invocation, active *session.Journal) {
					r.setThinking(active, string(next))
				})
			}
		}
		return nil
	case "ctrl+d":
		if m.cancel == nil && m.editor.Value() == "" {
			return tea.Quit
		}
	case "up":
		line := m.editor.LineInfo()
		if m.editor.Line() == 0 && line.RowOffset == 0 {
			if line.ColumnOffset == 0 || m.recall < len(m.history) {
				m.recallInput(-1)
			} else {
				m.editor.CursorStart()
			}
			return nil
		}
	case "down":
		line := m.editor.LineInfo()
		if m.editor.Line() == m.editor.LineCount()-1 && line.RowOffset == line.Height-1 {
			if m.recall < len(m.history) {
				m.recallInput(1)
			} else {
				m.editor.CursorEnd()
			}
			return nil
		}
	case "alt+up":
		if len(m.followUps) != 0 || m.steeringLen() != 0 {
			m.restoreQueuedInput()
		} else {
			m.recallInput(-1)
		}
		return nil
	case "alt+down":
		m.recallInput(1)
		return nil
	case "enter":
		return m.submit()
	}

	return m.updateEditor(msg)
}

func (m *screen) updateEditor(msg tea.Msg) tea.Cmd {
	before, line, position := m.editor.Value(), m.editor.Line(), m.editor.LineInfo()
	cmd := m.editor.Update(msg)
	if after := m.editor.Value(); after != before {
		if m.recall < len(m.history) {
			m.recall, m.draft = len(m.history), ""
		}
		m.updateCompletion()
	} else if line != m.editor.Line() || position != m.editor.LineInfo() {
		m.updateCompletion()
	}
	return cmd
}

func (m *screen) stopTask() {
	m.suppressExtensionWake = true
	m.canceling = true
	m.review = nil
	m.cancel()
}

func (m *screen) answer(allowed bool) {
	m.review.answer <- allowed
	m.review = nil
}

func (m *screen) resetEditor() {
	m.editor.Reset()
	m.images = nil
	m.copyStatus = ""
	m.completion = slashCompletion{}
	m.clearFileCompletion()
	m.recall = len(m.history)
	m.draft = ""
}

func (m *screen) recallInput(delta int) {
	next := max(0, min(len(m.history), m.recall+delta))
	if next == m.recall {
		return
	}
	if m.recall == len(m.history) {
		m.draft = m.editor.Value()
	}
	m.recall = next
	value := m.draft
	if m.recall < len(m.history) {
		value = m.history[m.recall]
	}
	m.completion = slashCompletion{}
	m.editor.SetValue(value)
}

func (m *screen) submit() tea.Cmd {
	value := m.editor.Value()
	line := strings.TrimSpace(value)
	if line == "/queue" && len(m.images) == 0 && !m.readingClipboard {
		m.resetEditor()
		return m.openQueue()
	}
	if line == extensionPanelCommand && len(m.images) == 0 && !m.readingClipboard {
		m.resetEditor()
		return m.openExtensionTasks()
	}
	if line == "/image" && len(m.images) == 0 && !m.readingClipboard {
		m.resetEditor()
		return m.openLatestImage()
	}
	if m.cancel != nil {
		if line == "/cancel" {
			m.stopTask()
			m.resetEditor()
		} else {
			m.queueInput(false)
		}
		return nil
	}
	if len(value) > inputLimit {
		m.append("\nInput exceeds 1 MiB.\n")
		m.refresh(true)
		return nil
	}
	if strings.HasSuffix(value, "\\") {
		m.editor.SetValue(strings.TrimSuffix(value, "\\") + "\n")
		return nil
	}
	if m.readingClipboard || (line == "" && len(m.images) == 0) {
		return nil
	}
	if len(m.images) != 0 && (!strings.HasPrefix(line, "/") || startsWithImagePath(line)) && !strings.HasPrefix(line, "!") {
		draft := session.Draft{Text: line, Images: m.images}
		m.resetEditor()
		return m.sendDraft(draft)
	}
	if len(m.images) != 0 {
		m.copyStatus = "Send the screenshot with a message, or press Ctrl+C to clear it"
		return nil
	}
	if cmd, handled := m.openPreference(line); handled {
		m.resetEditor()
		return cmd
	}
	private := strings.HasPrefix(line, "!!")
	if !private {
		m.rememberInput(line)
	}
	m.resetEditor()
	m.echoInput(line, private)
	if !strings.HasPrefix(line, "/") && !strings.HasPrefix(line, "!") {
		m.suppressExtensionWake = false
	}
	return m.start(func(r *invocation, active **session.Journal) (task, bool) {
		return r.interactiveCommand(active, line)
	}, private)
}

func (m *screen) sendDraft(draft session.Draft) tea.Cmd {
	m.suppressExtensionWake = false
	if draft.Text != "" {
		m.rememberInput(draft.Text)
	}
	label := queuedDraftLabel(draft)
	m.echoInput(label, false)
	return m.start(func(r *invocation, active **session.Journal) (task, bool) {
		return func(ctx context.Context, approve approval) {
			r.runPromptWithAttachments(ctx, active, draft.Text, false, approve, draft.Images)
		}, false
	}, false)
}

func (m *screen) rememberInput(line string) {
	if len(m.history) == inputHistoryLimit {
		copy(m.history, m.history[1:])
		m.history = m.history[:inputHistoryLimit-1]
	}
	m.history = append(m.history, line)
	m.recall = len(m.history)
}

func (m *screen) echoInput(line string, private bool) {
	label := terminalText(line)
	if private {
		label = "Private shell"
	}
	m.copyStatus = ""
	m.append("\n")
	m.log.append(screenOutput{text: label + "\n", panel: userPanel, private: private})
	m.refresh(true)
}

func (m *screen) nextUpdate() tea.Msg {
	select {
	case msg := <-m.updates:
		return msg
	case <-m.ctx.Done():
		return nil
	}
}

func (m *screen) start(dispatch func(*invocation, **session.Journal) (task, bool), private bool) tea.Cmd {
	return m.startWithHistoryFocus(dispatch, private, nil)
}

func (m *screen) startWithHistoryFocus(dispatch func(*invocation, **session.Journal) (task, bool), private bool, focus *session.SearchHit) tea.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	m.streamFrames = streamFrames{}
	m.cancel = cancel
	m.result = make(chan screenResult, 1)
	result := m.result
	run, journal := m.run, m.active
	m.pending = &messageQueue{}
	run.pending = m.pending
	if len(m.extensionStatusIDs) != 0 {
		m.extensionInbox = &extensionInbox{}
		run.extensionInbox = m.extensionInbox
	}
	programCtx, updates := m.ctx, m.updates
	send := func(msg tea.Msg) {
		select {
		case updates <- msg:
		case <-programCtx.Done():
		}
	}
	sendOutput := func(chunk screenOutput) {
		chunk.private = private
		send(chunk)
	}
	output := screenWriter{send: sendOutput}
	run.Output = output
	run.Diagnostics = output
	run.restoreHistory = func(journal *session.Journal) {
		send(m.savedHistory(journal, focus))
	}
	run.restoreDraft = func(draft session.Draft, keepExisting bool) {
		send(screenDraft{draft: draft, keepExisting: keepExisting})
	}
	run.view = &transcript{
		out: screenWriter{send: sendOutput, styled: true}, reply: screenWriter{send: sendOutput, markdown: true},
		user:         screenWriter{send: sendOutput, panel: userPanel},
		thinking:     screenWriter{send: sendOutput, thinking: true},
		help:         func(text string) { sendOutput(screenOutput{text: text, help: true}) },
		onImage:      func(block model.Block) { sendOutput(imageOutput(block)) },
		onSteered:    func(text string) { send(screenSteered(text)) },
		onRunStarted: func(sessionID string) { send(screenModelRunStarted(sessionID)) },
		command:      func(panel transcriptPanel) screenWriter { return screenWriter{panel: panel, send: sendOutput} },
		theme:        m.theme, color: m.color,
	}
	go func() {
		work, quit := dispatch(&run, &journal)
		if work != nil {
			ask := func(ctx context.Context, call model.ToolCall, preview string) (bool, error) {
				request := confirmation{name: call.Name, answer: make(chan bool, 1)}
				run.view.confirm(call.ID, call.Name, preview)
				send(request)
				select {
				case allowed := <-request.answer:
					return allowed, ctx.Err()
				case <-ctx.Done():
					return false, ctx.Err()
				}
			}
			work(ctx, ask)
		}
		name := run.effectiveModel(journal)
		result <- screenResult{
			models: run.Models, chatGPTAccountID: run.chatGPTAccountID,
			journal: journal, modelOverride: run.modelOverride, thinkingOverride: run.thinkingOverride, fastOverride: run.fastOverride, settings: run.settings, model: name,
			stats: run.screenStats(journal, name), contextModel: run.contextModel, contextOverhead: run.contextOverhead, quit: quit,
		}
		send(screenDone{})
	}()
	return m.nextUpdate
}

type screenWriter struct {
	send     func(screenOutput)
	styled   bool
	markdown bool
	thinking bool
	panel    transcriptPanel
}

func (w screenWriter) Write(p []byte) (int, error) {
	text := string(p)
	if !w.styled {
		text = terminalText(text)
	}
	w.send(screenOutput{text: text, markdown: w.markdown, thinking: w.thinking, panel: w.panel})
	return len(p), nil
}

func (m *screen) style(value, color string) string {
	if m.color {
		return resources.Color(value, color)
	}
	return value
}

func (m *screen) View() string {
	if m.regular && m.preferences == nil {
		return m.regularView()
	}
	return m.renderViewportImages(m.view())
}

func (m *screen) pagerView() string {
	view := m.pager.View()
	lines := strings.Split(view, "\n")
	pad := strings.Repeat(" ", m.run.settings.OutputPadding)
	for i := range lines {
		lines[i] = pad + lines[i] + pad
		if m.run.settings.Scrollbar && m.pager.TotalLineCount() > m.pager.Height {
			thumb := m.pager.ScrollPercent() * float64(max(0, len(lines)-1))
			mark := "│"
			if i == int(thumb) {
				mark = "█"
			}
			lines[i] = ansi.Truncate(lines[i], max(1, m.width-2), "") + m.style(mark, "gray")
		}
	}
	return strings.Join(lines, "\n")
}

func (m *screen) view() string {
	width := max(1, m.width-1)
	fit := func(value string) string { return ansi.Truncate(value, width, "…") }
	top := m.style(" Pigo ", m.theme.Status) + " " + strings.ReplaceAll(terminalText(filepath.Base(m.run.workspace.CWD)), "\n", " ") +
		m.style("  ·  ", "gray") + m.style(terminalText(m.model), m.theme.Prompt)
	if m.sessionName != "" {
		top += m.style("  ·  ", "gray") + terminalText(m.sessionName)
	}
	if m.preferences != nil {
		return m.preferenceView(fit(top), width)
	}
	if button := m.sourceButton(width); button != "" {
		left := ansi.Truncate(top, width-ansi.StringWidth(button)-1, "…")
		top = left + strings.Repeat(" ", width-ansi.StringWidth(left)-ansi.StringWidth(button)) + button
	} else {
		top = fit(top)
	}
	rule := m.style(strings.Repeat("─", width), "gray")
	status := m.editorStatus(width)
	switch {
	case m.height == 1:
		return fit(status)
	case m.height <= 5:
		if m.review != nil {
			return m.pagerView() + "\n" + fit(status)
		}
		if m.height == 2 {
			return m.editor.View() + "\n" + fit(status)
		}
		return m.slashMenu(m.pagerView(), width) + "\n" + m.editor.View() + "\n" + fit(status)
	default:
		view := top + "\n" + rule + "\n" + m.slashMenu(m.pagerView(), width) + "\n" + m.editorDivider(width) + "\n" + m.editor.View() + "\n" + fit(status)
		if m.height >= statusMinRows {
			view += "\n" + m.statusBar(width)
		}
		return view
	}
}

func (m *screen) editorStatus(width int) string {
	status := m.style("Enter", m.theme.Prompt) + " send  " + m.style("Shift+Enter", m.theme.Prompt) + " newline  " + m.style("F3", m.theme.Prompt) + " copy reply  " + m.style("/help", "gray")
	switch {
	case m.review != nil:
		status = m.style("Allow "+terminalText(m.review.name)+"?  y allow  ·  n / Enter deny", "yellow")
	case m.canceling:
		status = m.style("Canceling…", "yellow")
	case m.completion.file && len(m.completion.matches) == 0 && m.fileScan != nil:
		status = m.style("Searching workspace files… · Esc close", m.theme.Prompt)
	case len(m.completion.matches) > 0 && (m.cancel == nil || m.completion.file):
		if m.completion.file && m.height > 2 {
			status = m.style("↑/↓", m.theme.Prompt) + " select  " + m.style("Enter/Tab", m.theme.Prompt) + " open folder or insert file  " + m.style("Esc", m.theme.Prompt) + " close"
			const scanning = " · scanning…"
			if m.fileScan != nil && ansi.StringWidth(status)+ansi.StringWidth(scanning) <= width {
				status += m.style(scanning, "gray")
			}
		} else if m.height <= 2 {
			status = m.completion.matches[m.completion.selected].name + " · Tab complete"
		} else {
			status = m.style("↑/↓", m.theme.Prompt) + " select  " + m.style("Tab", m.theme.Prompt) + " complete  " + m.style("Esc", m.theme.Prompt) + " close"
		}
	case m.cancel != nil:
		status = m.workingStatus(width)
		if m.copyStatus != "" {
			status = m.style(m.copyStatus, "yellow")
		}
	case m.copyStatus != "":
		status = m.style(m.copyStatus, m.theme.Prompt)
	case time.Now().Before(m.extensionTaskNotice.expires):
		status = m.style(m.extensionTaskNotice.text, m.theme.Status) + "  ·  " + status
	case m.extensionStatus != "":
		status = m.style(m.extensionStatus, m.theme.Status) + "  ·  " + status
	}
	return status
}

func altShortcut(key string) string {
	if runtime.GOOS == "darwin" {
		return "Option+" + key
	}
	return "Alt+" + key
}

func (m *screen) workingStatus(width int) string {
	if m.modelPickerPending {
		return m.style("Refreshing model catalogs…", m.theme.Status) + "  ·  Esc cancel"
	}
	parts := []string{m.style("Working…", m.theme.Status)}
	steering, followUps := m.steeringLen(), len(m.followUps)
	if steering > 0 {
		parts = append(parts, m.style(fmt.Sprintf("Steering pending: %d", steering), "bright-magenta"))
	}
	if followUps > 0 {
		parts = append(parts, m.style(fmt.Sprintf("Follow-ups queued: %d", followUps), "bright-cyan"))
	}
	status := strings.Join(parts, "  ·  ")
	hints := []string{
		m.style("Enter", m.theme.Prompt) + " steer",
		m.style(altShortcut("Enter"), m.theme.Prompt) + " run after current",
	}
	if steering+followUps > 0 {
		hints = append(hints, m.style(altShortcut("↑"), m.theme.Prompt)+" retrieve", m.style("Ctrl+Q", m.theme.Prompt)+" queue")
	}
	hints = append(hints, m.style("Esc", m.theme.Prompt)+" cancel")
	for _, hint := range hints {
		if ansi.StringWidth(status)+5+ansi.StringWidth(hint) <= width {
			status += "  ·  " + hint
		}
	}
	return status
}

func latestShortcut() string {
	if runtime.GOOS == "darwin" {
		return "Control + Fn（🌐）+ →"
	}
	return "Ctrl+End"
}

func (m *screen) latestButton(width int) (label string, start int) {
	if m.pager.AtBottom() || width < 12 {
		return "", 0
	}
	shortcut := latestShortcut()
	label = " ↓ Latest message · " + shortcut + " "
	if width < ansi.StringWidth(label) {
		label = " ↓ " + shortcut + " "
		if width < ansi.StringWidth(label) {
			label = " ↓ Latest "
		}
	}
	return label, (width - ansi.StringWidth(label)) / 2
}

func (m *screen) editorDivider(width int) string {
	line := func(n int) string {
		return m.style(strings.Repeat("─", n), m.theme.Prompt)
	}
	label, start := m.latestButton(width)
	if label == "" {
		return line(width)
	}
	end := width - start - ansi.StringWidth(label)
	if m.color {
		label = "\x1b[38;5;255;48;5;24m" + label + "\x1b[0m"
	}
	return line(start) + label + line(end)
}
