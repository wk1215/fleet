package client

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// readClipboard returns the local clipboard text. It is used as a fallback for
// terminals that do not send bracketed paste for Ctrl+V.
func readClipboard() (string, error) {
	var cmds [][]string
	switch runtime.GOOS {
	case "linux":
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			cmds = append(cmds, []string{"wl-paste", "--no-newline"})
		}
		if os.Getenv("DISPLAY") != "" {
			cmds = append(cmds, []string{"xclip", "-selection", "clipboard", "-o"})
			cmds = append(cmds, []string{"xsel", "--clipboard", "--output"})
		}
	case "darwin":
		cmds = append(cmds, []string{"pbpaste"})
	case "windows":
		cmds = append(cmds,
			[]string{"powershell", "-NoProfile", "-NonInteractive", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-Clipboard -Raw"},
			[]string{"powershell", "-NoProfile", "-NonInteractive", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-Clipboard"},
		)
	default:
		return "", errors.New("当前平台不支持读取剪贴板")
	}
	var lastErr error
	for _, c := range cmds {
		if _, err := exec.LookPath(c[0]); err != nil {
			lastErr = err
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		out, err := exec.CommandContext(ctx, c[0], c[1:]...).Output()
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		return strings.TrimRight(string(out), "\r\n"), nil
	}
	if lastErr == nil {
		lastErr = errors.New("没有找到剪贴板工具")
	}
	return "", lastErr
}

// copyToClipboard copies text to the clipboard. OSC 52 is always emitted so
// that it works through ssh/tmux when the terminal allows it; native clipboard
// tools are used as a fallback.
func copyToClipboard(text string) error {
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	if len(b64) < 200000 {
		_, _ = os.Stdout.WriteString("\x1b]52;c;" + b64 + "\x07")
	}

	var cmds [][]string
	switch runtime.GOOS {
	case "linux":
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			cmds = append(cmds, []string{"wl-copy"})
		}
		if os.Getenv("DISPLAY") != "" {
			cmds = append(cmds, []string{"xclip", "-selection", "clipboard"})
			cmds = append(cmds, []string{"xsel", "--clipboard", "--input"})
		}
	case "darwin":
		cmds = append(cmds, []string{"pbcopy"})
	case "windows":
		ps := "[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + b64 + "')) | Set-Clipboard"
		cmds = append(cmds, []string{"powershell", "-NoProfile", "-NonInteractive", "-Command", ps})
	}
	for _, c := range cmds {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		cmd := exec.CommandContext(ctx, c[0], c[1:]...)
		cmd.Stdin = strings.NewReader(text)
		err := cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
	}
	// OSC 52 was already sent; the terminal may or may not honor it.
	return nil
}
