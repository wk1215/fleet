package client

import (
	"bufio"
	"bytes"
	"io"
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
func readKeys(br *bufio.Reader, out chan<- Key, done <-chan struct{}, paused *atomic.Bool) {
	fd := int(os.Stdin.Fd())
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
			time.Sleep(15 * time.Millisecond)
			continue
		}
		if br.Buffered() == 0 && !waitReadable(fd, 30*time.Millisecond) {
			continue
		}
		b, err := br.ReadByte()
		if err != nil {
			return
		}
		switch {
		case b == 0x1b:
			if br.Buffered() == 0 {
				// Distinguish a lone ESC from a slow escape sequence.
				time.Sleep(12 * time.Millisecond)
			}
			n := br.Buffered()
			if n == 0 {
				if !emit(Key{Type: keyEsc}) {
					return
				}
				continue
			}
			buf := make([]byte, n)
			if _, err := io.ReadFull(br, buf); err != nil {
				return
			}
			if bytes.HasPrefix(buf, []byte("[200~")) {
				// Bracketed paste: ESC [ 200 ~ ... ESC [ 201 ~
				text, ok := readPaste(br)
				if !ok {
					return
				}
				if !emit(Key{Type: keyPaste, Paste: text}) {
					return
				}
				continue
			}
			if k, ok := parseEscape(buf); ok {
				if !emit(k) {
					return
				}
			}
		case b == '\r' || b == '\n':
			if !emit(Key{Type: keyEnter}) {
				return
			}
		case b == '\t':
			if !emit(Key{Type: keyTab}) {
				return
			}
		case b == 127 || b == 8:
			if !emit(Key{Type: keyBackspace}) {
				return
			}
		case b < 32:
			if !emit(Key{Type: keyCtrl, Ctrl: b}) {
				return
			}
		case b < 0x80:
			if !emit(Key{Type: keyRune, Rune: rune(b)}) {
				return
			}
		default:
			n := utf8SeqLen(b)
			buf := make([]byte, n)
			buf[0] = b
			if n > 1 {
				if _, err := io.ReadFull(br, buf[1:]); err != nil {
					return
				}
			}
			r, _ := utf8.DecodeRune(buf)
			if !emit(Key{Type: keyRune, Rune: r}) {
				return
			}
		}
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

func readPaste(br *bufio.Reader) (string, bool) {
	var text []byte
	for {
		b, err := br.ReadByte()
		if err != nil {
			return string(text), true
		}
		if b == 0x1b {
			// Expect "[201~"
			rest := make([]byte, 0, 4)
			for len(rest) < 4 {
				c, err := br.ReadByte()
				if err != nil {
					break
				}
				rest = append(rest, c)
				if c == '~' {
					break
				}
			}
			if string(rest) == "[201~" {
				return string(text), true
			}
			text = append(text, 0x1b)
			text = append(text, rest...)
			continue
		}
		text = append(text, b)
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
