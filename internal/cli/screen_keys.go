package cli

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// Bubble Tea v1 delivers extended keyboard reports as an unexported byte slice.
func extendedKey(msg tea.Msg) (tea.KeyMsg, bool) {
	value := reflect.ValueOf(msg)
	if !value.IsValid() || value.Type().Name() != "unknownCSISequenceMsg" {
		return tea.KeyMsg{}, false
	}
	sequence := string(value.Bytes())
	body := sequence[2 : len(sequence)-1]
	var code, modifier, event string
	switch sequence[len(sequence)-1] {
	case 'u':
		code, modifier, _ = strings.Cut(body, ";")
		code, _, _ = strings.Cut(code, ":")
		modifier, event, _ = strings.Cut(modifier, ":")
	case '~':
		prefix, rest, _ := strings.Cut(body, ";")
		if prefix != "27" {
			return tea.KeyMsg{}, false
		}
		modifier, code, _ = strings.Cut(rest, ";")
	default:
		return tea.KeyMsg{}, false
	}
	number, err := strconv.Atoi(code)
	if err != nil || number < 0 || number > unicode.MaxRune || event == "3" {
		return tea.KeyMsg{}, false
	}
	mod := 1
	if modifier != "" {
		mod, err = strconv.Atoi(modifier)
		if err != nil || mod < 1 {
			return tea.KeyMsg{}, false
		}
	}
	return extendedCharacter(rune(number), (mod-1)&^192)
}

func extendedCharacter(char rune, modifiers int) (tea.KeyMsg, bool) {
	if char == 13 {
		switch modifiers {
		case 1:
			return tea.KeyMsg{Type: tea.KeyCtrlJ}, true
		case 2:
			return tea.KeyMsg{Type: tea.KeyEnter, Alt: true}, true
		}
	}
	if char == 9 && modifiers == 1 {
		return tea.KeyMsg{Type: tea.KeyShiftTab}, true
	}
	if modifiers == 4 || modifiers == 6 {
		char = unicode.ToUpper(char)
		if char >= '@' && char <= '_' {
			return tea.KeyMsg{Type: tea.KeyType(char - '@'), Alt: modifiers == 6}, true
		}
	}
	if modifiers > 3 {
		return tea.KeyMsg{}, false
	}
	key := tea.KeyMsg{Alt: modifiers&2 != 0}
	switch char {
	case 9, 13, 27, 127:
		key.Type = tea.KeyType(char)
	default:
		if !unicode.IsPrint(char) {
			return tea.KeyMsg{}, false
		}
		key.Type, key.Runes = tea.KeyRunes, []rune{char}
		if char == ' ' {
			key.Type = tea.KeySpace
		}
	}
	return key, true
}

func keyboardFilter(m tea.Model, msg tea.Msg) tea.Msg {
	if _, ok := msg.(tea.QuitMsg); ok {
		fmt.Fprint(m.(*screen).run.Output, "\x1b[<1u")
	}
	if key, ok := extendedKey(msg); ok {
		return key
	}
	return msg
}
