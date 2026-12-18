package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Rahul-aithal/lanchat/p2p"
	"github.com/Rahul-aithal/lanchat/usage"
)

const (
	maxEntries   = 2000
	sidebarWidth = 24
	maxInputRows = 8
	// Enter is held back this long: if another key arrives first, it was part
	// of a paste (terminals without bracketed paste, e.g. Windows) and becomes
	// a newline instead of sending half the snippet.
	enterDelay = 15 * time.Millisecond
	// How often the resource usage panel refreshes.
	usageInterval = 2 * time.Second
	// If nobody has shown up after this long, explain the usual causes.
	aloneHintDelay = 15 * time.Second
	maxHistory     = 200
)

type entryKind int

const (
	kindChat entryKind = iota
	kindSys
	kindErr
	kindNotice
)

type entry struct {
	kind     entryKind
	msg      p2p.Message
	text     string
	mine     bool
	idx      int
	expanded bool
	cache    string
	cacheW   int
}

type sendTick struct{ seq int }

type usageTick struct{}

type aloneTick struct{}

// Notice is a message from outside the chat (e.g. "update available") shown
// as a highlighted system line.
type Notice string

func tickUsage() tea.Cmd {
	return tea.Tick(usageInterval, func(time.Time) tea.Msg { return usageTick{} })
}

type Model struct {
	node     *p2p.Node
	roomDesc string

	vp viewport.Model
	ta textarea.Model

	entries []*entry
	nextIdx int
	peers   []p2p.PeerInfo

	w, h         int
	ready        bool
	keySeq       int
	pendingEnter bool
	quitting     bool

	sampler *usage.Sampler
	usage   usage.Snapshot

	// Input history for ↑/↓, oldest first. histPos == len(history) means
	// not browsing; draft keeps what was typed before browsing started.
	history []string
	histPos int
	draft   string
}

func New(node *p2p.Node, room string) *Model {
	ta := textarea.New()
	ta.Placeholder = "Type a message, paste code, or /help"
	ta.Prompt = "│ "
	ta.ShowLineNumbers = false
	ta.CharLimit = 0
	ta.MaxHeight = 0
	ta.SetHeight(1)
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("ctrl+j", "alt+enter"))
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.Focus()

	desc := warnStyle.Render("public (no password)")
	if room != "" {
		desc = accent.Render("private #" + node.RoomTag()[:6])
	}
	m := &Model{node: node, roomDesc: desc, ta: ta, nextIdx: 1, sampler: usage.NewSampler()}
	m.usage = m.sampler.Sample()
	m.sys("Welcome to lanchat! Others on this Wi-Fi running lanchat with the same room appear automatically.")
	if addrs := node.LocalAddrs(); len(addrs) > 0 {
		m.sys("Your address: " + strings.Join(addrs, ", ") + "  (others can /connect to it if discovery is blocked)")
	}
	m.sys("Type /help for commands.")
	if room == "" {
		m.sys("Tip: start with --room <password> to encrypt with a shared secret before sharing tokens.")
	}
	return m
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, tea.SetWindowTitle("lanchat"), tickUsage(),
		tea.Tick(aloneHintDelay, func(time.Time) tea.Msg { return aloneTick{} }))
}

// ---- entries ----

func (m *Model) add(e *entry) {
	if e.kind == kindChat {
		e.idx = m.nextIdx
		m.nextIdx++
	}
	m.entries = append(m.entries, e)
	if len(m.entries) > maxEntries {
		m.entries = append([]*entry(nil), m.entries[len(m.entries)-maxEntries:]...)
	}
	m.refresh()
}

func (m *Model) sys(s string)    { m.add(&entry{kind: kindSys, text: sanitize(s)}) }
func (m *Model) errMsg(s string) { m.add(&entry{kind: kindErr, text: sanitize(s)}) }

func (m *Model) find(idx int) *entry {
	for i := len(m.entries) - 1; i >= 0; i-- {
		if e := m.entries[i]; e.kind == kindChat && e.idx == idx {
			return e
		}
	}
	return nil
}

// target resolves "/cmd [n]": an explicit index, or the latest message from
// someone else (falling back to your own latest).
func (m *Model) target(arg string) (*entry, error) {
	if arg != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(arg, "#"))
		if err != nil {
			return nil, fmt.Errorf("%q is not a message number", arg)
		}
		if e := m.find(n); e != nil {
			return e, nil
		}
		return nil, fmt.Errorf("no message #%d", n)
	}
	var mine *entry
	for i := len(m.entries) - 1; i >= 0; i-- {
		e := m.entries[i]
		if e.kind != kindChat {
			continue
		}
		if !e.mine {
			return e, nil
		}
		if mine == nil {
			mine = e
		}
	}
	if mine != nil {
		return mine, nil
	}
	return nil, fmt.Errorf("no messages yet")
}

// payload is what /copy and /save use: the file, else the code blocks, else the text.
func payload(e *entry, all bool) string {
	if e.msg.File != "" || all {
		return e.msg.Text
	}
	if blocks := codeBlocks(e.msg.Text); len(blocks) > 0 {
		return strings.Join(blocks, "\n\n")
	}
	return e.msg.Text
}

// ---- layout ----

func (m *Model) showSidebar() bool { return m.w >= 90 }

func (m *Model) inputRows() int {
	return min(max(m.ta.LineCount(), 1), maxInputRows)
}

func (m *Model) layout() {
	if m.w == 0 {
		return
	}
	rows := m.inputRows()
	m.ta.SetWidth(m.w)
	m.ta.SetHeight(rows)
	vpW := m.w
	if m.showSidebar() {
		vpW = m.w - sidebarWidth - 1
	}
	vpH := max(m.h-1-1-rows-1, 1) // header, input border, input, footer
	if !m.ready {
		m.vp = viewport.New(vpW, vpH)
		m.vp.KeyMap = viewport.KeyMap{
			PageDown:     key.NewBinding(key.WithKeys("pgdown")),
			PageUp:       key.NewBinding(key.WithKeys("pgup")),
			HalfPageUp:   key.NewBinding(key.WithKeys("shift+up")),
			HalfPageDown: key.NewBinding(key.WithKeys("shift+down")),
		}
		m.ready = true
		m.refresh()
		return
	}
	if m.vp.Width != vpW || m.vp.Height != vpH {
		atBottom := m.vp.AtBottom() // measure before the size changes
		m.vp.Width, m.vp.Height = vpW, vpH
		m.render(atBottom)
	}
}

func (m *Model) refresh() {
	if m.ready {
		m.render(m.vp.AtBottom())
	}
}

func (m *Model) render(atBottom bool) {
	parts := make([]string, len(m.entries))
	for i, e := range m.entries {
		parts[i] = e.render(m.vp.Width)
	}
	m.vp.SetContent(strings.Join(parts, "\n"))
	if atBottom {
		m.vp.GotoBottom()
	}
}

// ---- update ----

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.layout()
		return m, nil

	case p2p.Event:
		m.handleEvent(msg)
		return m, nil

	case Notice:
		m.add(&entry{kind: kindNotice, text: sanitize(string(msg))})
		return m, nil

	case usageTick:
		m.usage = m.sampler.Sample()
		return m, tickUsage()

	case aloneTick:
		if len(m.peers) == 0 {
			m.aloneHint()
		}
		return m, nil

	case sendTick:
		if m.pendingEnter && msg.seq == m.keySeq {
			m.pendingEnter = false
			text := m.ta.Value()
			m.remember(text)
			m.ta.Reset()
			m.layout()
			return m, m.submit(text)
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
	return m, cmd
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.keySeq++
	if m.pendingEnter {
		// a key right after Enter means we're inside a paste
		m.pendingEnter = false
		m.ta.InsertString("\n")
	}

	switch {
	case msg.Paste:
		m.ta.InsertString(normalizeNewlines(string(msg.Runes)))
		m.layout()
		return m, nil
	case msg.Type == tea.KeyCtrlC:
		m.quitting = true
		return m, tea.Quit
	case msg.Type == tea.KeyEnter && !msg.Alt:
		if strings.TrimSpace(m.ta.Value()) == "" {
			return m, nil
		}
		m.pendingEnter = true
		seq := m.keySeq
		return m, tea.Tick(enterDelay, func(time.Time) tea.Msg { return sendTick{seq} })
	case msg.Type == tea.KeyCtrlV:
		s, err := readClipboard()
		if err != nil {
			m.errMsg("clipboard: " + err.Error())
		} else {
			m.ta.InsertString(normalizeNewlines(s))
			m.layout()
		}
		return m, nil
	case msg.Type == tea.KeyEsc:
		m.ta.Reset()
		m.histPos = len(m.history)
		m.layout()
		return m, nil
	case msg.Type == tea.KeyUp && !msg.Alt && m.historyKey(true):
		m.recall(m.histPos - 1)
		return m, nil
	case msg.Type == tea.KeyDown && !msg.Alt && m.historyKey(false):
		m.recall(m.histPos + 1)
		return m, nil
	case key.Matches(msg, m.vp.KeyMap.PageUp, m.vp.KeyMap.PageDown, m.vp.KeyMap.HalfPageUp, m.vp.KeyMap.HalfPageDown):
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	}

	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
	m.layout()
	return m, cmd
}

// ---- input history ----

func (m *Model) remember(text string) {
	text = strings.TrimRight(text, " \n")
	if strings.TrimSpace(text) != "" && (len(m.history) == 0 || m.history[len(m.history)-1] != text) {
		m.history = append(m.history, text)
		if len(m.history) > maxHistory {
			m.history = append([]string(nil), m.history[len(m.history)-maxHistory:]...)
		}
	}
	m.histPos = len(m.history)
	m.draft = ""
}

// historyKey reports whether ↑ (or ↓) should move through history rather
// than move the cursor: when there is somewhere to go and either the input
// still holds an unedited history entry or the cursor is already on the
// first (last) row, as in a shell.
func (m *Model) historyKey(up bool) bool {
	if m.histPos > len(m.history) {
		m.histPos = len(m.history)
	}
	if up && m.histPos == 0 || !up && m.histPos >= len(m.history) {
		return false
	}
	if m.histPos < len(m.history) && m.ta.Value() == m.history[m.histPos] {
		return true
	}
	li := m.ta.LineInfo()
	if up {
		return m.ta.Line() == 0 && li.RowOffset == 0
	}
	return m.ta.Line() == m.ta.LineCount()-1 && li.RowOffset == li.Height-1
}

func (m *Model) recall(pos int) {
	if m.histPos == len(m.history) {
		m.draft = m.ta.Value()
	}
	m.histPos = pos
	if pos >= len(m.history) {
		m.ta.SetValue(m.draft)
	} else {
		m.ta.SetValue(m.history[pos])
	}
	m.layout()
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func (m *Model) handleEvent(ev p2p.Event) {
	switch ev.Kind {
	case p2p.EvJoin:
		m.peers = m.node.Peers()
		m.sys(fmt.Sprintf("%s joined (%s)", ev.Peer.Nick, ev.Peer.Addr))
	case p2p.EvLeave:
		m.peers = m.node.Peers()
		m.sys(ev.Peer.Nick + " left")
	case p2p.EvNick:
		m.peers = m.node.Peers()
		m.sys(fmt.Sprintf("%s is now %s", ev.OldNick, ev.Peer.Nick))
	case p2p.EvMessage:
		msg := ev.Msg
		msg.Text = sanitize(msg.Text)
		m.add(&entry{kind: kindChat, msg: msg})
	case p2p.EvInfo:
		m.sys(ev.Text)
	case p2p.EvError:
		m.errMsg(ev.Text)
	}
}

func (m *Model) send(text, file string) {
	msg, err := m.node.Send(text, file)
	if err != nil {
		m.errMsg(err.Error())
		return
	}
	msg.Text = sanitize(msg.Text)
	m.add(&entry{kind: kindChat, msg: msg, mine: true})
	m.vp.GotoBottom()
}

func (m *Model) submit(raw string) tea.Cmd {
	text := strings.TrimRight(raw, " \n")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if !strings.HasPrefix(text, "/") || strings.HasPrefix(text, "//") {
		m.send(strings.TrimPrefix(text, "/"), "")
		return nil
	}
	line, _, _ := strings.Cut(text, "\n")
	cmd, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
	rest = strings.TrimSpace(rest)
	args := strings.Fields(rest)
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}

	switch strings.ToLower(cmd) {
	case "/help", "/h", "/?":
		m.help()
	case "/quit", "/exit", "/q":
		m.quitting = true
		return tea.Quit
	case "/nick":
		if rest == "" {
			m.errMsg("usage: /nick <name>")
			return nil
		}
		m.sys("you are now " + m.node.SetNick(rest))
	case "/peers", "/who":
		if len(m.peers) == 0 {
			m.sys("nobody else here yet")
		}
		for _, p := range m.peers {
			m.sys(fmt.Sprintf("%s  %s", p.Nick, p.Addr))
		}
	case "/connect":
		if rest == "" {
			m.errMsg("usage: /connect <ip>[:port]")
			return nil
		}
		m.sys("connecting to " + rest + " …")
		m.node.Connect(rest)
	case "/send", "/file":
		m.sendFile(rest)
	case "/copy", "/c":
		e, err := m.target(arg(0))
		if err != nil {
			m.errMsg(err.Error())
			return nil
		}
		m.sys(fmt.Sprintf("#%d %s", e.idx, copyToClipboard(payload(e, arg(1) == "all"))))
	case "/save":
		m.save(arg(0), strings.TrimSpace(strings.TrimPrefix(rest, arg(0))))
	case "/expand", "/x":
		e, err := m.target(arg(0))
		if err != nil {
			m.errMsg(err.Error())
			return nil
		}
		e.expanded = !e.expanded
		e.cache = ""
		m.refresh()
	case "/stats", "/usage":
		m.stats()
	case "/clear":
		m.entries = nil
		m.refresh()
	default:
		m.errMsg("unknown command " + cmd + " (try /help; start with // to send a literal /)")
	}
	return nil
}

func (m *Model) sendFile(path string) {
	path = strings.Trim(path, `"'`)
	if path == "" {
		m.errMsg("usage: /send <path>")
		return
	}
	if strings.HasPrefix(path, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[1:])
		}
	}
	st, err := os.Stat(path)
	if err != nil {
		m.errMsg(err.Error())
		return
	}
	if st.IsDir() {
		m.errMsg(path + " is a directory")
		return
	}
	if st.Size() > p2p.MaxTextBytes {
		m.errMsg(fmt.Sprintf("file is %s; max is %s", humanSize(int(st.Size())), humanSize(p2p.MaxTextBytes)))
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		m.errMsg(err.Error())
		return
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		m.errMsg("only text files can be shared")
		return
	}
	m.send(string(data), filepath.Base(path))
}

func (m *Model) save(idxArg, path string) {
	e, err := m.target(idxArg)
	if err != nil {
		m.errMsg(err.Error() + " (usage: /save [n] [path])")
		return
	}
	path = strings.Trim(path, `"'`)
	if path == "" {
		path = e.msg.File
		if path == "" {
			path = fmt.Sprintf("lanchat-%d.txt", e.idx)
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if os.IsExist(err) {
			m.errMsg(path + " already exists; pass a different path: /save " + strconv.Itoa(e.idx) + " <path>")
		} else {
			m.errMsg(err.Error())
		}
		return
	}
	content := payload(e, false)
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	_, err = f.WriteString(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		m.errMsg(err.Error())
		return
	}
	abs, _ := filepath.Abs(path)
	m.sys(fmt.Sprintf("saved #%d to %s", e.idx, abs))
}

func (m *Model) stats() {
	u := m.usage
	sent, recv := m.node.Traffic()
	m.sys(fmt.Sprintf("usage: cpu %.1f%% (%s total) · memory %s · network sent %s, received %s · %d goroutines · up %s",
		u.CPU, u.CPUTime.Round(time.Millisecond), humanSize(int(u.Mem)), humanSize(int(sent)), humanSize(int(recv)),
		u.Goroutines, u.Uptime.Round(time.Second)))
}

// usageLines is the compact resource summary shown in the sidebar.
func (m *Model) usageLines() []string {
	sent, recv := m.node.Traffic()
	row := func(k, v string) string { return dimStyle.Render(fmt.Sprintf("%-5s", k)) + v }
	return []string{
		accent.Render("Usage"),
		row("cpu", fmt.Sprintf("%.1f%%", m.usage.CPU)),
		row("mem", humanSize(int(m.usage.Mem))),
		row("sent", humanSize(int(sent))),
		row("recv", humanSize(int(recv))),
	}
}

func (m *Model) aloneHint() {
	m.sys("Nobody found yet. If others have lanchat open on this network:")
	m.sys("• Everyone needs the same room: check the room shown at the top matches (public, or the same private #tag).")
	switch runtime.GOOS {
	case "windows":
		m.sys("• Windows Firewall blocks lanchat on networks marked Public. Set this Wi-Fi to Private (Settings > Network > Wi-Fi > Private network), or in an admin terminal run:")
		exe, err := os.Executable()
		if err != nil {
			exe = "lanchat.exe"
		}
		m.sys(fmt.Sprintf(`  netsh advfirewall firewall add rule name=lanchat dir=in action=allow profile=any program="%s"`, exe))
	case "darwin":
		m.sys("• If the macOS firewall is on, allow lanchat in System Settings > Network > Firewall > Options.")
	default:
		m.sys(fmt.Sprintf("• If a firewall is on, allow port %d (ufw: sudo ufw allow %d; firewalld: sudo firewall-cmd --add-port=%d/tcp --add-port=%d/udp).",
			p2p.DefaultPort, p2p.DefaultPort, p2p.DefaultPort, p2p.DefaultPort))
	}
	m.sys("• Guest, campus and some hotspot Wi-Fi isolate devices from each other; a phone hotspot usually works.")
	m.sys("• Or ask someone for their address (shown at startup) and type /connect <ip:port>.")
}

func (m *Model) help() {
	for _, l := range []string{
		"enter send · ctrl+j / alt+enter newline · ctrl+v paste from clipboard · esc clear input",
		"↑/↓ bring back earlier messages to edit or resend",
		"pgup/pgdn or shift+↑/↓ scroll · ctrl+c quit",
		"Wrap code in ``` fences (```go …```) for syntax highlighting.",
		"/send <file>        share a text file (≤1 MB)",
		"/copy [n] [all]     copy message n (default: latest from others); code blocks only unless 'all'",
		"/save [n] [path]    write message n / shared file to disk",
		"/expand [n]         show/hide all of a long code block",
		"/nick <name>        change your name",
		"/peers              list connected people",
		"/stats              show CPU, memory and network usage",
		"/connect <ip:port>  connect manually if auto-discovery is blocked",
		"/clear · /quit      clear screen · exit",
		"Messages are numbered #n; select text with the mouse to copy it too.",
	} {
		m.sys(l)
	}
}

// ---- view ----

func (m *Model) View() string {
	if m.quitting {
		return ""
	}
	if !m.ready {
		return "starting…"
	}
	online := fmt.Sprintf("%d online", len(m.peers))
	if !m.showSidebar() { // no room for the usage panel: summarize in the header
		online += fmt.Sprintf(" │ cpu %.1f%% mem %s", m.usage.CPU, humanSize(int(m.usage.Mem)))
	}
	header := fmt.Sprintf(" %s │ room: %s │ you: %s │ %s ",
		accent.Render("lanchat"), m.roomDesc, nickStyle(m.node.Nick()).Render(m.node.Nick()), online)
	header = headerStyle.Width(m.w).Render(ansi.Truncate(header, m.w, "…"))

	body := m.vp.View()
	if m.showSidebar() {
		body = lipgloss.JoinHorizontal(lipgloss.Top, body, m.sidebar())
	}

	sep := dimStyle.Render(strings.Repeat("─", m.w))
	footer := dimStyle.Render(ansi.Truncate(" enter send · ctrl+j newline · pgup/pgdn scroll · /help · ctrl+c quit", m.w, "…"))
	return lipgloss.JoinVertical(lipgloss.Left, header, body, sep, m.ta.View(), footer)
}

func (m *Model) sidebar() string {
	inner := sidebarWidth - 1
	lines := []string{accent.Render("People"), nickStyle(m.node.Nick()).Render(ansi.Truncate(m.node.Nick(), inner-6, "…")) + dimStyle.Render(" (you)")}
	for _, p := range m.peers {
		lines = append(lines, nickStyle(p.Nick).Render(ansi.Truncate(p.Nick, inner, "…")))
	}
	// Usage sits at the bottom of the sidebar when there's room for it.
	var bottom []string
	if u := m.usageLines(); m.vp.Height >= len(u)+4 {
		bottom = u
	}
	room := m.vp.Height - len(bottom)
	if len(bottom) > 0 {
		room-- // blank line above the usage panel
	}
	if len(lines) > room {
		lines = append(lines[:room-1], dimStyle.Render(fmt.Sprintf("+%d more", len(lines)-room+1)))
	}
	if len(bottom) > 0 {
		for len(lines) < room+1 {
			lines = append(lines, "")
		}
		lines = append(lines, bottom...)
	}
	return lipgloss.NewStyle().
		Width(inner).Height(m.vp.Height).
		Border(lipgloss.NormalBorder(), false, false, false, true).
		BorderForeground(lipgloss.Color("238")).
		PaddingLeft(1).
		Render(strings.Join(lines, "\n"))
}
