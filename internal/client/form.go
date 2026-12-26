package client

import "strings"

const maxEditRunes = 64 << 10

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
	in.value = insertRunes(in.value, in.cursor, []rune(s))
	in.cursor += len([]rune(s))
}

// handleKey edits the line. It reports submit and cancel.
func (in *inputLine) handleKey(k Key) (submit, cancel bool) {
	if k.Type == keyCtrl && k.Ctrl == 3 { // ctrl+c
		return false, true
	}
	switch k.Type {
	case keyEnter:
		return true, false
	case keyEsc:
		return false, true
	}
	editRunes(&in.value, &in.cursor, k)
	return false, false
}

// editRunes applies a text-editing key to a rune buffer at the cursor. It
// returns false for keys that are not editing keys (navigation between fields,
// submit, etc.).
func editRunes(value *[]rune, cursor *int, k Key) bool {
	v := *value
	c := *cursor
	if c < 0 {
		c = 0
	}
	if c > len(v) {
		c = len(v)
	}
	switch k.Type {
	case keyRune:
		if len(v) < maxEditRunes {
			v = insertRunes(v, c, []rune{k.Rune})
			c++
		}
	case keyPaste:
		r := []rune(cleanPaste(k.Paste))
		if len(r) > maxEditRunes {
			r = r[:maxEditRunes]
		}
		if room := maxEditRunes - len(v); room > 0 {
			if len(r) > room {
				r = r[:room]
			}
			v = insertRunes(v, c, r)
			c += len(r)
		}
	case keyBackspace:
		if c > 0 {
			v = append(v[:c-1], v[c:]...)
			c--
		}
	case keyDelete:
		if c < len(v) {
			v = append(v[:c], v[c+1:]...)
		}
	case keyLeft:
		if c > 0 {
			c--
		}
	case keyRight:
		if c < len(v) {
			c++
		}
	case keyHome:
		c = 0
	case keyEnd:
		c = len(v)
	case keyCtrl:
		switch k.Ctrl {
		case 1: // ctrl+a
			c = 0
		case 5: // ctrl+e
			c = len(v)
		case 21: // ctrl+u
			v = v[:0]
			c = 0
		case 23: // ctrl+w
			i := c
			for i > 0 && v[i-1] == ' ' {
				i--
			}
			for i > 0 && v[i-1] != ' ' {
				i--
			}
			v = append(v[:i], v[c:]...)
			c = i
		default:
			return false
		}
	default:
		return false
	}
	*value = v
	*cursor = c
	return true
}

func insertRunes(v []rune, at int, r []rune) []rune {
	if len(r) == 0 {
		return v
	}
	out := make([]rune, 0, len(v)+len(r))
	out = append(out, v[:at]...)
	out = append(out, r...)
	out = append(out, v[at:]...)
	return out
}

func cleanPaste(s string) string {
	s = strings.TrimRight(s, "\r\n")
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

type formField struct {
	label  string
	value  []rune
	cursor int
	hint   string
}

func newFormField(label, value, hint string) formField {
	r := []rune(value)
	return formField{label: label, value: r, cursor: len(r), hint: hint}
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
	if k.Type == keyCtrl && k.Ctrl == 3 { // ctrl+c
		return false, true
	}
	switch k.Type {
	case keyEsc:
		return false, true
	case keyTab, keyDown:
		f.idx = (f.idx + 1) % len(f.fields)
		f.err = ""
		return false, false
	case keyBacktab, keyUp:
		f.idx = (f.idx - 1 + len(f.fields)) % len(f.fields)
		f.err = ""
		return false, false
	case keyEnter:
		if f.idx < len(f.fields)-1 {
			f.idx++
			f.err = ""
			return false, false
		}
		return true, false
	}
	cur := &f.fields[f.idx]
	editRunes(&cur.value, &cur.cursor, k)
	return false, false
}

func (f *form) insert(s string) {
	if f == nil || len(f.fields) == 0 {
		return
	}
	cur := &f.fields[f.idx]
	editRunes(&cur.value, &cur.cursor, Key{Type: keyPaste, Paste: s})
}

func (f *form) value(i int) string { return strings.TrimSpace(string(f.fields[i].value)) }
