package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
	"github.com/jiangbo202/pigo/internal/session"
	"github.com/jiangbo202/pigo/internal/tools"
	"golang.org/x/term"
)

const inputLimit = 1 << 20

type inputEvent struct {
	line      string
	submitted bool
	end       bool
	cancel    bool
	overflow  bool
	err       error
}

type confirmation struct {
	name, preview string
	answer        chan bool
}

type task func(context.Context, approval)

func (r *invocation) interact(ctx context.Context, active *session.Journal) int {
	reviewCtx, stopReview := context.WithCancel(ctx)
	var reviews sync.WaitGroup
	r.reviewContext = reviewCtx
	r.reviewWorkers = &reviews
	defer func() {
		stopReview()
		reviews.Wait()
		if active != nil {
			active.Close()
		}
	}()
	if r.Input == nil {
		return r.fail(exitUsage, errors.New("interactive mode needs stdin"))
	}

	theme := resources.Theme{Prompt: "bright-cyan", Status: "bright-magenta"}
	themeName := r.rf.theme
	if themeName == "" && r.settings.Theme != "default" {
		themeName = r.settings.Theme
	}
	if themeName != "" {
		item, err := r.resources.Find("themes", themeName)
		if err != nil {
			return r.fail(exitUsage, err)
		}
		theme, err = item.Theme()
		if err != nil {
			return r.fail(exitUsage, err)
		}
	}
	if r.isTTY() && terminalWriter(r.Output) && terminalWriter(r.Diagnostics) && r.Env("TERM") != "dumb" {
		return r.interactScreen(ctx, &active, theme)
	}

	var input <-chan inputEvent
	var display *inputDisplay
	var scan *bufio.Scanner
	var edit atomic.Bool
	edit.Store(true)
	color := r.Env("NO_COLOR") == ""
	if r.isTTY() && terminalWriter(r.Diagnostics) && r.Env("TERM") != "dumb" {
		file := r.Input.(*os.File)
		old, err := term.MakeRaw(int(file.Fd()))
		if err != nil {
			return r.fail(exitRun, fmt.Errorf("set terminal mode: %w", err))
		}
		rawDiagnostics := r.Diagnostics
		var lock sync.Mutex
		diagnostic := consoleWriter{r.Diagnostics, &lock}
		r.Diagnostics = diagnostic
		_, _ = io.WriteString(rawDiagnostics, "\x1b[?2004h")
		inputCtx, stop := context.WithCancel(ctx)
		display = &inputDisplay{out: diagnostic}
		ch, done := readTerminal(inputCtx, file, display, &edit)
		input = ch
		defer func() {
			stop()
			<-done
			_, _ = io.WriteString(rawDiagnostics, "\x1b[?2004l")
			_ = term.Restore(int(file.Fd()), old)
		}()
	} else {
		scan = bufio.NewScanner(r.Input)
		scan.Buffer(make([]byte, 4096), inputLimit)
	}

	fmt.Fprintln(r.Diagnostics, "Pigo · /help for commands")
	if r.isTTY() {
		fmt.Fprint(r.Diagnostics, extensionStartup(r.resources, r.rf.extensions, theme.Status, color))
	}
	var partial strings.Builder
	for {
		if ctx.Err() != nil {
			return exitCanceled
		}
		var event inputEvent
		if input != nil {
			prompt := "pigo> "
			if partial.Len() != 0 {
				prompt = "...> "
			}
			styled := prompt
			if color {
				styled = resources.Color(prompt, theme.Prompt)
			}
			display.set(prompt, styled, partial.Len() == 0)
			select {
			case <-ctx.Done():
				return exitCanceled
			case next, ok := <-input:
				if !ok {
					return exitOK
				}
				event = next
			}
		} else {
			if !scan.Scan() {
				if err := scan.Err(); err != nil {
					return r.fail(exitRun, err)
				}
				return exitOK
			}
			event.line = scan.Text()
		}
		switch {
		case event.err != nil:
			return r.fail(exitRun, event.err)
		case event.end:
			return exitOK
		case event.cancel:
			partial.Reset()
			continue
		case event.overflow:
			partial.Reset()
			fmt.Fprintln(r.Diagnostics, "pigo: input exceeds 1 MiB")
			continue
		}
		line := event.line
		if partial.Len()+len(line) > inputLimit {
			partial.Reset()
			fmt.Fprintln(r.Diagnostics, "pigo: input exceeds 1 MiB")
			continue
		}
		if strings.HasSuffix(line, "\\") {
			partial.WriteString(strings.TrimSuffix(line, "\\"))
			partial.WriteByte('\n')
			continue
		}
		if partial.Len() != 0 {
			partial.WriteString(line)
			line = partial.String()
			partial.Reset()
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		work, quit := r.interactiveCommand(&active, line)
		if quit {
			return exitOK
		}
		if work != nil {
			if input == nil {
				work(ctx, nil)
			} else if !r.whileBusy(ctx, input, display, &edit, work) {
				if ctx.Err() != nil {
					return exitCanceled
				}
				return exitOK
			}
		}
	}
}

func (r *invocation) interactiveCommand(active **session.Journal, line string) (task, bool) {
	var work task
	if strings.HasPrefix(line, "!") {
		private := strings.HasPrefix(line, "!!")
		command := strings.TrimSpace(line[1:])
		if private {
			command = strings.TrimSpace(line[2:])
		}
		if command == "" {
			fmt.Fprintln(r.Diagnostics, "pigo: enter a shell command after ! or !!")
			return nil, false
		}
		work = func(ctx context.Context, _ approval) { r.directShell(ctx, active, command, private) }
	} else if strings.HasPrefix(line, "/") && !strings.Contains(line, "\n") && !startsWithImagePath(line) {
		command, arg, _ := strings.Cut(line, " ")
		arg = strings.TrimSpace(arg)
		if name, ok := strings.CutPrefix(command, "/skill:"); ok {
			prompt, err := r.includeSkill(name, arg)
			if err != nil {
				r.fail(exitUsage, err)
				return nil, false
			}
			work = func(ctx context.Context, approve approval) { r.runPrompt(ctx, active, prompt, false, approve) }
		} else {
			switch command {
			case "/exit", "/quit":
				return nil, true
			case "/help":
				if r.view != nil && r.view.help != nil {
					r.view.help(r.screenHelp(*active))
					break
				}
				fmt.Fprintln(r.Diagnostics, "/new  /resume [id]  /session  /model [provider/model-id]  /login  /logout  /compact  /cancel  /exit")
				fmt.Fprintln(r.Diagnostics, "!command keeps output in context; !!command displays it only.")
				if r.Models != nil {
					if selection, err := r.Models.Lookup(r.effectiveModel(*active)); err == nil {
						if len(selection.Model.Controls().ThinkingLevels) > 0 {
							fmt.Fprintln(r.Diagnostics, "/thinking", strings.Join(thinkingChoices(selection.Model.Controls().ThinkingLevels), "|"), "· Shift+Tab cycles levels in the terminal.")
						}
						if selection.Model.Controls().FastMode {
							fmt.Fprintln(r.Diagnostics, "/fast on|off · Toggle priority processing.")
						}
					}
				}
				fmt.Fprintln(r.Diagnostics, "↑/↓ history · ←/→ edit · End a line with \\ to continue.")
			case "/import":
				if err := r.importSession(active, arg); err != nil {
					r.fail(exitRun, err)
				}
			case "/label":
				id, label, _ := strings.Cut(arg, " ")
				if *active == nil {
					r.fail(exitRun, errors.New("no active conversation"))
				} else if err := (*active).LabelEntry(id, strings.TrimSpace(label)); err != nil {
					r.fail(exitRun, err)
				}
			case "/name":
				if err := r.nameSession(active, arg); err != nil {
					r.fail(exitRun, err)
				}
			case "/export":
				if err := r.exportConversation(*active, arg); err != nil {
					r.fail(exitRun, err)
				}
			case "/session":
				if *active == nil {
					fmt.Fprintln(r.Diagnostics, "pigo: no active session")
				} else {
					fmt.Fprintln(r.Diagnostics, "pigo: session", (*active).Header.ID)
					if name := (*active).Name(); name != "" {
						fmt.Fprintln(r.Diagnostics, "Name:", terminalText(name))
					}
					usage := (*active).UsageSummary()
					if usage.Recorded {
						fmt.Fprintf(r.Diagnostics, "Tokens: %d total · %d input (including cache) · %d output\n", usage.Total.TotalTokens, usage.Total.InputTokens, usage.Total.OutputTokens)
						if usage.Total.CacheReported {
							fmt.Fprintf(r.Diagnostics, "Cache tokens: %d read · %d written\n", usage.Total.CacheReadTokens, usage.Total.CacheWriteTokens)
						} else {
							fmt.Fprintln(r.Diagnostics, "Cache tokens: unavailable")
						}
					} else {
						fmt.Fprintln(r.Diagnostics, "Tokens: unavailable")
					}
					fmt.Fprintln(r.Diagnostics, "Estimated token cost:", usage.CostLabel())
				}
			case "/changes":
				if err := printChanges(r.Output, *active, strings.Fields(arg)); err != nil {
					r.fail(exitRun, err)
				}
			case "/undo":
				fields := strings.Fields(arg)
				if r.readOnly {
					fmt.Fprintln(r.Diagnostics, "pigo: undo requires a writable session")
				} else if len(fields) != 2 || fields[1] != "--apply" {
					fmt.Fprintln(r.Diagnostics, "pigo: review /changes CHANGE_ID, then use /undo CHANGE_ID --apply")
				} else {
					work = func(ctx context.Context, _ approval) {
						if err := undoChange(ctx, r.Output, r.workspace, *active, fields[0]); err != nil {
							r.fail(exitRun, err)
						}
					}
				}
			case "/new":
				if *active != nil {
					(*active).Close()
					*active = nil
				}
				r.modelOverride, r.thinkingOverride, r.fastOverride = "", "", nil
				if r.restoreHistory != nil {
					r.restoreHistory(nil)
				}
				fmt.Fprintln(r.Diagnostics, "pigo: new conversation")
			case "/resume", "/tree", "/fork", "/clone":
				work = func(ctx context.Context, _ approval) { r.sessionCommand(ctx, active, command, arg) }
			case "/context-edit":
				id, value, _ := strings.Cut(arg, " ")
				value = strings.TrimSpace(value)
				if id == "" || value == "" {
					fmt.Fprintln(r.Diagnostics, "pigo: usage: /context-edit MESSAGE_ID TEXT or --omit")
					break
				}
				var text *string
				if value != "--omit" {
					text = &value
				}
				if err := r.editContext(*active, id, text); err != nil {
					r.fail(exitRun, err)
					break
				}
				fmt.Fprintln(r.Diagnostics, "pigo: updated model context for", id)
			case "/model":
				if arg == "refresh" || strings.HasPrefix(arg, "refresh ") {
					provider := strings.TrimSpace(strings.TrimPrefix(arg, "refresh"))
					plan := r.planCatalogRefresh(provider, true)
					if plan.empty() {
						fmt.Fprintln(r.Diagnostics, "No configured model catalog to refresh for this selection.")
					} else {
						work = func(ctx context.Context, _ approval) {
							count, err := r.refreshCatalog(ctx, plan)
							if count > 0 {
								fmt.Fprintf(r.Diagnostics, "Refreshed %d model catalog(s)\n", count)
							}
							if err != nil {
								r.fail(exitRun, err)
							}
						}
					}
					break
				}
				if arg == "" {
					fmt.Fprintln(r.Diagnostics, "pigo: current model", r.effectiveModel(*active))
					if err := r.printCatalog(); err != nil {
						r.fail(exitRun, err)
					}
					return nil, false
				}
				r.selectModel(*active, arg, false)
			case "/thinking":
				r.setThinking(*active, arg)
			case "/fast":
				r.setFast(*active, arg)
			case "/login":
				fmt.Fprintln(r.Diagnostics, "pigo: /login requires the interactive terminal")
			case "/logout":
				if arg == "" {
					fmt.Fprintln(r.Diagnostics, "pigo: use /logout PROVIDER")
				} else if arg == "chatgpt" {
					work = func(ctx context.Context, _ approval) {
						if err := r.logoutChatGPT(ctx, *active); err != nil {
							r.fail(exitRun, err)
						}
					}
				} else {
					r.logout(arg)
				}
			case "/compact":
				if *active == nil {
					fmt.Fprintln(r.Diagnostics, "pigo: no conversation to compact")
					return nil, false
				}
				work = func(ctx context.Context, approve approval) { r.runPrompt(ctx, active, "", true, approve) }
			case "/cancel":
				fmt.Fprintln(r.Diagnostics, "pigo: no running task")
			default:
				if host := r.HostCommands[strings.TrimPrefix(command, "/")]; host != nil {
					work = func(ctx context.Context, _ approval) {
						text, err := host(ctx, arg)
						if err != nil {
							r.fail(exitRun, err)
							return
						}
						fmt.Fprintln(r.Output, terminalText(text))
					}
				} else {
					fmt.Fprintln(r.Diagnostics, "pigo: unknown command; use /help")
				}
			}
		}
	} else {
		work = func(ctx context.Context, approve approval) { r.runPrompt(ctx, active, line, false, approve) }
	}
	return work, false
}

func terminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func (r invocation) whileBusy(parent context.Context, input <-chan inputEvent, display *inputDisplay, edit *atomic.Bool, work task) bool {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	edit.Store(false)
	defer edit.Store(true)
	requests := make(chan confirmation)
	done := make(chan struct{})
	ask := func(ctx context.Context, call model.ToolCall, preview string) (bool, error) {
		wait := confirmation{name: call.Name, preview: preview, answer: make(chan bool, 1)}
		select {
		case requests <- wait:
		case <-ctx.Done():
			return false, ctx.Err()
		}
		select {
		case ok := <-wait.answer:
			return ok, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	go func() { defer close(done); work(ctx, ask) }()
	var pending *confirmation
	for {
		select {
		case <-parent.Done():
			cancel()
			<-done
			return false
		case <-done:
			return true
		case request := <-requests:
			pending = &request
			fmt.Fprintln(r.Diagnostics, terminalText(request.preview))
			fmt.Fprintf(r.Diagnostics, "Allow %s? [y/N]\n", terminalText(request.name))
			display.set("review> ", "review> ", false)
			edit.Store(true)
		case event, ok := <-input:
			if !ok || event.end || event.err != nil {
				cancel()
				<-done
				return false
			}
			line := strings.TrimSpace(event.line)
			if event.cancel || line == "/cancel" {
				cancel()
				pending = nil
				edit.Store(false)
				continue
			}
			if pending != nil {
				pending.answer <- (strings.EqualFold(line, "y") || strings.EqualFold(line, "yes"))
				pending = nil
				edit.Store(false)
			} else if line != "" {
				fmt.Fprintln(r.Diagnostics, "pigo: busy; use Ctrl-C or /cancel")
			}
		}
	}
}

func withBashSession(ctx context.Context, journal *session.Journal, modelName, modelID string, thinking model.Thinking) context.Context {
	provider, _, _ := strings.Cut(modelName, "/")
	metadata := tools.BashMetadata{
		Model: modelName, ModelID: modelID, Provider: provider, ReasoningLevel: string(thinking),
	}
	if journal != nil {
		metadata.SessionID, metadata.SessionFile = journal.Header.ID, journal.Path()
	}
	return tools.WithBashMetadata(ctx, metadata)
}

func (r invocation) directShell(ctx context.Context, active **session.Journal, command string, private bool) {
	if r.permissionProfile == "read-only" {
		fmt.Fprintln(r.Diagnostics, "pigo: the read-only permission profile disables direct shell commands")
		return
	}
	if !private && *active == nil {
		j, err := r.createSession()
		if err != nil {
			r.fail(exitRun, err)
			return
		}
		*active = j
		if !r.sf.ephemeral && r.view == nil {
			fmt.Fprintln(r.Diagnostics, "pigo: session", j.Header.ID)
		}
	}
	name := r.effectiveModel(*active)
	id := ""
	var thinking model.Thinking
	if r.Models != nil {
		if selection, err := r.Models.Lookup(name); err == nil {
			id = selection.Model.ID
			thinking, _ = r.modelOptions(*active, name, selection.Model)
		}
	}
	ctx = withBashSession(ctx, *active, name, id, thinking)
	var output, status io.Writer = r.Output, r.Diagnostics
	if r.view != nil && r.view.command != nil {
		output = r.view.command(commandPanel)
	}
	display := liveOutput{out: output}
	var result model.Outcome
	if r.isolation != nil {
		result = r.isolation.RunDirect(ctx, r.workspace.CWD, command, &display)
	} else {
		result = tools.RunDirect(ctx, r.workspace.CWD, command, &display)
	}
	_ = display.finish()
	if r.view != nil && r.view.command != nil {
		status = r.view.command(shellPanel(result.Status))
	}
	switch {
	case result.ExitCode != nil:
		label := fmt.Sprintf("exit %d", *result.ExitCode)
		if result.Status == model.ToolInterrupted {
			label = "interrupted (" + label + ")"
		}
		fmt.Fprintf(status, "pigo: shell %s%s\n", label, shellElapsed(&result))
	default:
		fmt.Fprintf(status, "pigo: shell %s%s\n", result.Status, shellElapsed(&result))
	}
	if result.Truncated {
		fmt.Fprintln(status, "pigo: shell output truncated")
	}
	if !private {
		svc := session.Service{Journal: *active, Secrets: r.secrets("", "")}
		if err := svc.DirectShell(command, result); err != nil {
			r.fail(exitRun, err)
		}
	}
}

type liveOutput struct {
	out     io.Writer
	partial []byte
	last    byte
	wrote   bool
}

func (w *liveOutput) Write(p []byte) (int, error) {
	full := append(w.partial, p...)
	i := 0
	for i < len(full) && utf8.FullRune(full[i:]) {
		_, size := utf8.DecodeRune(full[i:])
		i += size
	}
	if i > 0 {
		safe := terminalText(string(full[:i]))
		if _, err := io.WriteString(w.out, safe); err != nil {
			return 0, err
		}
		w.last = safe[len(safe)-1]
		w.wrote = true
	}
	w.partial = append(w.partial[:0], full[i:]...)
	return len(p), nil
}

func (w *liveOutput) finish() error {
	if len(w.partial) != 0 {
		if _, err := io.WriteString(w.out, "�"); err != nil {
			return err
		}
		w.last = '?'
		w.wrote = true
	}
	if w.wrote && w.last != '\n' {
		_, err := io.WriteString(w.out, "\n")
		return err
	}
	return nil
}

func redact(value string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, "[redacted]")
		}
	}
	return value
}
