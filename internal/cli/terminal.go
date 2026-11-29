package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

type consoleWriter struct {
	out  io.Writer
	lock *sync.Mutex
}

func (w consoleWriter) Write(p []byte) (int, error) {
	w.lock.Lock()
	defer w.lock.Unlock()
	_, err := io.WriteString(w.out, strings.ReplaceAll(string(p), "\n", "\r\n"))
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

type editor struct {
	text      []byte
	key       []byte
	paste     bool
	overflow  bool
	cursor    int
	history   []string
	historyAt int
	draft     string
	carriage  bool
}

const pasteStart = "\x1b[200~"
const pasteEnd = "\x1b[201~"

type inputDisplay struct {
	mu             sync.Mutex
	out            io.Writer
	prompt, styled string
	history        bool
}

func (d *inputDisplay) set(prompt, styled string, history bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.prompt, d.styled, d.history = prompt, styled, history
	fmt.Fprint(d.out, styled)
}

func (d *inputDisplay) draw(state *editor, width int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	view, back := inputViewport(state.text, state.cursor, max(1, width-textColumns(d.prompt)-1))
	fmt.Fprint(d.out, "\r\x1b[2K", d.styled, view)
	if back > 0 {
		fmt.Fprintf(d.out, "\x1b[%dD", back)
	}
}

func (d *inputDisplay) submit(event inputEvent, state *editor) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if event.cancel {
		fmt.Fprint(d.out, "\r\x1b[2K", d.styled, "^C\n")
		return
	}
	if event.overflow || event.end {
		fmt.Fprint(d.out, "\r\x1b[2K\n")
		return
	}
	line := terminalText(event.line)
	visible := []rune(line)
	if len(visible) > 500 {
		line = string(visible[:500]) + "…"
	}
	fmt.Fprint(d.out, "\r\x1b[2K", d.styled, line, "\n")
	if d.history {
		state.remember(event.line)
	}
}

func readTerminal(ctx context.Context, file *os.File, display *inputDisplay, editable *atomic.Bool) (<-chan inputEvent, <-chan struct{}) {
	result := make(chan inputEvent, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(result)
		send := func(event inputEvent) bool {
			select {
			case result <- event:
				return true
			case <-ctx.Done():
				return false
			}
		}
		var state editor
		native := int(file.Fd())
		size := func() int {
			w, _, err := term.GetSize(native)
			if err != nil || w < 10 {
				return 80
			}
			return w
		}
		width := size()
		fd := []unix.PollFd{{Fd: int32(native), Events: unix.POLLIN}}
		buffer := make([]byte, 4096)
		for ctx.Err() == nil {
			ready, err := unix.Poll(fd, 100)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil {
				send(inputEvent{err: err})
				return
			}
			if ready == 0 {
				if next := size(); next != width {
					width = next
					if editable.Load() && len(state.text) != 0 && !state.paste {
						display.draw(&state, width)
					}
				}
				continue
			}
			n, err := file.Read(buffer)
			if err != nil {
				if errors.Is(err, io.EOF) {
					send(inputEvent{end: true})
				} else {
					send(inputEvent{err: err})
				}
				return
			}
			dirty := false
			for _, b := range buffer[:n] {
				changed, event := state.feed(b)
				if changed != "" {
					dirty = true
				}
				if !event.submitted && !event.end && !event.cancel && !event.overflow {
					continue
				}
				if editable.Load() {
					display.submit(event, &state)
				}
				dirty = false
				if !send(event) || event.end {
					return
				}
			}
			if dirty && editable.Load() && !state.paste {
				width = size()
				display.draw(&state, width)
			}
		}
	}()
	return result, done
}

func (e *editor) feed(b byte) (string, inputEvent) {
	if len(e.key) != 0 || b == 27 {
		e.key = append(e.key, b)
		key := string(e.key)
		switch key {
		case pasteStart:
			e.paste = true
			e.carriage = false
		case pasteEnd:
			e.paste = false
			e.carriage = false
		default:
			if strings.HasPrefix(pasteStart, key) || strings.HasPrefix(pasteEnd, key) {
				return "", inputEvent{}
			}
			if len(key) < 32 && len(key) >= 2 && (key[1] == '[' || key[1] == 'O') && !(len(key) >= 3 && b >= 0x40 && b <= 0x7e) {
				return "", inputEvent{}
			}
			if !e.paste {
				switch key {
				case "\x1b[A", "\x1bOA":
					e.recall(-1)
				case "\x1b[B", "\x1bOB":
					e.recall(1)
				case "\x1b[D", "\x1bOD":
					e.left()
				case "\x1b[C", "\x1bOC":
					e.right()
				case "\x1b[H", "\x1bOH", "\x1b[1~", "\x1b[7~":
					e.cursor = 0
				case "\x1b[F", "\x1bOF", "\x1b[4~", "\x1b[8~":
					e.cursor = len(e.text)
				case "\x1b[3~":
					e.delete()
				}
			}
		}
		e.key = nil
		return "changed", inputEvent{}
	}
	if e.paste {
		if b == '\r' {
			e.carriage = true
			b = '\n'
		} else {
			wasCR := e.carriage
			e.carriage = false
			if b == '\n' && wasCR {
				return "", inputEvent{}
			}
		}
	} else {
		switch b {
		case 3:
			e.reset()
			return "changed", inputEvent{cancel: true}
		case 4:
			if len(e.text) == 0 {
				return "", inputEvent{end: true}
			}
			e.delete()
			return "changed", inputEvent{}
		case '\n', '\r':
			event := inputEvent{line: string(e.text), submitted: true, overflow: e.overflow}
			e.reset()
			return "changed", event
		case 8, 127:
			old := e.cursor
			e.left()
			e.text = append(e.text[:e.cursor], e.text[old:]...)
			return "changed", inputEvent{}
		case 1:
			e.cursor = 0
			return "changed", inputEvent{}
		case 5:
			e.cursor = len(e.text)
			return "changed", inputEvent{}
		case 21:
			e.text = append(e.text[:0], e.text[e.cursor:]...)
			e.cursor = 0
			return "changed", inputEvent{}
		case 11:
			e.text = e.text[:e.cursor]
			return "changed", inputEvent{}
		}
	}
	if b < 32 && b != '\n' && b != '\t' || b == 127 {
		return "", inputEvent{}
	}
	if len(e.text) >= inputLimit {
		e.overflow = true
		return "", inputEvent{}
	}
	e.text = append(e.text, 0)
	copy(e.text[e.cursor+1:], e.text[e.cursor:])
	e.text[e.cursor] = b
	e.cursor++
	return "changed", inputEvent{}
}

func (e *editor) reset() {
	e.text = nil
	e.cursor = 0
	e.overflow = false
	e.historyAt = len(e.history)
	e.draft = ""
}

func (e *editor) left() {
	if e.cursor > 0 {
		_, n := utf8.DecodeLastRune(e.text[:e.cursor])
		e.cursor -= n
	}
}

func (e *editor) right() {
	if e.cursor < len(e.text) {
		_, n := utf8.DecodeRune(e.text[e.cursor:])
		e.cursor += n
	}
}

func (e *editor) delete() {
	start := e.cursor
	e.right()
	e.text = append(e.text[:start], e.text[e.cursor:]...)
	e.cursor = start
}

func (e *editor) remember(line string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "!!") || len(line) > 16<<10 {
		return
	}
	if len(e.history) != 0 && e.history[len(e.history)-1] == line {
		return
	}
	if len(e.history) == 30 {
		e.history = append(e.history[:0], e.history[1:]...)
	}
	e.history = append(e.history, line)
	e.historyAt = len(e.history)
}

func (e *editor) recall(step int) {
	next := e.historyAt + step
	if next < 0 || next > len(e.history) {
		return
	}
	if e.historyAt == len(e.history) {
		e.draft = string(e.text)
	}
	e.historyAt = next
	value := e.draft
	if next < len(e.history) {
		value = e.history[next]
	}
	e.text = []byte(value)
	e.cursor = len(e.text)
	e.overflow = false
}

func inputViewport(text []byte, cursor, width int) (string, int) {
	display := func(text []byte) string {
		return strings.NewReplacer("\n", "↵", "\t", " ").Replace(terminalText(string(text)))
	}
	// Limit scans to the part of a potentially large paste visible near the cursor.
	left, right := display(text[max(0, cursor-4*(width+1)):cursor]), display(text[cursor:min(len(text), cursor+4*(width+1))])
	var out strings.Builder
	suffix := takeColumns(right, width/3)
	leftWidth := width - textColumns(suffix)
	prefix := []rune(left)
	end := len(prefix)
	start := end
	for remaining := leftWidth; start > 0; {
		c := runeColumns(prefix[start-1])
		if c > remaining {
			break
		}
		remaining -= c
		start--
	}
	if start > 0 || cursor > 4*(width+1) {
		prefix = prefix[start:]
		if len(prefix) > 0 {
			prefix = prefix[1:]
		}
		out.WriteRune('‹')
	} else {
		prefix = prefix[start:]
	}
	out.WriteString(string(prefix))
	rest := width - textColumns(out.String())
	suffix = takeColumns(right, max(0, rest))
	if len(suffix) < len(right) || cursor+4*(width+1) < len(text) {
		suffix = takeColumns(suffix, max(0, rest-1))
		if rest > 0 {
			suffix += "›"
		}
	}
	out.WriteString(suffix)
	return out.String(), textColumns(suffix)
}

func takeColumns(s string, width int) string {
	for i, r := range s {
		width -= runeColumns(r)
		if width < 0 {
			return s[:i]
		}
	}
	return s
}

func textColumns(s string) int {
	width := 0
	for _, r := range s {
		width += runeColumns(r)
	}
	return width
}

func runeColumns(r rune) int {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if r >= 0x1100 && (r <= 0x115f || r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7a3 ||
		r >= 0xf900 && r <= 0xfaff || r >= 0xff00 && r <= 0xff60 || r >= 0x1f300 && r <= 0x1faff || r >= 0x20000 && r <= 0x3fffd) {
		return 2
	}
	return 1
}
