package client

import "testing"

func TestInputLineCursorEditing(t *testing.T) {
	in := newInputLine("> ", "", "upload")
	in.setValue("abcd")
	// move left twice and insert
	in.handleKey(Key{Type: keyLeft})
	in.handleKey(Key{Type: keyLeft})
	in.handleKey(Key{Type: keyRune, Rune: 'X'})
	if in.text() != "abXcd" || in.cursor != 3 {
		t.Fatalf("after insert: %q cursor=%d", in.text(), in.cursor)
	}
	// home + delete
	in.handleKey(Key{Type: keyHome})
	in.handleKey(Key{Type: keyDelete})
	if in.text() != "bXcd" || in.cursor != 0 {
		t.Fatalf("after delete: %q cursor=%d", in.text(), in.cursor)
	}
	// end + backspace
	in.handleKey(Key{Type: keyEnd})
	in.handleKey(Key{Type: keyBackspace})
	if in.text() != "bXc" || in.cursor != 3 {
		t.Fatalf("after backspace: %q cursor=%d", in.text(), in.cursor)
	}
	// ctrl+u
	in.handleKey(Key{Type: keyCtrl, Ctrl: 21})
	if in.text() != "" || in.cursor != 0 {
		t.Fatalf("after ctrl+u: %q cursor=%d", in.text(), in.cursor)
	}
}

func TestInputLinePasteAtCursor(t *testing.T) {
	in := newInputLine("> ", "", "upload")
	in.setValue("ab")
	in.cursor = 1
	in.handleKey(Key{Type: keyPaste, Paste: "XY\n"})
	if in.text() != "aXYb" || in.cursor != 3 {
		t.Fatalf("after paste: %q cursor=%d", in.text(), in.cursor)
	}
	if sub, _ := in.handleKey(Key{Type: keyEnter}); !sub {
		t.Fatal("enter should submit")
	}
	if _, cancel := in.handleKey(Key{Type: keyEsc}); !cancel {
		t.Fatal("esc should cancel")
	}
}

func TestFormCursorAndPaste(t *testing.T) {
	f := &form{fields: []formField{
		newFormField("名称", "home", ""),
		newFormField("地址", "", ""),
	}}
	if f.fields[0].cursor != 4 {
		t.Fatalf("initial cursor = %d, want 4", f.fields[0].cursor)
	}
	f.handleKey(Key{Type: keyLeft})
	f.handleKey(Key{Type: keyPaste, Paste: "X"})
	if f.value(0) != "homXe" || f.fields[0].cursor != 4 {
		t.Fatalf("paste: %q cursor=%d", f.value(0), f.fields[0].cursor)
	}
	f.handleKey(Key{Type: keyTab})
	if f.idx != 1 {
		t.Fatalf("tab idx = %d", f.idx)
	}
	f.insert("10.0.0.1:7443")
	if f.value(1) != "10.0.0.1:7443" {
		t.Fatalf("insert into second field: %q", f.value(1))
	}
	f.handleKey(Key{Type: keyBacktab})
	if f.idx != 0 {
		t.Fatalf("backtab idx = %d", f.idx)
	}
	f.handleKey(Key{Type: keyHome})
	f.handleKey(Key{Type: keyDelete})
	if f.value(0) != "omXe" {
		t.Fatalf("delete at home: %q", f.value(0))
	}
}

func TestCleanPaste(t *testing.T) {
	cases := map[string]string{
		"/tmp/a b\r\n":    "/tmp/a b",
		"line1\nline2":    "line1 line2",
		"a\r\nb\rc":       "a b c",
		"  keep spaces  ": "  keep spaces  ",
	}
	for in, want := range cases {
		if got := cleanPaste(in); got != want {
			t.Errorf("cleanPaste(%q) = %q, want %q", in, got, want)
		}
	}
}
