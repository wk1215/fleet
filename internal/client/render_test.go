package client

import "testing"

func TestInputViewKeepsCursorVisible(t *testing.T) {
	tui := &tui{width: 30, height: 20, mode: modeInput}
	tui.input = newInputLine("上传: ", "", "上传")
	tui.input.setValue("0123456789abcdefghijklmnopqrstuvwxyz")
	tui.input.cursor = 20
	prompt, val, cur, _ := tui.inputView()
	avail := tui.width - DisplayWidth(prompt) - 2
	if got := DisplayWidth(string(val)); got > avail {
		t.Fatalf("visible value width %d > %d", got, avail)
	}
	if cur < 0 || cur > len(val) {
		t.Fatalf("cursor %d out of range %d", cur, len(val))
	}
	row, col, ok := tui.cursorPos()
	if !ok || row != tui.height-1 || col < 1 || col > tui.width {
		t.Fatalf("cursor pos = (%d,%d,%v)", row, col, ok)
	}
}

func TestFormCursorPosition(t *testing.T) {
	tui := &tui{width: 80, height: 24, mode: modeForm}
	tui.form = &form{fields: []formField{
		newFormField("名称", "abc", ""),
		newFormField("地址", "192.168.1.10:7443", ""),
	}}
	row, col, ok := tui.cursorPos()
	if !ok || row != 5 || col != 1+formPrefixW+3 {
		t.Fatalf("cursor pos = (%d,%d,%v), want (5,%d,true)", row, col, ok, 1+formPrefixW+3)
	}
	tui.form.idx = 1
	row, col, ok = tui.cursorPos()
	if !ok || row != 6 {
		t.Fatalf("second field cursor = (%d,%d,%v)", row, col, ok)
	}
	if col > tui.width {
		t.Fatalf("col %d > width %d", col, tui.width)
	}
}

func TestInputViewTrimsLongValueFromLeft(t *testing.T) {
	tui := &tui{width: 16, height: 10, mode: modeFilter}
	tui.input = newInputLine("/ ", "", "filter")
	tui.input.setValue("abcdefghijklmnop")
	tui.input.cursor = len(tui.input.value)
	_, val, cur, _ := tui.inputView()
	if DisplayWidth(string(val)) > tui.width-4 {
		t.Fatalf("value too wide: %q", string(val))
	}
	if cur != len(val) {
		t.Fatalf("cursor = %d, want end %d", cur, len(val))
	}
}
