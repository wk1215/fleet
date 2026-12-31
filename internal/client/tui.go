package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/term"

	"fleet/internal/proto"
)

type tuiMode int

const (
	modeNormal tuiMode = iota
	modeFilter
	modeInput
	modeHelp
	modeDetail
	modeForm
	modeConfirm
)

type hostState struct {
	host    Host
	cl      *Client
	probe   Probe
	probing bool
}

type probeMsg struct {
	hs *hostState
	p  Probe
}

type xferMsg struct {
	host   string
	kind   string
	done   int64
	total  int64
	finish bool
	err    error
	dest   string
	size   int64
	dur    time.Duration
}

type transfer struct {
	host   string
	kind   string
	done   int64
	total  int64
	active bool
	start  time.Time
	cancel context.CancelFunc
}

type tui struct {
	cfg   *Config
	hosts []*hostState

	cursor int
	top    int

	width  int
	height int

	mode         tuiMode
	filter       string
	input        inputLine
	form         *form
	confirmText  string
	confirmAct   func()
	detailName   string
	status       string
	statusErr    bool
	statusAt     time.Time
	lastRefresh  time.Time
	refreshing   bool
	refreshEvery time.Duration

	xfer   *transfer
	quit   bool
	paused atomic.Bool

	keys     chan Key
	probeCh  chan probeMsg
	xferCh   chan xferMsg
	probeSem chan struct{}
	tick     *time.Ticker
	done     chan struct{}
	sigCh    chan os.Signal
	term     *term.State
	stopped  bool
}

// RunTUI runs the interactive client until the user quits.
func RunTUI(cfg *Config) error {
	if cfg == nil {
		cfg = &Config{}
	}
	cfg.normalize()
	t := &tui{
		cfg:          cfg,
		keys:         make(chan Key, 64),
		probeCh:      make(chan probeMsg, 64),
		xferCh:       make(chan xferMsg, 64),
		probeSem:     make(chan struct{}, 24),
		done:         make(chan struct{}),
		refreshEvery: time.Duration(cfg.RefreshSec) * time.Second,
	}
	t.syncHosts()
	t.applySort()
	if err := t.start(); err != nil {
		return err
	}
	defer t.stop()
	defer func() {
		for _, hs := range t.hosts {
			hs.cl.CloseIdleConnections()
		}
	}()
	if _, err := cfg.WriteSSHConfig(); err != nil {
		t.setErr("生成 ssh 配置失败: " + err.Error())
	}
	t.tick = time.NewTicker(500 * time.Millisecond)
	defer t.tick.Stop()
	t.refresh()
	for !t.quit {
		select {
		case k, ok := <-t.keys:
			if !ok {
				t.quit = true
				break
			}
			t.handleKey(k)
		case m := <-t.probeCh:
			t.handleProbe(m)
		case m := <-t.xferCh:
			t.handleXfer(m)
		case <-t.tick.C:
			t.onTick()
		}
		if !t.quit {
			t.render()
		}
	}
	return nil
}

func (t *tui) start() error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("TUI 需要交互式终端；脚本场景请用 `fleet ls --json`")
	}
	st, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	t.term = st
	t.updateSize()
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[2J\x1b[H")
	t.sigCh = make(chan os.Signal, 4)
	signal.Notify(t.sigCh, ignoredSignals()...)
	go func() {
		for range t.sigCh {
			// Swallow terminal signals; ssh owns them while it runs.
		}
	}()
	go readKeys(t.keys, t.done, &t.paused)
	return nil
}

func (t *tui) stop() {
	if t.stopped {
		return
	}
	t.stopped = true
	close(t.done)
	if t.sigCh != nil {
		signal.Stop(t.sigCh)
	}
	os.Stdout.WriteString("\x1b[?2004l\x1b[?25h\x1b[?1049l")
	if t.term != nil {
		_ = term.Restore(int(os.Stdin.Fd()), t.term)
	}
}

func (t *tui) suspend() {
	os.Stdout.WriteString("\x1b[?2004l\x1b[?25h\x1b[?1049l")
	if t.term != nil {
		_ = term.Restore(int(os.Stdin.Fd()), t.term)
	}
}

func (t *tui) resume() {
	if st, err := term.MakeRaw(int(os.Stdin.Fd())); err == nil {
		t.term = st
	}
	t.updateSize()
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?2004h\x1b[2J\x1b[H")
	t.render()
}

func (t *tui) updateSize() {
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		w, h, err = term.GetSize(int(os.Stdin.Fd()))
	}
	if err == nil && w > 0 && h > 0 {
		t.width, t.height = w, h
	}
	if t.width <= 0 {
		t.width = 80
	}
	if t.height <= 0 {
		t.height = 24
	}
}

func (t *tui) listH() int {
	h := t.height - 4
	if h < 1 {
		h = 1
	}
	return h
}

func (t *tui) syncHosts() {
	old := make(map[string]*hostState, len(t.hosts))
	for _, hs := range t.hosts {
		old[hs.host.Name] = hs
	}
	out := make([]*hostState, 0, len(t.cfg.Hosts))
	for i := range t.cfg.Hosts {
		h := t.cfg.Hosts[i]
		if o, ok := old[h.Name]; ok &&
			o.host.Addr == h.Addr && o.host.Token == h.Token && o.host.Fingerprint == h.Fingerprint {
			o.host = h
			out = append(out, o)
			delete(old, h.Name)
		} else {
			out = append(out, &hostState{host: h, cl: NewClient(h)})
		}
	}
	for _, o := range old {
		o.cl.CloseIdleConnections()
	}
	t.hosts = out
	t.applySort()
}

func (t *tui) applySort() {
	sel := ""
	if hs := t.selectedHost(); hs != nil {
		sel = hs.host.Name
	}
	key := t.cfg.Sort
	sort.SliceStable(t.hosts, func(i, j int) bool {
		a, b := t.hosts[i], t.hosts[j]
		switch key {
		case "latency":
			if a.probe.Online != b.probe.Online {
				return a.probe.Online
			}
			if a.probe.Online && b.probe.Online && a.probe.Latency != b.probe.Latency {
				return a.probe.Latency < b.probe.Latency
			}
			return strings.ToLower(a.host.Name) < strings.ToLower(b.host.Name)
		case "addr":
			return a.host.Addr < b.host.Addr
		default:
			return strings.ToLower(a.host.Name) < strings.ToLower(b.host.Name)
		}
	})
	if sel != "" {
		t.selectByName(sel)
	}
}

func (t *tui) selectByName(name string) {
	for j, idx := range t.visible() {
		if t.hosts[idx].host.Name == name {
			t.cursor = j
			return
		}
	}
}

func (t *tui) visible() []int {
	all := make([]int, 0, len(t.hosts))
	q := strings.ToLower(strings.TrimSpace(t.filter))
	for i, hs := range t.hosts {
		if q == "" {
			all = append(all, i)
			continue
		}
		hay := strings.ToLower(strings.Join([]string{
			hs.host.Name, hs.host.Addr, hs.host.Note,
			strings.Join(hs.host.Tags, " "), platformOf(hs.probe.Info),
		}, " "))
		if strings.Contains(hay, q) {
			all = append(all, i)
		}
	}
	return all
}

func (t *tui) selectedHost() *hostState {
	vis := t.visible()
	if t.cursor < 0 || t.cursor >= len(vis) {
		return nil
	}
	return t.hosts[vis[t.cursor]]
}

func (t *tui) cfgIndex(name string) int {
	for i := range t.cfg.Hosts {
		if strings.EqualFold(t.cfg.Hosts[i].Name, name) {
			return i
		}
	}
	return -1
}

func (t *tui) move(delta int) {
	vis := t.visible()
	if len(vis) == 0 {
		t.cursor = 0
		return
	}
	t.cursor += delta
	if t.cursor < 0 {
		t.cursor = 0
	}
	if t.cursor >= len(vis) {
		t.cursor = len(vis) - 1
	}
}

func (t *tui) moveTo(i int) {
	vis := t.visible()
	if len(vis) == 0 {
		t.cursor = 0
		return
	}
	if i < 0 {
		i = 0
	}
	if i >= len(vis) {
		i = len(vis) - 1
	}
	t.cursor = i
}

func (t *tui) refresh() {
	if len(t.hosts) == 0 {
		t.refreshing = false
		t.lastRefresh = time.Now()
		return
	}
	t.refreshing = true
	launched := 0
	for _, hs := range t.hosts {
		if hs.probing {
			continue
		}
		hs.probing = true
		launched++
		t.startProbe(hs)
	}
	if launched == 0 {
		t.refreshing = false
	}
}

func (t *tui) refreshHost(name string) {
	for _, hs := range t.hosts {
		if hs.host.Name != name || hs.probing {
			continue
		}
		hs.probing = true
		t.startProbe(hs)
		return
	}
}

func (t *tui) startProbe(hs *hostState) {
	go func() {
		t.probeSem <- struct{}{}
		p := hs.cl.Probe(context.Background())
		<-t.probeSem
		t.probeCh <- probeMsg{hs: hs, p: p}
	}()
}

func (t *tui) handleProbe(m probeMsg) {
	hs := m.hs
	hs.probing = false
	hs.probe = m.p
	if m.p.Online && hs.host.Fingerprint == "" && m.p.Pin != "" {
		hs.host.Fingerprint = m.p.Pin
		hs.cl.SetPin(m.p.Pin)
		if i := t.cfgIndex(hs.host.Name); i >= 0 {
			t.cfg.Hosts[i].Fingerprint = m.p.Pin
			_ = t.cfg.Save()
		}
		t.setStatus(fmt.Sprintf("%s 首次连接，已固定证书指纹 %s", hs.host.Name, m.p.Pin))
	}
	if t.cfg.Sort == "latency" {
		t.applySort()
	}
	for _, h := range t.hosts {
		if h.probing {
			return
		}
	}
	t.refreshing = false
	t.lastRefresh = time.Now()
}

func (t *tui) onTick() {
	t.updateSize()
	if t.xfer == nil && !t.refreshing && time.Since(t.lastRefresh) >= t.refreshEvery {
		t.refresh()
	}
	if t.status != "" && time.Since(t.statusAt) > 7*time.Second {
		t.status = ""
	}
}

func (t *tui) setStatus(s string) {
	t.status = s
	t.statusErr = false
	t.statusAt = time.Now()
}

func (t *tui) setErr(s string) {
	t.status = s
	t.statusErr = true
	t.statusAt = time.Now()
}

func (t *tui) handleKey(k Key) {
	switch t.mode {
	case modeFilter:
		t.handleFilterKey(k)
	case modeInput:
		t.handleInputKey(k)
	case modeForm:
		t.handleFormKey(k)
	case modeHelp:
		t.mode = modeNormal
	case modeDetail:
		if k.isRune('y') {
			t.copySSHFor(t.detailHost())
			return
		}
		t.mode = modeNormal
	case modeConfirm:
		if k.Type == keyRune && (k.Rune == 'y' || k.Rune == 'Y') {
			if t.confirmAct != nil {
				t.confirmAct()
			}
		} else {
			t.setStatus("已取消")
		}
		t.confirmAct = nil
		t.mode = modeNormal
	default:
		t.handleNormalKey(k)
	}
}

func (t *tui) handleNormalKey(k Key) {
	switch k.Type {
	case keyUp:
		t.move(-1)
	case keyDown:
		t.move(1)
	case keyPgUp:
		t.move(-t.listH())
	case keyPgDn:
		t.move(t.listH())
	case keyHome:
		t.moveTo(0)
	case keyEnd:
		t.moveTo(len(t.visible()) - 1)
	case keyEnter:
		t.sshSelected()
	case keyEsc:
		if t.filter != "" {
			t.filter = ""
			t.cursor = 0
			t.top = 0
			t.setStatus("已清除过滤")
		}
	case keyCtrl:
		switch k.Ctrl {
		case 3: // ctrl+c
			t.quit = true
		case 12: // ctrl+l
			os.Stdout.WriteString("\x1b[2J\x1b[H")
		}
	case keyRune:
		switch k.Rune {
		case 'q':
			t.quit = true
		case 'j':
			t.move(1)
		case 'k':
			t.move(-1)
		case 'g':
			t.moveTo(0)
		case 'G':
			t.moveTo(len(t.visible()) - 1)
		case 'i':
			if hs := t.selectedHost(); hs != nil {
				t.detailName = hs.host.Name
				t.mode = modeDetail
			}
		case 'u':
			t.startInput("上传 本地路径 [-> 远程路径]: ", "例: ./pkg.tar.gz -> ~/", "上传")
		case 'd':
			t.startInput("下载 远程路径 [-> 本地路径]: ", "例: ~/app.log -> ./", "下载")
		case 'a':
			t.openForm(-1)
		case 'e':
			if hs := t.selectedHost(); hs != nil {
				t.openForm(t.cfgIndex(hs.host.Name))
			}
		case 'x':
			t.askDelete()
		case 'y':
			t.copySSHFor(t.selectedHost())
		case 's':
			t.cycleSort()
		case 'r':
			t.refresh()
			t.setStatus("正在刷新…")
		case '/':
			t.mode = modeFilter
			t.input = newInputLine("/ ", "输入名称、地址、标签或备注；Enter 保留，Esc 清除", "filter")
			t.input.setValue(t.filter)
		case '?':
			t.mode = modeHelp
		}
	}
}

func (t *tui) handleFilterKey(k Key) {
	if k.Type == keyCtrl && k.Ctrl == 22 {
		t.pasteClipboard()
		return
	}
	submit, cancel := t.input.handleKey(k)
	if cancel {
		t.filter = ""
		t.cursor = 0
		t.top = 0
		t.mode = modeNormal
		t.setStatus("已清除过滤")
		return
	}
	t.filter = t.input.text()
	t.cursor = 0
	t.top = 0
	if submit {
		t.mode = modeNormal
		if t.filter != "" {
			t.setStatus(fmt.Sprintf("过滤 “%s”: %d/%d 台主机", t.filter, len(t.visible()), len(t.hosts)))
		}
	}
}

func (t *tui) startInput(prompt, hint, action string) {
	if t.selectedHost() == nil {
		t.setErr("请先添加主机（按 a）")
		return
	}
	t.mode = modeInput
	t.input = newInputLine(prompt, hint, action)
}

func (t *tui) handleInputKey(k Key) {
	if k.Type == keyCtrl && k.Ctrl == 22 {
		t.pasteClipboard()
		return
	}
	submit, cancel := t.input.handleKey(k)
	if cancel {
		t.mode = modeNormal
		t.setStatus("已取消")
		return
	}
	if submit {
		action := t.input.action
		value := strings.TrimSpace(t.input.text())
		t.mode = modeNormal
		t.doTransfer(action, value)
	}
}

func (t *tui) pasteClipboard() {
	s, err := readClipboard()
	if err != nil {
		t.setErr("读取剪贴板失败: " + err.Error() + "（可用终端粘贴快捷键 Ctrl+Shift+V）")
		return
	}
	s = cleanPaste(s)
	if s == "" {
		t.setStatus("剪贴板为空")
		return
	}
	switch t.mode {
	case modeFilter:
		t.input.insert(s)
		t.filter = t.input.text()
		t.cursor = 0
		t.top = 0
	case modeInput:
		t.input.insert(s)
	case modeForm:
		if t.form != nil {
			t.form.insert(s)
		}
	}
	t.setStatus("已粘贴")
}

func (t *tui) copySSHFor(hs *hostState) {
	if hs == nil {
		t.setErr("没有选中的主机")
		return
	}
	cmd := DescribeSSH(t.cfg, &hs.host)
	if err := copyToClipboard(cmd); err != nil {
		t.setErr("复制失败: " + err.Error())
		return
	}
	t.setStatus("已复制: " + cmd)
}

func (t *tui) sshSelected() {
	hs := t.selectedHost()
	if hs == nil {
		t.setErr("没有选中的主机")
		return
	}
	name := hs.host.Name
	t.paused.Store(true)
	// Drop any keys decoded before the reader stopped.
	for {
		select {
		case <-t.keys:
			continue
		default:
		}
		break
	}
	t.suspend()
	err := RunSSH(t.cfg, &hs.host, nil)
	t.resume()
	t.paused.Store(false)
	if err != nil {
		t.setErr(fmt.Sprintf("SSH %s: %v", name, err))
	} else {
		t.setStatus(fmt.Sprintf("SSH 会话已结束 (%s)", name))
	}
	t.refreshHost(name)
}

func (t *tui) doTransfer(kind, arg string) {
	if t.xfer != nil && t.xfer.active {
		t.setErr("已有传输进行中，请等待完成")
		return
	}
	hs := t.selectedHost()
	if hs == nil {
		t.setErr("没有选中的主机")
		return
	}
	if arg == "" {
		t.setErr("路径不能为空")
		return
	}
	left, right := splitArrow(arg)
	ctx, cancel := context.WithCancel(context.Background())
	x := &transfer{host: hs.host.Name, kind: kind, start: time.Now(), active: true, cancel: cancel}
	cl := hs.cl
	hostName := hs.host.Name

	if kind == "上传" {
		local := expandLocal(left)
		remote := right
		if remote == "" {
			remote = "~/"
		}
		fi, err := os.Stat(local)
		if err != nil {
			cancel()
			t.setErr("本地路径: " + err.Error())
			return
		}
		if fi.IsDir() {
			cancel()
			t.setErr("暂不支持上传目录，请先打包成压缩文件")
			return
		}
		x.total = fi.Size()
		t.xfer = x
		t.setStatus(fmt.Sprintf("上传 %s → %s:%s", filepath.Base(local), hostName, remote))
		go func() {
			res, err := cl.Upload(ctx, local, remote, func(done, total int64) {
				select {
				case t.xferCh <- xferMsg{host: hostName, kind: kind, done: done, total: total}:
				default:
				}
			})
			select {
			case t.xferCh <- xferMsg{host: hostName, kind: kind, finish: true, err: err, dest: res.Path, size: res.Size, dur: time.Since(x.start)}:
			case <-time.After(300 * time.Millisecond):
			}
		}()
		return
	}

	remote := left
	local := right
	if local == "" {
		local = expandLocal(t.cfg.DownloadDir)
	}
	t.xfer = x
	shownLocal := local
	if shownLocal == "" {
		shownLocal = "默认下载目录"
	}
	t.setStatus(fmt.Sprintf("下载 %s:%s → %s", hostName, remote, shownLocal))
	go func() {
		dest, n, err := cl.Download(ctx, remote, expandLocal(local), func(done, total int64) {
			select {
			case t.xferCh <- xferMsg{host: hostName, kind: kind, done: done, total: total}:
			default:
			}
		})
		select {
		case t.xferCh <- xferMsg{host: hostName, kind: kind, finish: true, err: err, dest: dest, size: n, dur: time.Since(x.start)}:
		case <-time.After(300 * time.Millisecond):
		}
	}()
}

func (t *tui) handleXfer(m xferMsg) {
	if !m.finish {
		if t.xfer != nil && t.xfer.host == m.host {
			t.xfer.done = m.done
			if m.total > 0 {
				t.xfer.total = m.total
			}
		}
		return
	}
	if t.xfer != nil && t.xfer.host == m.host {
		t.xfer.active = false
		t.xfer = nil
	}
	if m.err != nil {
		t.setErr(fmt.Sprintf("%s %s 失败: %v", m.kind, m.host, m.err))
	} else {
		speed := ""
		if m.dur > 0 && m.size > 0 {
			speed = fmt.Sprintf(" · %s/s", HumanBytes(uint64(float64(m.size)/m.dur.Seconds())))
		}
		t.setStatus(fmt.Sprintf("%s完成 %s → %s (%s, %s)%s",
			m.kind, m.host, m.dest, HumanBytes(uint64(m.size)), m.dur.Round(time.Millisecond), speed))
	}
	t.refreshHost(m.host)
}

func splitArrow(s string) (string, string) {
	for _, sep := range []string{" -> ", " → ", "->", "→"} {
		if i := strings.Index(s, sep); i >= 0 {
			return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+len(sep):])
		}
	}
	return strings.TrimSpace(s), ""
}

func expandLocal(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func (t *tui) cycleSort() {
	keys := []string{"name", "latency", "addr"}
	cur := t.cfg.Sort
	next := keys[0]
	for i, k := range keys {
		if k == cur {
			next = keys[(i+1)%len(keys)]
			break
		}
	}
	t.cfg.Sort = next
	t.applySort()
	_ = t.cfg.Save()
	label := map[string]string{"name": "名称", "latency": "延迟", "addr": "地址"}[next]
	t.setStatus("排序: " + label)
}

func relayAddrOf(r *proto.RelayConfig) string {
	if r == nil {
		return ""
	}
	return r.Addr
}

func relayTokenOf(r *proto.RelayConfig) string {
	if r == nil {
		return ""
	}
	return r.Token
}

func relayFPOf(r *proto.RelayConfig) string {
	if r == nil {
		return ""
	}
	return r.Fingerprint
}

func (t *tui) openForm(idx int) {
	f := &form{editIndex: idx}
	if idx >= 0 && idx < len(t.cfg.Hosts) {
		h := t.cfg.Hosts[idx]
		f.title = "编辑主机 " + h.Name
		f.original = h
		f.fields = []formField{
			newFormField("名称", h.Name, "唯一标识，如 home"),
			newFormField("地址", h.Addr, "agent 地址，如 192.168.1.10:7443"),
			newFormField("令牌", h.Token, "agent 安装时打印的 token"),
			newFormField("SSH 用户", h.SSHUser, "留空则使用当前用户名"),
			newFormField("SSH 端口", strconv.Itoa(h.SSHPort), "默认 22"),
			newFormField("SSH 私钥", h.SSHKey, "可选，如 ~/.ssh/id_ed25519"),
			newFormField("备注", h.Note, "可选"),
			newFormField("Relay 地址", relayAddrOf(h.Relay), "可选，公网 relay，如 relay.example.com:7443"),
			newFormField("Relay 令牌", relayTokenOf(h.Relay), "relay 令牌；不填则直连"),
			newFormField("Relay 指纹", relayFPOf(h.Relay), "relay 证书指纹 sha256:..."),
		}
	} else {
		f.title = "添加主机"
		f.fields = []formField{
			newFormField("名称", "", "唯一标识，如 home"),
			newFormField("地址", "", "agent 地址，如 192.168.1.10:7443"),
			newFormField("令牌", "", "agent 安装时打印的 token"),
			newFormField("SSH 用户", "", "留空则使用当前用户名"),
			newFormField("SSH 端口", "22", "默认 22"),
			newFormField("SSH 私钥", "", "可选，如 ~/.ssh/id_ed25519"),
			newFormField("备注", "", "可选"),
			newFormField("Relay 地址", "", "可选，公网 relay，如 relay.example.com:7443"),
			newFormField("Relay 令牌", "", "relay 令牌；不填则直连"),
			newFormField("Relay 指纹", "", "relay 证书指纹 sha256:..."),
		}
	}
	t.form = f
	t.mode = modeForm
}

func (t *tui) handleFormKey(k Key) {
	if t.form == nil {
		t.mode = modeNormal
		return
	}
	if k.Type == keyCtrl && k.Ctrl == 22 {
		t.pasteClipboard()
		return
	}
	submit, cancel := t.form.handleKey(k)
	if cancel {
		t.form = nil
		t.mode = modeNormal
		t.setStatus("已取消")
		return
	}
	if submit {
		t.submitForm()
	}
}

func (t *tui) submitForm() {
	f := t.form
	name := f.value(0)
	addr := NormalizeAddr(f.value(1))
	token := f.value(2)
	user := f.value(3)
	portStr := f.value(4)
	key := f.value(5)
	note := f.value(6)
	relayAddr := NormalizeAddr(f.value(7))
	relayToken := f.value(8)
	relayFP := f.value(9)
	if name == "" {
		f.err = "名称不能为空"
		return
	}
	if addr == "" {
		f.err = "地址不能为空"
		return
	}
	if token == "" {
		f.err = "令牌不能为空"
		return
	}
	if relayAddr != "" && (relayToken == "" || relayFP == "") {
		f.err = "配置 Relay 需要地址、Token 和指纹"
		return
	}
	port := 22
	if portStr != "" {
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 1 || p > 65535 {
			f.err = "SSH 端口必须是 1-65535"
			return
		}
		port = p
	}
	h := Host{
		Name:      name,
		Addr:      addr,
		Token:     token,
		SSHUser:   user,
		SSHPort:   port,
		SSHKey:    key,
		Note:      note,
		TimeoutMS: 1500,
	}
	if relayAddr != "" {
		h.Relay = &proto.RelayConfig{Addr: relayAddr, Token: relayToken, Fingerprint: relayFP}
	}
	if f.editIndex >= 0 && f.editIndex < len(t.cfg.Hosts) {
		old := t.cfg.Hosts[f.editIndex]
		h.Fingerprint = old.Fingerprint
		h.Tags = old.Tags
		h.SSHExtra = old.SSHExtra
		h.TimeoutMS = old.TimeoutMS
		h.AliasName = old.AliasName
		if NormalizeAddr(old.Addr) != addr {
			h.Fingerprint = ""
		}
		if err := t.cfg.ValidateName(name, f.editIndex); err != nil {
			f.err = err.Error()
			return
		}
		t.cfg.Hosts[f.editIndex] = h
	} else {
		if err := t.cfg.ValidateName(name, -1); err != nil {
			f.err = err.Error()
			return
		}
		t.cfg.Hosts = append(t.cfg.Hosts, h)
	}
	if err := t.cfg.Save(); err != nil {
		f.err = err.Error()
		return
	}
	if _, err := t.cfg.WriteSSHConfig(); err != nil {
		f.err = err.Error()
		return
	}
	t.form = nil
	t.mode = modeNormal
	t.syncHosts()
	t.selectByName(name)
	t.setStatus("已保存 " + name)
	t.refresh()
}

func (t *tui) askDelete() {
	hs := t.selectedHost()
	if hs == nil {
		return
	}
	name := hs.host.Name
	t.confirmText = fmt.Sprintf("删除主机 %s？按 y 确认，其他键取消", name)
	t.confirmAct = func() {
		if err := t.cfg.Remove(name); err != nil {
			t.setErr(err.Error())
			return
		}
		if _, err := t.cfg.WriteSSHConfig(); err != nil {
			t.setErr("生成 ssh 配置失败: " + err.Error())
		}
		t.syncHosts()
		t.setStatus("已删除 " + name)
	}
	t.mode = modeConfirm
}

func (t *tui) detailHost() *hostState {
	if t.detailName == "" {
		return t.selectedHost()
	}
	for _, hs := range t.hosts {
		if hs.host.Name == t.detailName {
			return hs
		}
	}
	return nil
}

// platformOf is a helper for the renderer.
func platformOf(info *proto.Info) string {
	if info == nil {
		return ""
	}
	if info.Platform != "" {
		return info.Platform
	}
	return info.OS
}
