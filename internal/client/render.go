package client

import (
	"fmt"
	"os"
	"strings"
	"time"

	"fleet/internal/proto"
	"fleet/internal/version"
)

type style uint8

const (
	stPlain style = iota
	stDim
	stBold
	stGreen
	stRed
	stYellow
	stCyan
	stGray
	stSel
	stTitle
	stErr
	stGreenBold
	stYellowBold
)

func styleCode(s style) string {
	switch s {
	case stDim:
		return "\x1b[2m"
	case stBold:
		return "\x1b[1m"
	case stGreen:
		return "\x1b[32m"
	case stRed:
		return "\x1b[31m"
	case stYellow:
		return "\x1b[33m"
	case stCyan:
		return "\x1b[36m"
	case stGray:
		return "\x1b[90m"
	case stSel:
		return "\x1b[48;5;238m\x1b[97m\x1b[1m"
	case stTitle:
		return "\x1b[1m\x1b[36m"
	case stErr:
		return "\x1b[1m\x1b[31m"
	case stGreenBold:
		return "\x1b[1m\x1b[32m"
	case stYellowBold:
		return "\x1b[1m\x1b[33m"
	}
	return ""
}

type cell struct {
	text string
	st   style
}

type line []cell

func (l line) add(text string, st style) line {
	if text == "" {
		return l
	}
	return append(l, cell{text: text, st: st})
}

func (l line) width() int {
	w := 0
	for _, c := range l {
		w += DisplayWidth(c.text)
	}
	return w
}

func (l line) clip(w int) line {
	if w <= 0 {
		return nil
	}
	out := make(line, 0, len(l))
	rem := w
	for _, c := range l {
		cw := DisplayWidth(c.text)
		if cw <= rem {
			out = append(out, c)
			rem -= cw
			continue
		}
		if rem > 0 {
			if t := truncateWidth(c.text, rem); t != "" {
				out = append(out, cell{text: t, st: c.st})
			}
		}
		break
	}
	return out
}

func (l line) render(w int, fill style) string {
	l = l.clip(w)
	var b strings.Builder
	used := 0
	for _, c := range l {
		cw := DisplayWidth(c.text)
		if cw <= 0 {
			continue
		}
		if code := styleCode(c.st); code != "" {
			b.WriteString(code)
		}
		b.WriteString(c.text)
		if code := styleCode(c.st); code != "" {
			b.WriteString("\x1b[0m")
		}
		used += cw
	}
	if fill != stPlain && used < w {
		if code := styleCode(fill); code != "" {
			b.WriteString(code)
		}
		b.WriteString(strings.Repeat(" ", w-used))
		if code := styleCode(fill); code != "" {
			b.WriteString("\x1b[0m")
		}
	}
	return b.String()
}

func truncateWidth(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if DisplayWidth(s) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := RuneWidth(r)
		if used+rw > w-1 {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	b.WriteString("…")
	return b.String()
}

type layout struct {
	nameW, addrW, latW, osW, gpuW, loadW, memW, upW                int
	showAddr, showOS, showGPU, showLoad, showMem, showUp, showNote bool
}

func layoutFor(width int) layout {
	l := layout{nameW: 16, addrW: 21, latW: 7}
	switch {
	case width >= 148:
		l.nameW, l.osW, l.gpuW, l.loadW, l.memW, l.upW = 16, 20, 32, 8, 5, 8
		l.showAddr, l.showOS, l.showGPU, l.showLoad, l.showMem, l.showUp, l.showNote = true, true, true, true, true, true, true
	case width >= 126:
		l.nameW, l.osW, l.gpuW, l.loadW, l.memW, l.upW = 14, 18, 30, 7, 5, 7
		l.showAddr, l.showOS, l.showGPU, l.showLoad, l.showMem, l.showUp = true, true, true, true, true, true
	case width >= 108:
		l.nameW, l.osW, l.gpuW, l.memW, l.upW = 14, 16, 28, 5, 7
		l.showAddr, l.showOS, l.showGPU, l.showMem, l.showUp = true, true, true, true, true
	case width >= 92:
		l.nameW, l.osW, l.gpuW = 12, 14, 22
		l.showAddr, l.showOS, l.showGPU = true, true, true
	case width >= 72:
		l.nameW, l.gpuW = 14, 20
		l.showAddr, l.showGPU = true, true
	case width >= 56:
		l.nameW = 14
		l.showAddr = true
	default:
		l.nameW = width - 2 - 8 - 1
		if l.nameW < 6 {
			l.nameW = 6
		}
	}
	return l
}

func (t *tui) render() {
	if t.width <= 0 || t.height <= 0 {
		return
	}
	lines := t.buildLines()
	var b strings.Builder
	b.WriteString("\x1b[?2026h\x1b[?25l")
	for i := 0; i < t.height; i++ {
		fmt.Fprintf(&b, "\x1b[%d;1H", i+1)
		if i < len(lines) {
			b.WriteString(lines[i].render(t.width, stPlain))
		}
		b.WriteString("\x1b[0m\x1b[K")
	}
	b.WriteString("\x1b[?2026l")
	if row, col, ok := t.cursorPos(); ok {
		fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[?25h", row, col)
	}
	os.Stdout.WriteString(b.String())
}

func (t *tui) buildLines() []line {
	if t.height < 6 {
		return []line{line{}.add(" 终端窗口太小（至少 6 行）", stErr)}
	}
	lines := make([]line, 0, t.height)
	lines = append(lines, t.headerLine())
	mid := t.height - 3
	switch t.mode {
	case modeHelp:
		lines = append(lines, fitLines(t.helpLines(), mid)...)
	case modeDetail:
		lines = append(lines, fitLines(t.detailLines(), mid)...)
	case modeForm:
		lines = append(lines, fitLines(t.formLines(), mid)...)
	default:
		lines = append(lines, fitLines(t.listLines(), mid)...)
	}
	lines = append(lines, t.bottomLine(), t.footerLine())
	return lines
}

func fitLines(l []line, n int) []line {
	if len(l) > n {
		return l[:n]
	}
	return l
}

func (t *tui) headerLine() line {
	online, offline, probing := 0, 0, 0
	for _, hs := range t.hosts {
		switch {
		case hs.probe.Online:
			online++
		case hs.probing:
			probing++
		default:
			offline++
		}
	}
	l := line{}.add(" fleet ", stTitle).add("v"+version.Version, stDim).add("  │  ", stGray)
	l = l.add(fmt.Sprintf("%d 台主机  ", len(t.hosts)), stPlain)
	l = l.add(fmt.Sprintf("● %d 在线", online), stGreenBold)
	if offline > 0 {
		l = l.add(fmt.Sprintf("  ○ %d 离线", offline), stRed)
	}
	if probing > 0 {
		l = l.add(fmt.Sprintf("  ◌ %d 探测中", probing), stYellow)
	}
	l = l.add("  │  ", stGray).add(time.Now().Format("2006-01-02 15:04:05"), stPlain)
	if t.refreshing {
		l = l.add("  ↻", stCyan)
	}
	if t.filter != "" {
		l = l.add("  │  过滤: "+t.filter, stYellow)
	}
	return l
}

func (t *tui) listLines() []line {
	l := layoutFor(t.width)
	hdr := line{}.add("  ", stPlain).add(PadRight("名称", l.nameW)+" ", stGray)
	if l.showAddr {
		hdr = hdr.add(PadRight("地址", l.addrW)+" ", stGray)
	}
	hdr = hdr.add(PadLeft("延迟", l.latW)+" ", stGray)
	if l.showOS {
		hdr = hdr.add(PadRight("系统", l.osW)+" ", stGray)
	}
	if l.showGPU {
		hdr = hdr.add(PadRight("显卡", l.gpuW)+" ", stGray)
	}
	if l.showLoad {
		hdr = hdr.add(PadRight("负载", l.loadW)+" ", stGray)
	}
	if l.showMem {
		hdr = hdr.add(PadRight("内存", l.memW)+" ", stGray)
	}
	if l.showUp {
		hdr = hdr.add(PadRight("运行", l.upW)+" ", stGray)
	}
	if l.showNote {
		hdr = hdr.add("备注", stGray)
	}
	lines := []line{hdr}

	vis := t.visible()
	n := len(vis)
	h := t.listH()
	if t.cursor >= n {
		t.cursor = n - 1
	}
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor < t.top {
		t.top = t.cursor
	}
	if t.cursor >= t.top+h {
		t.top = t.cursor - h + 1
	}
	if t.top < 0 {
		t.top = 0
	}
	if maxTop := n - h; t.top > maxTop {
		t.top = maxTop
		if t.top < 0 {
			t.top = 0
		}
	}

	if n == 0 {
		if len(t.hosts) == 0 {
			lines = append(lines,
				line{}.add("", stPlain),
				line{}.add("  还没有主机。按 a 添加，或在终端执行：", stBold),
				line{}.add("", stPlain),
				line{}.add("    fleet add --name home --addr 192.168.1.10:7443 --token <agent-token> --user <ssh-user>", stCyan),
				line{}.add("", stPlain),
				line{}.add("  服务端（每台主机装一个）：", stGray),
				line{}.add("    fleetd init && fleetd run", stCyan),
			)
		} else {
			lines = append(lines, line{}.add("", stPlain), line{}.add("  没有匹配 “"+t.filter+"” 的主机（Esc 清除过滤）", stYellow))
		}
		return lines
	}
	for i := t.top; i < n && i < t.top+h; i++ {
		lines = append(lines, t.hostRow(t.hosts[vis[i]], i == t.cursor, l))
	}
	return lines
}

func (t *tui) hostRow(hs *hostState, selected bool, l layout) line {
	sel := func(s style) style {
		if selected {
			return stSel
		}
		return s
	}
	p := hs.probe
	row := line{}
	switch {
	case p.Online:
		row = row.add("● ", sel(stGreen))
	case p.Denied:
		row = row.add("✖ ", sel(stRed))
	case p.At.IsZero():
		row = row.add("◌ ", sel(stYellow))
	default:
		row = row.add("○ ", sel(stRed))
	}
	row = row.add(PadRight(Trim(hs.host.Name, l.nameW), l.nameW)+" ", sel(stBold))
	if l.showAddr {
		row = row.add(PadRight(Trim(hs.host.Addr, l.addrW), l.addrW)+" ", sel(stPlain))
	}
	lat, latSt := "-", stGray
	switch {
	case p.Online:
		lat = Latency(p.Latency)
		latSt = stGreen
		if p.Latency > 200*time.Millisecond {
			latSt = stYellow
		}
		if p.Latency > 800*time.Millisecond {
			latSt = stRed
		}
	case p.At.IsZero():
		lat, latSt = "…", stYellow
	}
	row = row.add(PadLeft(lat, l.latW)+" ", sel(latSt))

	var info *proto.Info
	if p.Online {
		info = p.Info
	}
	if l.showOS {
		osName := ""
		if info != nil {
			osName = ShortOS(info.Platform, info.OS)
		}
		row = row.add(PadRight(Trim(osName, l.osW), l.osW)+" ", sel(stPlain))
	}
	if l.showGPU {
		gpu, gst := "", stPlain
		if info != nil {
			switch {
			case !SupportsDetails(info):
				gpu, gst = "旧版 agent", stYellow
			case len(info.GPUs) == 0:
				gpu, gst = "无", stGray
			default:
				gpu, gst = GPUSummaryWidth(info.GPUs, l.gpuW), stCyan
			}
		}
		row = row.add(PadRight(gpu, l.gpuW)+" ", sel(gst))
	}
	if l.showLoad {
		v, st := "", stPlain
		if info != nil {
			v = fmt.Sprintf("%.2f", info.Load1)
			if info.CPUCores > 0 {
				switch {
				case info.Load1 > float64(info.CPUCores):
					st = stRed
				case info.Load1 > 0.8*float64(info.CPUCores):
					st = stYellow
				}
			}
		}
		row = row.add(PadRight(Trim(v, l.loadW), l.loadW)+" ", sel(st))
	}
	if l.showMem {
		v, st := "", stPlain
		if info != nil {
			v = MemPct(info.MemUsed, info.MemTotal)
			if info.MemTotal > 0 {
				switch r := float64(info.MemUsed) / float64(info.MemTotal); {
				case r > 0.85:
					st = stRed
				case r > 0.7:
					st = stYellow
				}
			}
		}
		row = row.add(PadRight(Trim(v, l.memW), l.memW)+" ", sel(st))
	}
	if l.showUp {
		v := ""
		if info != nil {
			v = HumanUptime(info.UptimeSec)
		}
		row = row.add(PadRight(Trim(v, l.upW), l.upW)+" ", sel(stPlain))
	}
	if l.showNote {
		note := hs.host.Note
		if note == "" {
			note = strings.Join(hs.host.Tags, ",")
		}
		row = row.add(note, sel(stGray))
	}
	return row
}

func (t *tui) bottomLine() line {
	switch t.mode {
	case modeFilter, modeInput:
		return t.inputCells()
	}
	if t.xfer != nil && t.xfer.active {
		return t.xferCells()
	}
	if t.status != "" && time.Since(t.statusAt) <= 7*time.Second {
		st := stPlain
		if t.statusErr {
			st = stErr
		}
		return line{}.add(" "+t.status, st)
	}
	age := "-"
	if !t.lastRefresh.IsZero() {
		age = time.Since(t.lastRefresh).Round(time.Second).String()
	}
	state := fmt.Sprintf("每 %ds 自动刷新", t.cfg.RefreshSec)
	if t.refreshing {
		state = "正在探测…"
	}
	return line{}.add(fmt.Sprintf(" 上次刷新 %s · %s", age, state), stDim)
}

const (
	formLabelW  = 10
	formPrefixW = 2 + formLabelW + 2
)

// inputView returns the visible slice of the active input line, keeping the
// cursor inside the available width.
func (t *tui) inputView() (prompt string, val []rune, cur int, hint string) {
	in := t.input
	promptW := DisplayWidth(in.prompt)
	avail := t.width - promptW - 2
	if avail < 4 {
		avail = 4
	}
	val = in.value
	cur = in.cursor
	if cur < 0 {
		cur = 0
	}
	if cur > len(val) {
		cur = len(val)
	}
	width := DisplayWidth(string(val))
	for width > avail && len(val) > 0 {
		if cur > 0 {
			width -= RuneWidth(val[0])
			val = val[1:]
			cur--
		} else {
			width -= RuneWidth(val[len(val)-1])
			val = val[:len(val)-1]
		}
	}
	return in.prompt, val, cur, in.hint
}

func (t *tui) inputCells() line {
	prompt, val, cur, hint := t.inputView()
	l := line{}.add(prompt, stCyan)
	l = l.add(string(val[:cur]), stPlain).add(string(val[cur:]), stPlain)
	if hint != "" && DisplayWidth(prompt)+DisplayWidth(string(val))+3+DisplayWidth(hint) < t.width {
		l = l.add("  "+hint, stGray)
	}
	return l
}

// formFieldView trims a form field to the available width. For the active
// field it scrolls from the left so the cursor stays visible.
func (t *tui) formFieldView(fld *formField, active bool) ([]rune, int) {
	avail := t.width - formPrefixW - 2
	if avail < 4 {
		avail = 4
	}
	val := fld.value
	cur := fld.cursor
	if cur < 0 {
		cur = 0
	}
	if cur > len(val) {
		cur = len(val)
	}
	width := DisplayWidth(string(val))
	if !active {
		for width > avail && len(val) > 0 {
			width -= RuneWidth(val[len(val)-1])
			val = val[:len(val)-1]
		}
		return val, cur
	}
	for width > avail && len(val) > 0 {
		if cur > 0 {
			width -= RuneWidth(val[0])
			val = val[1:]
			cur--
		} else {
			width -= RuneWidth(val[len(val)-1])
			val = val[:len(val)-1]
		}
	}
	return val, cur
}

// cursorPos returns the terminal position (1-based) of the text cursor for
// input and form modes.
func (t *tui) cursorPos() (int, int, bool) {
	if t.height < 6 {
		return 0, 0, false
	}
	switch t.mode {
	case modeFilter, modeInput:
		prompt, val, cur, _ := t.inputView()
		col := 1 + DisplayWidth(prompt) + DisplayWidth(string(val[:cur]))
		if col > t.width {
			col = t.width
		}
		if col < 1 {
			col = 1
		}
		row := t.height - 1
		if row < 1 {
			return 0, 0, false
		}
		return row, col, true
	case modeForm:
		f := t.form
		if f == nil || len(f.fields) == 0 {
			return 0, 0, false
		}
		val, cur := t.formFieldView(&f.fields[f.idx], true)
		row := 5 + f.idx
		if row < 1 || row > t.height-2 {
			return 0, 0, false
		}
		col := 1 + formPrefixW + DisplayWidth(string(val[:cur]))
		if col > t.width {
			col = t.width
		}
		if col < 1 {
			col = 1
		}
		return row, col, true
	}
	return 0, 0, false
}

func (t *tui) xferCells() line {
	x := t.xfer
	l := line{}.add(fmt.Sprintf(" %s %s ", x.kind, x.host), stCyan)
	if x.total > 0 {
		pct := float64(x.done) / float64(x.total) * 100
		if pct > 100 {
			pct = 100
		}
		barW := t.width / 4
		if barW > 24 {
			barW = 24
		}
		if barW < 8 {
			barW = 8
		}
		filled := int(pct / 100 * float64(barW))
		l = l.add(strings.Repeat("█", filled), stGreen)
		l = l.add(strings.Repeat("░", barW-filled), stGray)
		l = l.add(fmt.Sprintf(" %3.0f%%  %s / %s", pct, HumanBytes(uint64(x.done)), HumanBytes(uint64(x.total))), stPlain)
	} else {
		l = l.add("  "+HumanBytes(uint64(x.done)), stPlain)
	}
	if el := time.Since(x.start).Seconds(); el > 0.05 {
		l = l.add(fmt.Sprintf("  %s/s", HumanBytes(uint64(float64(x.done)/el))), stDim)
	}
	return l
}

func (t *tui) footerLine() line {
	var hints []string
	switch t.mode {
	case modeHelp, modeDetail:
		hints = []string{"任意键 返回"}
	case modeForm:
		hints = []string{"Tab 切换", "←→ 光标", "Enter 保存", "Ctrl+V 粘贴", "Esc 取消"}
	case modeConfirm:
		hints = []string{"y 确认", "其他键 取消"}
	case modeFilter:
		hints = []string{"Enter 保留", "←→ 光标", "Ctrl+V 粘贴", "Esc 清除"}
	case modeInput:
		hints = []string{"Enter 开始", "←→ 光标", "Ctrl+V 粘贴", "Esc 取消"}
	default:
		switch {
		case t.width >= 132:
			hints = []string{"↑↓ 选择", "Enter 登录", "i 详情", "u 上传", "d 下载", "a 添加", "e 编辑", "x 删除", "s 排序", "r 刷新", "/ 过滤", "y 复制", "? 帮助", "q 退出"}
		case t.width >= 126:
			hints = []string{"↑↓", "Enter 登录", "i 详情", "u 上传", "d 下载", "a 添加", "e 编辑", "x 删除", "s 排序", "r 刷新", "/ 过滤", "y 复制", "? 帮助", "q 退出"}
		case t.width >= 117:
			hints = []string{"↑↓", "Enter 登录", "i 详情", "u 上传", "d 下载", "a 添加", "e 编辑", "x 删除", "s 排序", "r 刷新", "/ 过滤", "? 帮助", "q 退出"}
		case t.width >= 72:
			hints = []string{"↑↓", "Enter 登录", "i 详情", "u 上传", "d 下载", "a 添加", "? 帮助", "q 退出"}
		default:
			hints = []string{"Enter 登录", "i 详情", "a 添加", "? 帮助", "q 退出"}
		}
	}
	l := line{}
	for i, h := range hints {
		if i > 0 {
			l = l.add(" · ", stGray)
		}
		l = l.add(h, stGray)
	}
	return l
}

func (t *tui) helpLines() []line {
	entries := [][2]string{
		{"↑ ↓ / j k", "移动选择"},
		{"PgUp PgDn / g G", "翻页 / 跳到首尾"},
		{"Enter", "SSH 登录选中的主机（复用 ControlMaster，秒开）"},
		{"← → / Home End", "在输入框/表单中移动光标"},
		{"Ctrl+V", "从系统剪贴板粘贴（终端粘贴快捷键也可用）"},
		{"y", "复制选中主机的 SSH 命令到剪贴板"},
		{"i", "查看主机详情"},
		{"u", "上传文件：本地路径 [-> 远程路径]"},
		{"d", "下载文件：远程路径 [-> 本地路径]"},
		{"a / e / x", "添加 / 编辑 / 删除主机"},
		{"s", "切换排序：名称 → 延迟 → 地址"},
		{"r", "立即刷新全部主机"},
		{"/", "过滤（名称、地址、标签、备注）"},
		{"Esc", "清除过滤"},
		{"?", "帮助"},
		{"q / Ctrl+C", "退出"},
	}
	lines := []line{line{}.add("", stPlain), line{}.add("  快捷键", stTitle)}
	for _, e := range entries {
		lines = append(lines, line{}.add("  "+PadRight(e[0], 20), stCyan).add(e[1], stPlain))
	}
	lines = append(lines,
		line{}.add("", stPlain),
		line{}.add("  文件", stTitle),
		line{}.add("  主机配置  ", stGray).add(ConfigPath(), stPlain),
		line{}.add("  SSH 配置  ", stGray).add(t.cfg.SSHConfigPath(), stPlain),
		line{}.add("  SSH 命令  ", stGray).add("ssh -F "+t.cfg.SSHConfigPath()+" fleet-<名称>", stPlain),
		line{}.add("", stPlain),
		line{}.add("  首次连接会自动固定服务端证书指纹（TOFU）；在 agent 上运行 `fleetd show` 可核对指纹和 token。", stDim),
	)
	return lines
}

func (t *tui) detailLines() []line {
	hs := t.detailHost()
	if hs == nil {
		return []line{line{}.add("  主机不存在", stErr)}
	}
	p := hs.probe
	info := p.Info
	lines := []line{line{}.add("", stPlain)}
	lines = append(lines, line{}.add("  "+hs.host.Name+"  ", stTitle).add(hs.host.Addr, stPlain))
	sepW := t.width - 4
	if sepW > 70 {
		sepW = 70
	}
	if sepW < 4 {
		sepW = 4
	}
	lines = append(lines, line{}.add("  "+strings.Repeat("─", sepW), stGray))
	kv := func(k, v string, st style) {
		lines = append(lines, line{}.add("  "+PadRight(k, 12), stGray).add(v, st))
	}
	switch {
	case p.Online:
		kv("状态", "在线 · "+Latency(p.Latency), stGreenBold)
	case p.Denied:
		kv("状态", "认证失败 · "+p.Err, stRed)
	case p.At.IsZero():
		kv("状态", "探测中…", stYellow)
	default:
		kv("状态", "离线 · "+p.Err, stRed)
	}
	if info != nil {
		kv("主机名", info.Hostname, stPlain)
		kv("系统", fmt.Sprintf("%s (%s/%s)", platformOf(info), info.OS, info.Arch), stPlain)
		if info.Kernel != "" {
			kv("内核", info.Kernel, stPlain)
		}
		up := HumanUptime(info.UptimeSec)
		if !info.BootTime.IsZero() {
			up += "（启动于 " + info.BootTime.Local().Format("2006-01-02 15:04") + "）"
		}
		kv("运行时间", up, stPlain)
		kv("CPU", fmt.Sprintf("%d 核 · 负载 %.2f / %.2f / %.2f", info.CPUCores, info.Load1, info.Load5, info.Load15), stPlain)
		if len(info.GPUs) > 0 {
			kv("显卡", GPUSummaryWidth(info.GPUs, t.width-18), stPlain)
			if n := GPUCount(info.GPUs); n > 1 {
				kv("显存合计", fmt.Sprintf("%s（%d 张）", HumanVRAM(GPUTotalVRAM(info.GPUs)), n), stPlain)
			}
		} else {
			kv("显卡", "未检测到", stGray)
		}
		kv("内存", fmt.Sprintf("%s / %s (%s)", HumanBytes(info.MemUsed), HumanBytes(info.MemTotal), MemPct(info.MemUsed, info.MemTotal)), stPlain)
		if info.SwapTotal > 0 {
			kv("交换", fmt.Sprintf("%s / %s", HumanBytes(info.SwapUsed), HumanBytes(info.SwapTotal)), stPlain)
		}
		if info.DiskTotal > 0 {
			kv("磁盘", fmt.Sprintf("%s 可用 / %s（已用 %s）", HumanBytes(info.DiskFree), HumanBytes(info.DiskTotal), MemPct(info.DiskTotal-info.DiskFree, info.DiskTotal)), stPlain)
		}
		if len(info.IPs) > 0 {
			kv("IP", strings.Join(info.IPs, ", "), stPlain)
		}
		agentText := fmt.Sprintf("%s · 启动于 %s", info.AgentVersion, info.AgentStarted.Local().Format("2006-01-02 15:04"))
		agentSt := stPlain
		if !SupportsDetails(info) {
			agentText = fmt.Sprintf("%s（旧版，不支持系统版本/GPU 详情）· 启动于 %s", info.AgentVersion, info.AgentStarted.Local().Format("2006-01-02 15:04"))
			agentSt = stYellow
		}
		kv("Agent", agentText, agentSt)
		kv("服务端时间", info.ServerTime.Local().Format("2006-01-02 15:04:05"), stPlain)
	}
	kv("标签", joinOr(hs.host.Tags, "（无）"), stPlain)
	kv("SSH", DescribeSSH(t.cfg, &hs.host), stCyan)
	if hs.host.Relay != nil {
		kv("Relay", hs.host.Relay.Addr, stCyan)
	}
	kv("指纹", orDefault(hs.host.Fingerprint, "未固定（首次连接自动固定）"), stPlain)
	kv("令牌", maskToken(hs.host.Token), stDim)
	if hs.host.Note != "" {
		kv("备注", hs.host.Note, stPlain)
	}
	lines = append(lines, line{}.add("", stPlain), line{}.add("  按任意键返回", stDim))
	return lines
}

func (t *tui) formLines() []line {
	f := t.form
	if f == nil {
		return nil
	}
	lines := []line{line{}.add("", stPlain), line{}.add("  "+f.title, stTitle), line{}.add("", stPlain)}
	for i := range f.fields {
		fld := &f.fields[i]
		active := i == f.idx
		val, _ := t.formFieldView(fld, active)
		labelSt := stGray
		if active {
			labelSt = stCyan
		}
		l := line{}.add("  "+PadRight(fld.label, formLabelW), labelSt)
		if active {
			l = l.add("▸ ", stCyan).add(string(val), stBold)
		} else {
			l = l.add("  "+string(val), stPlain)
		}
		lines = append(lines, l)
	}
	lines = append(lines, line{}.add("", stPlain))
	cur := f.fields[f.idx]
	if cur.hint != "" {
		lines = append(lines, line{}.add("  "+cur.hint, stGray))
	}
	if f.err != "" {
		lines = append(lines, line{}.add("  ✗ "+f.err, stErr))
	}
	lines = append(lines,
		line{}.add("", stPlain),
		line{}.add("  首次添加会自动连接并固定服务端证书指纹。", stDim),
	)
	return lines
}

func joinOr(s []string, def string) string {
	if len(s) == 0 {
		return def
	}
	return strings.Join(s, ", ")
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func maskToken(s string) string {
	r := []rune(s)
	if len(r) <= 8 {
		return "••••••••"
	}
	return string(r[:4]) + "…" + string(r[len(r)-4:])
}
