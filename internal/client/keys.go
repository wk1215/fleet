package client

import (
	"bytes"
	"os"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type keyType int

const (
	keyRune keyType = iota
	keyCtrl
	keyUp
	keyDown
	keyLeft
	keyRight
	keyHome
	keyEnd
	keyPgUp
	keyPgDn
	keyEnter
	keyTab
	keyBacktab
	keyBackspace
	keyEsc
	keyDelete
	keyPaste
)

const (
	pasteStartSeq = "\x1b[200~"
	pasteEndSeq   = "\x1b[201~"
	maxPasteBytes = 1 << 20
)

// Key is one decoded terminal input event.
type Key struct {
	Type  keyType
	Rune  rune
	Ctrl  byte
	Paste string
}

func (k Key) isRune(r rune) bool { return k.Type == keyRune && k.Rune == r }

// readKeys decodes terminal bytes into key events. While paused is set the
// reader stops touching stdin so a child ssh process can own the terminal.
func readKeys(out chan<- Key, done <-chan struct{}, paused *atomic.Bool) {
	fd := int(os.Stdin.Fd())
	var buf []byte
	more := func(timeout time.Duration) []byte {
		if paused.Load() {
			return nil
		}
		if !waitReadable(fd, timeout) {
			return nil
		}
		if paused.Load() {
			return nil
		}
		tmp := make([]byte, 8192)
		n, err := os.Stdin.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil || n == 0 {
			return nil
		}
		return buf
	}
	emit := func(k Key) bool {
		select {
		case out <- k:
			return true
		case <-done:
			return false
		}
	}
	for {
		select {
		case <-done:
			return
		default:
		}
		if paused.Load() {
			buf = buf[:0]
			time.Sleep(15 * time.Millisecond)
			continue
		}
		if len(buf) == 0 && more(30*time.Millisecond) == nil {
			continue
		}
		k, consumed, ok := decodeKey(buf, more, func() bool { return paused.Load() })
		if consumed > 0 {
			buf = buf[consumed:]
		}
		if ok && !emit(k) {
			return
		}
	}
}

// decodeKey decodes one event from b. more appends newly read bytes to the
// caller's buffer and returns the complete buffer (nil on timeout/EOF). It
// returns the key, the number of consumed bytes, and whether a key should be
// emitted. Incomplete sequences wait briefly for the rest of the bytes.
func decodeKey(b []byte, more func(time.Duration) []byte, paused func() bool) (Key, int, bool) {
	for {
		if len(b) == 0 {
			return Key{}, 0, false
		}
		if paused() {
			return Key{}, 0, false
		}
		switch {
		case b[0] == 0x1b:
			// Lone ESC or a split bracketed-paste start.
			if len(b) == 1 {
				if nb := more(15 * time.Millisecond); nb != nil {
					b = nb
					continue
				}
				return Key{Type: keyEsc}, 1, true
			}
			if len(b) < len(pasteStartSeq) && bytes.HasPrefix([]byte(pasteStartSeq), b) {
				if nb := more(20 * time.Millisecond); nb != nil {
					b = nb
					continue
				}
				return Key{}, len(b), false
			}
			if bytes.HasPrefix(b, []byte(pasteStartSeq)) {
				return decodePaste(b, more, paused)
			}
			switch b[1] {
			case '[':
				i := 2
				for i < len(b) && !(b[i] >= 0x40 && b[i] <= 0x7e) {
					i++
				}
				if i >= len(b) {
					if nb := more(30 * time.Millisecond); nb != nil {
						b = nb
						continue
					}
					return Key{}, len(b), false
				}
				if k, ok := parseEscape(b[1 : i+1]); ok {
					return k, i + 1, true
				}
				return Key{}, i + 1, false
			case 'O':
				if len(b) < 3 {
					if nb := more(20 * time.Millisecond); nb != nil {
						b = nb
						continue
					}
					return Key{}, len(b), false
				}
				if k, ok := parseEscape(b[1:3]); ok {
					return k, 3, true
				}
				return Key{}, 3, false
			default:
				// Alt+key: swallow both bytes rather than inserting junk.
				return Key{}, 2, false
			}
		case b[0] == '\r' || b[0] == '\n':
			return Key{Type: keyEnter}, 1, true
		case b[0] == '\t':
			return Key{Type: keyTab}, 1, true
		case b[0] == 127 || b[0] == 8:
			return Key{Type: keyBackspace}, 1, true
		case b[0] < 32:
			return Key{Type: keyCtrl, Ctrl: b[0]}, 1, true
		case b[0] < 0x80:
			return Key{Type: keyRune, Rune: rune(b[0])}, 1, true
		default:
			n := utf8SeqLen(b[0])
			if len(b) < n {
				if nb := more(20 * time.Millisecond); nb != nil {
					b = nb
					continue
				}
				return Key{}, 1, false
			}
			r, size := utf8.DecodeRune(b[:n])
			if r == utf8.RuneError && size <= 1 {
				return Key{}, 1, false
			}
			return Key{Type: keyRune, Rune: r}, n, true
		}
	}
}

// decodePaste consumes a bracketed paste. The pasted text may arrive in many
// reads; it ends at ESC[201~. A missing terminator (truncated paste, terminal
// without bracketed paste end) is treated as the end of the paste after a
// short idle period, so the UI can never hang on it.
func decodePaste(b []byte, more func(time.Duration) []byte, paused func() bool) (Key, int, bool) {
	start := len(pasteStartSeq)
	for {
		content := b[start:]
		if idx := bytes.Index(content, []byte(pasteEndSeq)); idx >= 0 {
			return Key{Type: keyPaste, Paste: string(content[:idx])}, start + idx + len(pasteEndSeq), true
		}
		if len(b) > maxPasteBytes {
			return Key{Type: keyPaste, Paste: string(content)}, len(b), true
		}
		if paused() {
			return Key{}, 0, false
		}
		if nb := more(400 * time.Millisecond); nb != nil {
			b = nb
			continue
		}
		text := content
		// Do not insert a partial ESC[201~ sequence at the end.
		for i := len(pasteEndSeq) - 1; i > 0; i-- {
			if bytes.HasSuffix(text, []byte(pasteEndSeq[:i])) {
				text = text[:len(text)-i]
				break
			}
		}
		return Key{Type: keyPaste, Paste: string(text)}, len(b), true
	}
}

func utf8SeqLen(b byte) int {
	switch {
	case b >= 0xf0:
		return 4
	case b >= 0xe0:
		return 3
	case b >= 0xc0:
		return 2
	default:
		return 1
	}
}

func parseEscape(buf []byte) (Key, bool) {
	if len(buf) == 0 {
		return Key{}, false
	}
	switch buf[0] {
	case '[':
		// CSI: params then a final byte in 0x40..0x7e.
		i := 1
		for i < len(buf) && !(buf[i] >= 0x40 && buf[i] <= 0x7e) {
			i++
		}
		if i >= len(buf) {
			return Key{}, false
		}
		final := buf[i]
		params := string(buf[1:i])
		switch final {
		case 'A':
			return Key{Type: keyUp}, true
		case 'B':
			return Key{Type: keyDown}, true
		case 'C':
			return Key{Type: keyRight}, true
		case 'D':
			return Key{Type: keyLeft}, true
		case 'H':
			return Key{Type: keyHome}, true
		case 'F':
			return Key{Type: keyEnd}, true
		case 'Z':
			return Key{Type: keyBacktab}, true
		case '~':
			num := params
			for j := 0; j < len(params); j++ {
				if params[j] == ';' {
					num = params[:j]
					break
				}
			}
			switch num {
			case "1", "7":
				return Key{Type: keyHome}, true
			case "4", "8":
				return Key{Type: keyEnd}, true
			case "5":
				return Key{Type: keyPgUp}, true
			case "6":
				return Key{Type: keyPgDn}, true
			case "3":
				return Key{Type: keyDelete}, true
			}
		}
	case 'O':
		if len(buf) >= 2 {
			switch buf[1] {
			case 'A':
				return Key{Type: keyUp}, true
			case 'B':
				return Key{Type: keyDown}, true
			case 'C':
				return Key{Type: keyRight}, true
			case 'D':
				return Key{Type: keyLeft}, true
			case 'H':
				return Key{Type: keyHome}, true
			case 'F':
				return Key{Type: keyEnd}, true
			}
		}
	}
	return Key{}, false
}
