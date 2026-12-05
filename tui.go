package main

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
)

// tui is the room in the terminal: a pane for the workspace and one per project, like a
// group's General and its topics. The room's goroutines change what it holds; the screen
// (tuiModel) redraws from it.
type tui struct {
	cfg   *Config
	state *State
	loops *Loops
	stop  context.CancelFunc // ends agentroom: quitting the screen is quitting the process
	user  string             // the transcript's name for whoever sits at the terminal
	ctx   context.Context
	in    func(context.Context, Inbound)
	dirty chan struct{} // something changed; the screen redraws

	mu      sync.Mutex
	msgs    []*tuiMsg
	byID    map[int]*tuiMsg
	nextID  int
	working map[string]time.Time // agent -> since when it works
	busy    map[string]int       // agent -> turns in flight
	status  string               // a tap's answer, shown for a while
	until   time.Time
}

// tuiMsg is one message in a pane.
type tuiMsg struct {
	id      int
	pane    string // project, "" for the workspace
	from    string // agent, "@user" or "agentroom"
	tag     string // "[project] " when it sits outside its project's pane
	text    string
	md      bool
	buttons [][]Button
	file    string // a page File wrote, to open
	at      time.Time
}

func newTUI(cfg *Config, state *State, stop context.CancelFunc) *tui {
	user := os.Getenv("USER")
	if user == "" {
		user = "you"
	}
	t := &tui{cfg: cfg, state: state, loops: NewLoops(cfg), stop: stop, user: "@" + user, ctx: context.Background(),
		dirty: make(chan struct{}, 1), byID: map[int]*tuiMsg{}, working: map[string]time.Time{}, busy: map[string]int{}}
	for _, e := range state.Transcript() {
		if e.Project != "" {
			t.add(&tuiMsg{pane: e.Project, from: e.Author, text: e.Text, md: !strings.HasPrefix(e.Author, "@"), at: e.At})
		}
	}
	return t
}

// Run shows the screen until the person quits or ctx ends. Quitting stops agentroom.
func (t *tui) Run(ctx context.Context, in func(context.Context, Inbound)) {
	t.ctx, t.in = ctx, in
	p := tea.NewProgram(newTUIModel(t), tea.WithAltScreen(), tea.WithContext(ctx))
	if _, err := p.Run(); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "agentroom:", err)
	}
	t.stop()
	fmt.Fprintln(os.Stderr, "agentroom: stopping; waiting for agent turns to end")
}

func (t *tui) notify() {
	select {
	case t.dirty <- struct{}{}:
	default:
	}
}

// add files m and returns its ID.
func (t *tui) add(m *tuiMsg) int {
	t.mu.Lock()
	t.nextID++
	m.id = t.nextID
	if m.at.IsZero() {
		m.at = time.Now()
	}
	t.msgs = append(t.msgs, m)
	t.byID[m.id] = m
	t.mu.Unlock()
	t.notify()
	return m.id
}

// message is p as a pane's message: next to the message it replies to, else in its project's
// pane, tagged with its project when outside that pane.
func (t *tui) message(p Post) *tuiMsg {
	pane := p.Project
	t.mu.Lock()
	if q := t.byID[p.ReplyTo]; q != nil {
		pane = q.pane
	}
	t.mu.Unlock()
	m := &tuiMsg{pane: pane, from: p.As, text: strings.TrimSpace(p.Text), md: p.Markdown, buttons: p.Buttons}
	if m.from == "" {
		m.from = "agentroom"
	}
	if p.Project != "" && pane != p.Project {
		m.tag = "[" + p.Project + "] "
	}
	return m
}

func (t *tui) Post(ctx context.Context, p Post) (int, error) { return t.add(t.message(p)), nil }

// File writes page under the workspace's .agentroom/view/ and posts p with its path.
func (t *tui) File(ctx context.Context, p Post, name string, page []byte) (int, error) {
	dir := filepath.Join(t.cfg.WorkspaceRoot, ".agentroom", "view")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, page, 0o644); err != nil {
		return 0, err
	}
	m := t.message(p)
	m.file = path
	return t.add(m), nil
}

func (t *tui) Typing(ctx context.Context, agent string, near int) func() {
	t.mu.Lock()
	if t.busy[agent] == 0 {
		t.working[agent] = time.Now()
	}
	t.busy[agent]++
	t.mu.Unlock()
	t.notify()
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			if t.busy[agent]--; t.busy[agent] == 0 {
				delete(t.working, agent)
			}
			t.mu.Unlock()
			t.notify()
		})
	}
}

// Place is the project of the pane msg is in, "" for a DM's or a group's. A project's pane is
// its project already; none is linked.
func (t *tui) Place(msg int) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if m := t.byID[msg]; m != nil && parseChat(m.pane).Kind == ProjectChat {
		return m.pane, false
	}
	return "", false
}

// Move moves pane from's messages to pane to, or drops them when to is "".
func (t *tui) Move(from, to string) {
	t.mu.Lock()
	kept := t.msgs[:0]
	for _, m := range t.msgs {
		switch {
		case m.pane != from:
		case to == "":
			delete(t.byID, m.id)
			continue
		default:
			m.pane = to
		}
		kept = append(kept, m)
	}
	t.msgs = kept
	t.mu.Unlock()
	t.notify()
}

func (t *tui) Bind(int, string) {}

func (t *tui) Menu(ctx context.Context, replyTo int) {
	var keys []string
	for i, c := range menuCommands() {
		keys = append(keys, fmt.Sprintf("F%d %s", i+1, c[0]))
	}
	t.Post(ctx, Post{Text: "⌨️ The commands are on F-keys: " + strings.Join(keys, " · ") +
		". Alt+1…9 taps a button, Tab picks which message's.", ReplyTo: replyTo})
}

// menuCommands are the bottom-keyboard keys, in order: label, command.
func menuCommands() [][2]string {
	var out [][2]string
	for _, row := range menuKeys {
		out = append(out, row...)
	}
	return out
}

// say sends text as typed by the person in pane.
func (t *tui) say(pane, text string) {
	id := t.add(&tuiMsg{pane: pane, from: t.user, text: text})
	go t.in(t.ctx, Inbound{Msg: id, From: t.user, Text: text, Chat: parseChat(pane)})
}

// tap taps button n (from 1, across rows) of message id.
func (t *tui) tap(id, n int) {
	t.mu.Lock()
	m := t.byID[id]
	var flat []Button
	if m != nil {
		for _, row := range m.buttons {
			flat = append(flat, row...)
		}
	}
	t.mu.Unlock()
	if n < 1 || n > len(flat) {
		return
	}
	go t.in(t.ctx, Inbound{Msg: id, From: t.user, Tap: flat[n-1].Data,
		Answer: t.answer, Clear: func() { t.clear(id) }})
}

func (t *tui) answer(text string) {
	if text == "" {
		return
	}
	t.mu.Lock()
	t.status, t.until = text, time.Now().Add(6*time.Second)
	t.mu.Unlock()
	t.notify()
}

func (t *tui) clear(id int) {
	t.mu.Lock()
	if m := t.byID[id]; m != nil {
		m.buttons = nil
	}
	t.mu.Unlock()
	t.notify()
}

// snapshot is what the screen needs, copied out under the lock.
type tuiSnapshot struct {
	msgs    []tuiMsg
	working map[string]time.Time
	status  string
}

func (t *tui) snapshot() tuiSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := tuiSnapshot{msgs: make([]tuiMsg, len(t.msgs)), working: map[string]time.Time{}}
	for i, m := range t.msgs {
		s.msgs[i] = *m
	}
	for a, since := range t.working {
		s.working[a] = since
	}
	if time.Now().Before(t.until) {
		s.status = t.status
	}
	return s
}

// The screen.

const (
	sidebarWidth = 24
	paneKeep     = 500 // a pane draws its newest this many messages, as the transcript keeps 500 lines
)

type (
	tuiDirty struct{}
	tuiTick  struct{}
)

type tuiModel struct {
	t        *tui
	panes    []string // "" (the workspace), then the projects
	pane     string
	focus    int // the message whose buttons Alt+N taps; 0 = the pane's newest with buttons
	seen     map[string]int
	view     viewport.Model
	input    textinput.Model
	w, h     int
	snap     tuiSnapshot
	cache    map[int]*tuiBlock // message ID -> how it's drawn, at width cacheW
	cacheW   int
	shown    string // the viewport's content
	renderer *glamour.TermRenderer
}

func newTUIModel(t *tui) *tuiModel {
	in := textinput.New()
	in.Placeholder = "Message, /command or @agent …"
	in.Prompt = "› "
	in.Focus()
	m := &tuiModel{t: t, seen: map[string]int{}, view: viewport.New(80, 20), input: in, cache: map[int]*tuiBlock{}}
	m.pane = t.state.ActiveProject()
	m.refresh()
	return m
}

func (m *tuiModel) Init() tea.Cmd { return tea.Batch(m.waitDirty(), tick(), textinput.Blink) }

func (m *tuiModel) waitDirty() tea.Cmd {
	return func() tea.Msg { <-m.t.dirty; return tuiDirty{} }
}

func tick() tea.Cmd { return tea.Tick(time.Second, func(time.Time) tea.Msg { return tuiTick{} }) }

func (m *tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.layout()
		m.refresh()
		return m, nil
	case tuiDirty:
		m.refresh()
		return m, m.waitDirty()
	case tuiTick:
		m.refresh()
		return m, tick()
	case tea.KeyMsg:
		if cmd, done := m.key(msg); done {
			return m, cmd
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

// key handles the keys that aren't typing. done is false for a key the input line takes.
func (m *tuiModel) key(k tea.KeyMsg) (tea.Cmd, bool) {
	s := k.String()
	switch s {
	case "ctrl+c":
		m.t.stop()
		return tea.Quit, true
	case "enter":
		if text := strings.TrimSpace(m.input.Value()); text != "" {
			m.input.Reset()
			m.t.say(m.pane, text)
		}
		return nil, true
	case "ctrl+n", "ctrl+down":
		m.switchPane(1)
		return nil, true
	case "ctrl+p", "ctrl+up":
		m.switchPane(-1)
		return nil, true
	case "pgup":
		m.view.PageUp()
		return nil, true
	case "pgdown":
		m.view.PageDown()
		return nil, true
	case "tab":
		m.moveFocus(-1)
		return nil, true
	case "shift+tab":
		m.moveFocus(1)
		return nil, true
	case "ctrl+o":
		m.openFile()
		return nil, true
	}
	if len(s) == 5 && strings.HasPrefix(s, "alt+") && s[4] >= '1' && s[4] <= '9' {
		if id := m.focused(); id != 0 {
			m.t.tap(id, int(s[4]-'0'))
		}
		return nil, true
	}
	if len(s) >= 2 && s[0] == 'f' {
		var n int
		if _, err := fmt.Sscanf(s, "f%d", &n); err == nil && n >= 1 && n <= len(menuCommands()) {
			m.t.say(m.pane, menuCommands()[n-1][1])
			return nil, true
		}
	}
	return nil, false
}

func (m *tuiModel) switchPane(d int) {
	i := 0
	for j, p := range m.panes {
		if p == m.pane {
			i = j
		}
	}
	m.pane = m.panes[(i+d+len(m.panes))%len(m.panes)]
	m.focus = 0
	m.refresh()
	m.view.GotoBottom()
}

// withButtons are the IDs of the pane's messages that have buttons, oldest first.
func (m *tuiModel) withButtons() []int {
	var ids []int
	for _, msg := range m.snap.msgs {
		if msg.pane == m.pane && len(msg.buttons) > 0 {
			ids = append(ids, msg.id)
		}
	}
	return ids
}

func (m *tuiModel) focused() int {
	ids := m.withButtons()
	for _, id := range ids {
		if id == m.focus {
			return id
		}
	}
	if len(ids) == 0 {
		return 0
	}
	return ids[len(ids)-1]
}

// moveFocus moves the buttons' focus d messages: -1 to an older one, 1 to a newer one.
func (m *tuiModel) moveFocus(d int) {
	ids := m.withButtons()
	if len(ids) == 0 {
		return
	}
	cur := len(ids) - 1
	for i, id := range ids {
		if id == m.focused() {
			cur = i
		}
	}
	cur = max(0, min(len(ids)-1, cur+d))
	m.focus = ids[cur]
	if cur == len(ids)-1 {
		m.focus = 0 // back at the newest: follow new ones again
	}
	m.refresh()
}

func (m *tuiModel) openFile() {
	file := ""
	for _, msg := range m.snap.msgs {
		if msg.pane == m.pane && msg.file != "" {
			file = msg.file
		}
	}
	if file == "" {
		m.t.answer("No file in this pane yet.")
		return
	}
	for _, opener := range []string{"xdg-open", "open"} {
		if path, err := exec.LookPath(opener); err == nil {
			if err := exec.Command(path, file).Start(); err == nil {
				m.t.answer("Opened " + file)
				return
			}
		}
	}
	m.t.answer("The file is at " + file)
}

func (m *tuiModel) layout() {
	m.view.Width = max(20, m.w-sidebarWidth-1)
	m.view.Height = max(3, m.h-4) // header, status, input, key bar
	m.input.Width = m.view.Width - 3
}

// refresh rereads the room's state and redraws the pane's messages.
func (m *tuiModel) refresh() {
	m.snap = m.t.snapshot()
	m.panes = append([]string{""}, m.t.cfg.Projects()...)
	known := false
	for _, p := range m.panes {
		known = known || p == m.pane
	}
	if !known {
		m.pane = ""
	}
	m.seen[m.pane] = m.count(m.pane)
	if c := m.content(); c != m.shown {
		atBottom := m.view.AtBottom()
		m.shown = c
		m.view.SetContent(c)
		if atBottom {
			m.view.GotoBottom()
		}
	}
}

func (m *tuiModel) count(pane string) int {
	n := 0
	for _, msg := range m.snap.msgs {
		if msg.pane == pane {
			n++
		}
	}
	return n
}

var (
	dim      = lipgloss.NewStyle().Faint(true)
	bold     = lipgloss.NewStyle().Bold(true)
	selected = lipgloss.NewStyle().Reverse(true)
	palette  = []string{"39", "170", "214", "42", "203", "141", "45"}
)

// colorOf gives each author a steady colour; people are plain.
func colorOf(name string) lipgloss.Style {
	if strings.HasPrefix(name, "@") {
		return bold
	}
	h := fnv.New32a()
	h.Write([]byte(name))
	return bold.Foreground(lipgloss.Color(palette[int(h.Sum32())%len(palette)]))
}

func (m *tuiModel) content() string {
	w := m.view.Width
	if w != m.cacheW {
		m.cache, m.cacheW, m.renderer = map[int]*tuiBlock{}, w, nil
	}
	focus := m.focused()
	var shown []tuiMsg
	for _, msg := range m.snap.msgs {
		if msg.pane == m.pane {
			shown = append(shown, msg)
		}
	}
	var b strings.Builder
	if hidden := len(shown) - paneKeep; hidden > 0 {
		shown = shown[hidden:]
		b.WriteString(dim.Render(fmt.Sprintf("… %d older messages aren't shown", hidden)) + "\n\n")
	}
	for _, msg := range shown {
		c := m.cache[msg.id]
		if c == nil {
			c = &tuiBlock{body: m.body(msg, w)}
			m.cache[msg.id] = c
		}
		if f := msg.id == focus; c.full == "" || c.focused != f || c.buttons != len(msg.buttons) {
			c.full, c.focused, c.buttons = drawMsg(msg, c.body, f), f, len(msg.buttons)
		}
		b.WriteString(c.full)
	}
	if b.Len() == 0 {
		return dim.Render("Nothing here yet. Type a message, /projects, or press F4.")
	}
	return b.String()
}

// tuiBlock is a message as drawn. Its body is drawn once; the rest again when its focus
// or its buttons change.
type tuiBlock struct {
	body, full string
	focused    bool
	buttons    int
}

func drawMsg(msg tuiMsg, body string, focused bool) string {
	s := colorOf(msg.from).Render(msg.from) + " " + dim.Render(msg.at.Format("15:04")) + "\n" + body + "\n"
	if msg.file != "" {
		s += dim.Render("📎 "+msg.file+"  (Ctrl+O opens the newest)") + "\n"
	}
	if len(msg.buttons) > 0 {
		s += buttonLine(msg.buttons, focused) + "\n"
	}
	return s + "\n"
}

func (m *tuiModel) body(msg tuiMsg, w int) string {
	if msg.md {
		if m.renderer == nil {
			style, none := styles.DarkStyleConfig, uint(0)
			style.Document.Margin = &none // the pane has its own; a tag must sit next to the text
			m.renderer, _ = glamour.NewTermRenderer(glamour.WithStyles(style), glamour.WithWordWrap(w))
		}
		if m.renderer != nil {
			if out, err := m.renderer.Render(msg.text); err == nil {
				return msg.tag + strings.Trim(out, "\n")
			}
		}
	}
	return lipgloss.NewStyle().Width(w).Render(msg.tag + msg.text)
}

// buttonLine draws a message's buttons; the focused message's carry the numbers Alt+N taps.
func buttonLine(kb [][]Button, focused bool) string {
	var parts []string
	n := 0
	for _, row := range kb {
		for _, b := range row {
			n++
			if focused {
				parts = append(parts, selected.Render(fmt.Sprintf("[%d %s]", n, b.Label)))
			} else {
				parts = append(parts, dim.Render("["+b.Label+"]"))
			}
		}
	}
	return strings.Join(parts, " ")
}

func (m *tuiModel) View() string {
	return lipgloss.JoinHorizontal(lipgloss.Top, m.sidebar(), " ", m.main())
}

func (m *tuiModel) sidebar() string {
	active := m.t.state.ActiveProject()
	var lines []string
	for _, p := range m.panes {
		name, mark := p, "  "
		if p == "" {
			name = "workspace"
		}
		if p != "" && p == active {
			mark = "▶ "
		}
		if p != "" && m.t.loops.Running(p) {
			name += " 🍜"
		}
		if p != m.pane && m.count(p) > m.seen[p] {
			name += " ●"
		}
		line := lipgloss.NewStyle().Width(sidebarWidth).MaxWidth(sidebarWidth).Render(mark + name)
		if p == m.pane {
			line = selected.Render(line)
		}
		lines = append(lines, line)
	}
	return lipgloss.NewStyle().Width(sidebarWidth).Height(max(1, m.h)).Render(strings.Join(lines, "\n"))
}

func (m *tuiModel) main() string {
	title := "workspace"
	if m.pane != "" {
		title = m.pane
	}
	header := bold.Render(title) + dim.Render("  · active project: "+orNone(m.t.state.ActiveProject()))
	status := m.snap.status
	if status == "" && len(m.snap.working) > 0 {
		var w []string
		for a, since := range m.snap.working {
			d := time.Since(since).Round(time.Second)
			w = append(w, fmt.Sprintf("%s is working… %d:%02d", a, int(d.Minutes()), int(d.Seconds())%60))
		}
		sort.Strings(w)
		status = strings.Join(w, " · ")
	}
	var keys []string
	for i, c := range menuCommands() {
		_, label, _ := strings.Cut(c[0], " ")
		keys = append(keys, fmt.Sprintf("F%d %s", i+1, label))
	}
	bar := dim.Render("^N/^P pane · Alt+1-9 tap · Tab buttons · ^O file · ^C quit · " + strings.Join(keys, " · "))
	fit := lipgloss.NewStyle().MaxWidth(m.view.Width)
	return lipgloss.JoinVertical(lipgloss.Left, fit.Render(header), m.view.View(), fit.Render(dim.Render(status)),
		fit.Render(m.input.View()), fit.Render(bar))
}
