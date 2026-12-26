package client

import (
	"testing"
	"time"
)

func noMore(time.Duration) []byte { return nil }
func notPaused() bool             { return false }

func TestDecodeBracketedPasteSingleRead(t *testing.T) {
	input := "\x1b[200~/tmp/a b.txt\x1b[201~q"
	k, n, ok := decodeKey([]byte(input), noMore, notPaused)
	if !ok || k.Type != keyPaste || k.Paste != "/tmp/a b.txt" {
		t.Fatalf("got %+v ok=%v, want paste /tmp/a b.txt", k, ok)
	}
	if n != len(input)-1 {
		t.Fatalf("consumed %d bytes, want %d", n, len(input)-1)
	}
	k2, n2, ok2 := decodeKey([]byte(input)[n:], noMore, notPaused)
	if !ok2 || k2.Type != keyRune || k2.Rune != 'q' || n2 != 1 {
		t.Fatalf("trailing key: %+v n=%d ok=%v", k2, n2, ok2)
	}
}

func TestDecodeBracketedPasteSplitAcrossReads(t *testing.T) {
	chunks := []string{"\x1b[20", "0~/data/my file", "\x1b[20", "1~"}
	var buf []byte
	next := 1
	buf = append(buf, []byte(chunks[0])...)
	more := func(time.Duration) []byte {
		if next >= len(chunks) {
			return nil
		}
		buf = append(buf, []byte(chunks[next])...)
		next++
		return buf
	}
	k, n, ok := decodeKey(buf, more, notPaused)
	if !ok || k.Type != keyPaste || k.Paste != "/data/my file" {
		t.Fatalf("got %+v ok=%v", k, ok)
	}
	if n != len(buf) {
		t.Fatalf("consumed %d, want %d", n, len(buf))
	}
}

func TestDecodePasteWithoutTerminator(t *testing.T) {
	buf := []byte("\x1b[200~abc")
	k, n, ok := decodeKey(buf, noMore, notPaused)
	if !ok || k.Type != keyPaste || k.Paste != "abc" || n != len(buf) {
		t.Fatalf("got %+v n=%d ok=%v", k, n, ok)
	}
	// A partial terminator must not be inserted as text.
	buf = []byte("\x1b[200~abc\x1b[20")
	k, n, ok = decodeKey(buf, noMore, notPaused)
	if !ok || k.Type != keyPaste || k.Paste != "abc" || n != len(buf) {
		t.Fatalf("partial terminator: %+v n=%d ok=%v", k, n, ok)
	}
}

func TestDecodePasteStartSplit(t *testing.T) {
	var buf = []byte("\x1b[20")
	more := func(time.Duration) []byte {
		buf = append(buf, []byte("0~hello\x1b[201~")...)
		return buf
	}
	k, n, ok := decodeKey(buf, more, notPaused)
	if !ok || k.Type != keyPaste || k.Paste != "hello" || n != len(buf) {
		t.Fatalf("got %+v n=%d ok=%v", k, n, ok)
	}
}

func TestDecodeEmptyPaste(t *testing.T) {
	k, n, ok := decodeKey([]byte("\x1b[200~\x1b[201~"), noMore, notPaused)
	if !ok || k.Type != keyPaste || k.Paste != "" || n != len("\x1b[200~\x1b[201~") {
		t.Fatalf("got %+v n=%d ok=%v", k, n, ok)
	}
}

func TestDecodeUTF8Split(t *testing.T) {
	s := []byte("中")
	var buf = append([]byte{}, s[0])
	more := func(time.Duration) []byte {
		buf = append(buf, s[1:]...)
		return buf
	}
	k, n, ok := decodeKey(buf, more, notPaused)
	if !ok || k.Type != keyRune || k.Rune != '中' || n != len(s) {
		t.Fatalf("got %+v n=%d ok=%v", k, n, ok)
	}
}

func TestDecodeLoneEscAndArrows(t *testing.T) {
	k, n, ok := decodeKey([]byte("\x1b"), noMore, notPaused)
	if !ok || k.Type != keyEsc || n != 1 {
		t.Fatalf("lone esc: %+v n=%d ok=%v", k, n, ok)
	}
	for seq, want := range map[string]keyType{
		"\x1b[A":  keyUp,
		"\x1b[B":  keyDown,
		"\x1b[C":  keyRight,
		"\x1b[D":  keyLeft,
		"\x1b[H":  keyHome,
		"\x1b[F":  keyEnd,
		"\x1b[5~": keyPgUp,
		"\x1b[6~": keyPgDn,
		"\x1b[3~": keyDelete,
	} {
		k, n, ok := decodeKey([]byte(seq), noMore, notPaused)
		if !ok || k.Type != want || n != len(seq) {
			t.Errorf("decodeKey(%q) = %+v n=%d ok=%v, want %v", seq, k, n, ok, want)
		}
	}
}

func TestDecodeAltKeyIsIgnored(t *testing.T) {
	k, n, ok := decodeKey([]byte("\x1bx"), noMore, notPaused)
	if ok || n != 2 {
		t.Fatalf("alt key: %+v n=%d ok=%v", k, n, ok)
	}
}

func TestDecodePasteWithTrailingInput(t *testing.T) {
	input := "\x1b[200~a\x1b[201~\x1b[200~b\x1b[201~"
	k1, n1, ok1 := decodeKey([]byte(input), noMore, notPaused)
	if !ok1 || k1.Paste != "a" {
		t.Fatalf("first paste: %+v ok=%v", k1, ok1)
	}
	k2, n2, ok2 := decodeKey([]byte(input)[n1:], noMore, notPaused)
	if !ok2 || k2.Paste != "b" {
		t.Fatalf("second paste: %+v ok=%v", k2, ok2)
	}
	if n1+n2 != len(input) {
		t.Fatalf("consumed %d+%d, want %d", n1, n2, len(input))
	}
}
