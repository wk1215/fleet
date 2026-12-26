package client

import "strings"

// inputLine is a single-line editor used for filter and transfer prompts.
type inputLine struct {
	prompt string
	hint   string
	action string
	value  []rune
	cursor int
}

func newInputLine(prompt, hint, action string) inputLine {
	return inputLine{prompt: prompt, hint: hint, action: action}
}

func (in *inputLine) text() string { return string(in.value) }

func (in *inputLine) setValue(s string) {
	in.value = []rune(s)
	in.cursor = len(in.value)
}

func (in *inputLine) insert(s string) {
	if s == "" {
		return
	}
	r := []rune(s)
	next := make([]rune, 0, len(in.value)+len(r))
	next = append(next, in.value[:in.cursor]...)
	next = append(next, r...)
	next = append(next, in.value[in.cursor:]...)
	in.value = next
	in.cursor += len(r)
}

// handleKey edits the line. It reports submit and cancel.
func (in *inputLine) handleKey(k Key) (submit, cancel bool) {
	switch k.Type {
	case keyEnter:
		return true, false
	case keyEsc:
		return false, true
	case keyRune:
		in.insert(string(k.Rune))
	case keyPaste:
		in.insert(cleanPaste(k.Paste))
	case keyBackspace:
		if in.cursor > 0 {
			in.value = append(in.value[:in.cursor-1], in.value[in.cursor:]...)
			in.cursor--
		}
	case keyDelete:
		if in.cursor < len(in.value) {
			in.value = append(in.value[:in.cursor], in.value[in.cursor+1:]...)
		}
	case keyLeft:
		if in.cursor > 0 {
			in.cursor--
		}
	case keyRight:
		if in.cursor < len(in.value) {
			in.cursor++
		}
	case keyHome:
		in.cursor = 0
	case keyEnd:
		in.cursor = len(in.value)
	case keyCtrl:
		switch k.Ctrl {
		case 1: // ctrl+a
			in.cursor = 0
		case 5: // ctrl+e
			in.cursor = len(in.value)
		case 21: // ctrl+u
			in.value = in.value[:0]
			in.cursor = 0
		case 23: // ctrl+w
			i := in.cursor
			for i > 0 && in.value[i-1] == ' ' {
				i--
			}
			for i > 0 && in.value[i-1] != ' ' {
				i--
			}
			in.value = append(in.value[:i], in.value[in.cursor:]...)
			in.cursor = i
		case 3: // ctrl+c
			return false, true
		}
	}
	return false, false
}

func cleanPaste(s string) string {
	s = strings.TrimRight(s, "\r\n")
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

type formField struct {
	label string
	value []rune
	hint  string
}

type form struct {
	title     string
	fields    []formField
	idx       int
	editIndex int
	err       string
	original  Host
}

func (f *form) handleKey(k Key) (submit, cancel bool) {
	cur := &f.fields[f.idx]
	switch k.Type {
	case keyEsc:
		return false, true
	case keyTab, keyDown:
		f.idx = (f.idx + 1) % len(f.fields)
		f.err = ""
	case keyBacktab, keyUp:
		f.idx = (f.idx - 1 + len(f.fields)) % len(f.fields)
		f.err = ""
	case keyEnter:
		if f.idx < len(f.fields)-1 {
			f.idx++
			f.err = ""
		} else {
			return true, false
		}
	case keyRune:
		cur.value = append(cur.value, k.Rune)
	case keyPaste:
		cur.value = append(cur.value, []rune(cleanPaste(k.Paste))...)
	case keyBackspace:
		if len(cur.value) > 0 {
			cur.value = cur.value[:len(cur.value)-1]
		}
	case keyCtrl:
		switch k.Ctrl {
		case 21: // ctrl+u
			cur.value = cur.value[:0]
		case 3:
			return false, true
		}
	}
	return false, false
}

func (f *form) value(i int) string { return strings.TrimSpace(string(f.fields[i].value)) }
