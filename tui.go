package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	binding "github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// tui is the room in the terminal: a pane per room, which is a DM with an agent, a group, or a
// project's room like a Telegram topic. The room's goroutines change what it holds; the screen
// (tuiModel) redraws from it.
type tui struct {
	cfg   *Config
	state *State
	loops *Loops
	stop  context.CancelFunc // ends agentroom
	ln    net.Listener       // where screens attach
	user  string             // the transcript's name for whoever sits at the terminal
	ctx   context.Context
	in    func(context.Context, Inbound)
	ins   sync.WaitGroup // calls of in still running: Run waits for them, so every agent turn
	// they start is counted before the room waits for its turns
	dirty chan struct{} // something changed; the screen redraws

	mu     sync.Mutex
	msgs   []*tuiMsg
	byID   map[int]*tuiMsg
	nextID int
	turns  map[*tuiTurn]bool // agent turns in flight
	open   string            // the pane on screen; a post that names none lands here
	seen   map[string]int    // pane -> its messages from others when it was last on screen
	panel  *tuiPanel         // what a command shows beside the rooms; nil while there's none
	status string            // a tap's answer or a notice, shown until `until`
	until  time.Time
}

// tuiPanel is a command's answer beside the rooms, until another replaces it or x closes it. Its
// message is in no pane, but it's filed under its ID in the room it was asked in, so its buttons
// tap there and their answers land there. cmd, run there, shows it again. A panel of a room's
// own has that room, and closes when another room opens.
type tuiPanel struct {
	title, cmd, room string
	msg              *tuiMsg
}

// tuiStep is a list the panel showed, and the entry picked in it.
type tuiStep struct {
	cmd, pane string
	at        int
}

// tuiTurn is an agent's turn in flight, and the pane it answers in ("" for none).
type tuiTurn struct {
	agent, pane string
	since       time.Time
}

// tuiMsg is one message in a pane.
type tuiMsg struct {
	id      int
	pane    string // its room (Chat.Key)
	from    string // agent, "@user" or "agentroom"
	tag     string // "[project] " when it sits outside its project's pane
	text    string
	list    []Button // what a panel lists to pick from (Post.List)
	md      bool
	buttons [][]Button
	parts   []PanelPart // Post.Parts; each stretch's buttons are drawn under it, not in the footer
	tapped  bool        // the person tapped one of its buttons
	file    string      // a page File wrote, to open
	quote   string      // "who: first line" of the message it replies to, "" for none
	at      time.Time
}

func newTUI(cfg *Config, state *State, stop context.CancelFunc, ln net.Listener) *tui {
	user := os.Getenv("USER")
	if user == "" {
		user = "you"
	}
	t := &tui{cfg: cfg, state: state, loops: NewLoops(cfg), stop: stop, ln: ln, user: "@" + user, ctx: context.Background(),
		dirty: make(chan struct{}, 1), byID: map[int]*tuiMsg{}, turns: map[*tuiTurn]bool{}, open: state.ActiveProject()}
	for _, e := range state.Transcript() {
		if e.Project != "" {
			quote, text := splitReply(e.Text)
			t.add(&tuiMsg{pane: e.Project, from: e.Author, text: text, quote: quote, md: !isPerson(e.Author), at: e.At})
		}
	}
	t.seen = t.counts() // the transcript was there before; only what comes now is new
	return t
}

// rooms are the sidebar's sections, top to bottom: a DM per agent, the groups, the projects.
func (t *tui) rooms() [3][]string {
	var dms, groups []string
	for _, name := range slices.Sorted(maps.Keys(t.cfg.Agents)) {
		dms = append(dms, Chat{DMChat, name}.Key())
	}
	for _, g := range t.state.GroupNames() {
		groups = append(groups, Chat{GroupChat, g}.Key())
	}
	return [3][]string{dms, groups, t.cfg.Projects()}
}

// counts is how many messages each pane holds from others than the person here. The caller
// holds mu.
func (t *tui) counts() map[string]int {
	n := map[string]int{}
	for _, m := range t.msgs {
		if m.from != t.user {
			n[m.pane]++
		}
	}
	return n
}

// Run serves the room to the screens that attach at ln until ctx ends, then waits for the
// agent turns they started.
func (t *tui) Run(ctx context.Context, in func(context.Context, Inbound)) {
	t.ctx, t.in = ctx, in
	t.serve(ctx, t.ln)
	t.stop()
}

// osc52 writes to w the sequence that asks a terminal to put text on the system clipboard:
// OSC 52, which is ESC ] 52 ; c ; the text in base64, then BEL. A terminal without OSC 52
// ignores it, so the copy fails only when w can't be written.
func osc52(w io.Writer, text string) error {
	_, err := io.WriteString(w, "\x1b]52;c;"+base64.StdEncoding.EncodeToString([]byte(text))+"\a")
	return err
}

// osc9 writes the sequence that asks a terminal to show text as a desktop notification.
// OSC 9, which is ESC ] 9 ; the text, then BEL. WezTerm and Windows Terminal show it.
// A terminal without it ignores the sequence, so this fails only when w can't be written.
func osc9(w io.Writer, text string) error {
	text = strings.Map(func(r rune) rune {
		if r < ' ' || r == '\x7f' {
			return -1
		}
		return r
	}, text)
	if text == "" {
		return nil
	}
	_, err := io.WriteString(w, "\x1b]9;"+text+"\a")
	return err
}

func (t *tui) notify() {
	select {
	case t.dirty <- struct{}{}:
	default:
	}
}

// oneCell drops U+FE0F, the selector that asks for an emoji's colour form. "▶️" and "⚠️" are
// one-cell symbols with it: lipgloss counts them two cells wide, and terminals that draw them in
// one cell (VS Code's, older Windows Terminal) shift every border after them. Without it they are
// one cell everywhere. Emoji that are wide on their own ("📂", "🧹") don't carry it.
var oneCell = strings.NewReplacer("\uFE0F", "")

// add files m and returns its ID.
func (t *tui) add(m *tuiMsg) int {
	tidy(m)
	t.mu.Lock()
	id := t.number(m)
	t.msgs = append(t.msgs, m)
	t.mu.Unlock()
	t.notify()
	return id
}

// tidy takes U+FE0F out of m's text and its buttons' labels (see oneCell). The room's own rows
// stay as they are.
func tidy(m *tuiMsg) {
	m.text = oneCell.Replace(m.text)
	m.buttons = tidyRows(m.buttons)
	for i, part := range m.parts {
		part.Text = oneCell.Replace(part.Text)
		part.Buttons = tidyRow(part.Buttons)
		m.parts[i] = part
	}
}

// tidyRows is kb with U+FE0F taken out of each label.
func tidyRows(kb [][]Button) [][]Button {
	out := make([][]Button, len(kb))
	for r, row := range kb {
		out[r] = tidyRow(row)
	}
	return out
}

// tidyRow is row with U+FE0F taken out of each label.
func tidyRow(row []Button) []Button {
	out := make([]Button, len(row))
	for i, b := range row {
		out[i] = Button{Label: oneCell.Replace(b.Label), Data: b.Data}
	}
	return out
}

// file gives m an ID without showing it, so the room can still ask where it was written.
func (t *tui) file(m *tuiMsg) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.number(m)
}

// number gives m the next ID. mu is held.
func (t *tui) number(m *tuiMsg) int {
	t.nextID++
	m.id = t.nextID
	if m.at.IsZero() {
		m.at = time.Now()
	}
	t.byID[m.id] = m
	return m.id
}

// message is p as a pane's message: next to the message it replies to, else in its room, else
// in the open pane. Outside its room's pane it is tagged with the room.
func (t *tui) message(p Post) *tuiMsg {
	pane := p.Project
	t.mu.Lock()
	if q := t.byID[p.ReplyTo]; q != nil {
		pane = q.pane
	}
	if pane == "" {
		pane = t.open
	}
	t.mu.Unlock()
	m := &tuiMsg{pane: pane, from: p.As, text: strings.TrimSpace(p.Text), md: p.Markdown, buttons: p.Buttons, parts: p.Parts, list: p.List}
	if m.from == "" {
		m.from = "agentroom"
	}
	if p.Project != "" && pane != p.Project {
		m.tag = "[" + p.Project + "] "
	}
	return m
}

func (t *tui) Post(ctx context.Context, p Post) (int, error) { return t.add(t.message(p)), nil }

// Show shows v in the panel, in place of what it showed. A view of a room's own that comes once
// the person has left that room isn't shown.
func (t *tui) Show(ctx context.Context, v view) (int, error) {
	m := t.message(v.Post)
	tidy(m)
	t.mu.Lock()
	id := t.number(m)
	p := &tuiPanel{title: oneCell.Replace(v.title), cmd: v.cmd, msg: m}
	if v.own {
		p.room = m.pane
	}
	if p.room == "" || p.room == t.open {
		t.panel = p
	}
	t.mu.Unlock()
	t.notify()
	return id, nil
}

// closePanel closes the panel.
func (t *tui) closePanel() {
	t.mu.Lock()
	t.panel = nil
	t.mu.Unlock()
	t.notify()
}

// remove deletes message id from its room, and marks its transcript entry deleted, so it isn't
// shown again or told to an agent. A message from others that was seen stays counted as seen.
func (t *tui) remove(id int) {
	t.mu.Lock()
	m := t.byID[id]
	i := slices.Index(t.msgs, m)
	if m == nil || i < 0 {
		t.mu.Unlock()
		return
	}
	if m.from != t.user {
		before := 0
		for _, o := range t.msgs[:i] {
			if o.pane == m.pane && o.from != t.user {
				before++
			}
		}
		if before < t.seen[m.pane] {
			t.seen[m.pane]--
		}
	}
	same := oneCell.Replace(strings.TrimSpace(m.text))
	later := 0
	for _, o := range t.msgs[i+1:] {
		if o.pane == m.pane && o.from == m.from && oneCell.Replace(strings.TrimSpace(o.text)) == same {
			later++
		}
	}
	t.msgs = slices.Delete(t.msgs, i, i+1)
	delete(t.byID, id)
	t.mu.Unlock()
	t.state.Delete(m.pane, m.from, func(text string) bool {
		_, rest := splitReply(text)
		return oneCell.Replace(strings.TrimSpace(rest)) == same
	}, later)
	t.notify()
}

// setOpen opens pane. A panel of another room's own closes. mu is held.
func (t *tui) setOpen(pane string) {
	t.open = pane
	if t.panel != nil && t.panel.room != "" && t.panel.room != pane {
		t.panel = nil
	}
}

// Notice shows p's text in the status line, its lines joined into one: 6 seconds for a change
// made, 10 for an error, a usage line or a refusal, which take longer to act on.
func (t *tui) Notice(ctx context.Context, p Post) {
	text := strings.ReplaceAll(strings.TrimSpace(p.Text), "\n", " · ")
	d := 10 * time.Second
	if r, _ := utf8.DecodeRuneInString(text); unicode.Is(unicode.So, r) && r != '❌' {
		d = 6 * time.Second
	}
	t.tell(text, d)
}

// Open shows room.
func (t *tui) Open(room string) {
	t.show(room)
	t.notify()
}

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
	turn := &tuiTurn{agent: agent, since: time.Now()}
	t.mu.Lock()
	if m := t.byID[near]; m != nil {
		turn.pane = m.pane
	}
	t.turns[turn] = true
	t.mu.Unlock()
	t.notify()
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			delete(t.turns, turn)
			t.mu.Unlock()
			t.notify()
		})
	}
}

// Place is the project of the room msg is in. A project's room is its project, and can't be
// linked to another. A DM or a group works in the project /use linked it to, "" for the workspace.
func (t *tui) Place(msg int) (string, bool) {
	pane := t.paneOf(msg)
	if parseChat(pane).Kind == ProjectChat {
		return pane, false
	}
	return t.state.RoomProject(pane), true
}

// project is the project pane works in: a project's room its own, a DM or a group the one /use
// picked for it, "" for the workspace.
func (t *tui) project(pane string) string {
	if parseChat(pane).Kind == ProjectChat {
		return pane
	}
	return t.state.RoomProject(pane)
}

// Bind makes the DM or the group msg is in work in project, "" for the workspace.
func (t *tui) Bind(msg int, project string) {
	if pane := t.paneOf(msg); parseChat(pane).Kind != ProjectChat {
		t.state.SetRoomProject(pane, project)
	}
}

// paneOf is the room message msg is in, "" for an unknown message.
func (t *tui) paneOf(msg int) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if m := t.byID[msg]; m != nil {
		return m.pane
	}
	return ""
}

// Move moves pane from's messages, and how many were seen, to pane to, which opens if from
// was open. With to "", it drops them, and the next room down opens in place of from, else the
// one above.
func (t *tui) Move(from, to string) { t.move(from, to, nil) }

// move does Move's work. sync runs after the room list is read and before the open room
// changes, still under mu. A snapshot then sees the list and the open room from the same
// moment: a rename cannot leave the new room open beside the old list. The list is read
// first so a delete still has from in it when it picks the room that opens instead.
func (t *tui) move(from, to string, sync func()) {
	t.mu.Lock()
	rooms := t.rooms()
	all := slices.Concat(rooms[:]...)
	if sync != nil {
		sync()
	}
	if p := t.panel; p != nil && p.room == from && to != "" {
		p.room, p.msg.pane = to, to
	}
	if t.open == from {
		open := to
		if i := slices.Index(all, from); to == "" && i+1 < len(all) {
			open = all[i+1]
		} else if to == "" && i > 0 {
			open = all[i-1]
		}
		t.setOpen(open)
	}
	if to != "" {
		t.seen[to] = t.seen[from]
	}
	delete(t.seen, from)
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

// tuiMenu are a room's keys for the /menu commands: key, its name in the key bar, and the
// command it sends.
var tuiMenu = []struct {
	key        rune
	label, cmd string
}{
	{'t', "todos", "/todos"}, {'p', "plans", "/plans"}, {'b', "noodle", "/noodle"},
	{'a', "projects", "/projects"}, {'w', "where", "/where"}, {'c', "PRDs", "/prd"},
	{'r', "routines", "/routines"},
}

func (t *tui) Menu(ctx context.Context, replyTo int) {
	var keys []string
	for _, k := range tuiMenu {
		keys = append(keys, fmt.Sprintf("%c %s", k.key, k.cmd))
	}
	t.Show(ctx, view{title: "keys", cmd: "/menu", Post: Post{Text: "⌨️ Keys in the room list:\n" +
		"↑ ↓ or j k   move between rooms\n" +
		"Enter        go into the room\n" +
		"f            find a room\n" +
		"n            new group · e rename it · d delete it\n" +
		"r            refresh · ? these keys · q close\n\n" +
		"Keys in a room:\n" +
		"Enter        write · Esc comes back\n" +
		"f            find text in this room\n" +
		"Tab          choose a button: ← → pick · Enter taps\n" +
		"             ↑ ↓ another message · Esc back\n" +
		"o            open the newest file\n" +
		"i            invite agents, in a group\n" +
		"m            list the members, in a group\n" +
		"↑ ↓ or j k   scroll\n" +
		"s            stop the agent that is working. y does it\n" +
		strings.Join(keys[:3], " · ") + "\n" + strings.Join(keys[3:], " · ") + "\n" +
		"Esc          back to the room list · ? these keys · q close\n\n" +
		"The mouse: click a room to open it, a button to tap it, and\n" +
		"x close to close the panel. Under each message, ↩ replies to\n" +
		"it, 📋 copies it and ✕ deletes it, once you say y.\n" +
		"Drag over text to select it, and y copies it. Right-click a\n" +
		"message to copy all of it.\n\n" +
		"The panel, where t, p, a, w, c, r, m and ? show what they list.\n" +
		"The same key again closes it.\n" +
		"x            close it, from the room list or a room\n" +
		"↑ ↓ or j k   scroll it, while it has the keys\n" +
		"Tab          choose its buttons; close it for the room's\n" +
		"Shift+tab    give the keys to the room, or back to the panel\n" +
		"In a list (t, p): ↑ ↓ choose, Enter opens, Esc back\n\n" +
		"b asks y/n before it starts or stops Noodle.\n" +
		"While you write, @ suggests agents.",
		ReplyTo: replyTo}})
}

// say sends text as typed by the person in pane.
func (t *tui) say(pane, text string) { t.sayTo(pane, text, 0) }

// sayTo sends text as typed by the person in pane, as a reply to message to, which the agent
// who wrote it answers; 0 replies to nothing. A command whose answers don't show in the chat
// isn't conversation, so it isn't shown either.
func (t *tui) sayTo(pane, text string, to int) {
	m := &tuiMsg{pane: pane, from: t.user, text: text}
	var quote *Quote
	t.mu.Lock()
	if q := t.byID[to]; q != nil {
		quote = &Quote{From: q.from, Text: q.text}
		if _, ok := t.cfg.Agents[q.from]; ok {
			quote.Agent = q.from
		}
		m.quote = q.from + ": " + firstLine(q.text)
	}
	t.mu.Unlock()
	id := 0
	if kindOf(text) == inChat {
		id = t.add(m)
	} else {
		id = t.file(m)
	}
	t.ins.Go(func() { t.in(t.ctx, Inbound{Msg: id, From: t.user, Text: text, Chat: parseChat(pane), Quote: quote}) })
}

// splitReply takes a transcript entry apart as the room wrote it for a reply,
// `(replying to who: "text") rest`: the quote a bubble starts with, "who: text's first line",
// and the rest. An entry that isn't a reply is all rest.
func splitReply(entry string) (quote, rest string) {
	head, ok := strings.CutPrefix(entry, "(replying to ")
	who, after, found := strings.Cut(head, ": ")
	if !ok || !found {
		return "", entry
	}
	q, err := strconv.QuotedPrefix(after)
	text, err2 := strconv.Unquote(q)
	rest, ok = strings.CutPrefix(after[len(q):], ") ")
	if err != nil || err2 != nil || !ok {
		return "", entry
	}
	return who + ": " + firstLine(text), rest
}

// firstLine is text's first line that isn't blank.
func firstLine(text string) string {
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// tap taps the button with data on message id. A tap on the panel's buttons shows the panel
// again once it's done, unless its answer took the panel's place.
func (t *tui) tap(id int, data string) {
	t.mu.Lock()
	m, p := t.byID[id], t.panel
	if m != nil {
		m.tapped = true
	}
	t.mu.Unlock()
	if m == nil {
		return
	}
	t.ins.Go(func() {
		t.in(t.ctx, Inbound{Msg: id, From: t.user, Tap: data, Chat: parseChat(t.paneOf(id)),
			Answer: t.answer, Clear: func() { t.clear(id) }})
		if p != nil && p.msg == m {
			t.again(p)
		}
	})
}

// again runs panel p's command, which shows it as things stand, if it's still the panel.
func (t *tui) again(p *tuiPanel) {
	t.mu.Lock()
	same, cmd, id, pane := t.panel == p, p.cmd, p.msg.id, p.msg.pane
	t.mu.Unlock()
	if same {
		t.in(t.ctx, Inbound{Msg: id, From: t.user, Text: cmd, Chat: parseChat(pane)})
	}
}

// answer shows a tap's answer, or a key's, in the status line.
func (t *tui) answer(text string) { t.tell(text, 6*time.Second) }

// tell shows text in the status line for d.
func (t *tui) tell(text string, d time.Duration) {
	if text == "" {
		return
	}
	t.mu.Lock()
	t.status, t.until = oneCell.Replace(text), time.Now().Add(d)
	t.mu.Unlock()
	t.notify()
}

// hush clears the status line when the keys it spoke of stop applying.
func (t *tui) hush() {
	t.mu.Lock()
	t.status = ""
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
	working map[string]time.Time // agent -> since when it works
	busy    map[string]bool      // pane -> a turn answers in it
	typing  map[string]string    // pane -> the agent working there longest, the one s stops
	counts  map[string]int       // pane -> its messages from others
	seen    map[string]int       // pane -> as many of them as were on screen
	last    map[string]int       // pane -> its newest message's index in msgs
	open    string
	status  string
	panel   tuiMsg    // the panel's answer; its id is 0 while there's no panel
	title   string    // the panel's
	cmd     string    // the command that shows the panel again
	until   time.Time // when status goes

	user        string              // the transcript's name for the person at the screen
	rooms       [3][]string         // the room list's sections: DMs, groups, projects
	members     map[string][]string // group -> its members
	roomProject map[string]string   // DM or group -> the project /use linked it to
	active      string              // the project agentroom last worked in
}

// project is the project pane works in: a project's room its own, a DM or a group the one /use
// picked for it, "" for the workspace.
func (s tuiSnapshot) project(pane string) string {
	if parseChat(pane).Kind == ProjectChat {
		return pane
	}
	return s.roomProject[pane]
}

func (t *tui) snapshot() tuiSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	// The list and t.open are read under the same lock move holds across both changes.
	rooms := t.rooms()
	s := tuiSnapshot{user: t.user, rooms: rooms, members: map[string][]string{}, roomProject: map[string]string{},
		active: t.state.ActiveProject()}
	for _, pane := range slices.Concat(rooms[0], rooms[1]) {
		s.roomProject[pane] = t.state.RoomProject(pane)
	}
	for _, g := range t.state.GroupNames() {
		s.members[g], _ = t.state.Members(g)
	}
	s.msgs, s.working, s.busy = make([]tuiMsg, len(t.msgs)), map[string]time.Time{}, map[string]bool{}
	s.typing = map[string]string{}
	typingSince := map[string]time.Time{}
	s.counts, s.seen, s.last, s.open = t.counts(), maps.Clone(t.seen), map[string]int{}, t.open
	for i, m := range t.msgs {
		s.msgs[i] = *m
		s.last[m.pane] = i
	}
	for turn := range t.turns {
		if since, ok := s.working[turn.agent]; !ok || turn.since.Before(since) {
			s.working[turn.agent] = turn.since
		}
		s.busy[turn.pane] = true
		if since, ok := typingSince[turn.pane]; !ok || turn.since.Before(since) {
			typingSince[turn.pane] = turn.since
			s.typing[turn.pane] = turn.agent
		}
	}
	if time.Now().Before(t.until) {
		s.status, s.until = t.status, t.until
	}
	if t.panel != nil {
		s.panel, s.title, s.cmd = *t.panel.msg, t.panel.title, t.panel.cmd
	}
	return s
}

// show opens pane.
func (t *tui) show(pane string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.setOpen(pane)
}

// look records that pane is on screen with n messages from others.
func (t *tui) look(pane string, n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seen[pane] = n
}

// The screen.

const (
	sidebarWidth = 30  // the room list's boxes, borders included, from wideFrom columns
	narrowList   = 20  // the room list on a narrower screen: glyphs and short names
	wideFrom     = 110 // how wide a screen gives the room list its full width
	paneKeep     = 500 // a pane draws its newest this many messages, as the transcript keeps 500 lines
)

// listW is how wide the room list is: narrower on a narrow screen, so the room keeps its space.
func (m *tuiModel) listW() int {
	if m.w < wideFrom {
		return narrowList
	}
	return sidebarWidth
}

type (
	tuiDirty struct{}
	tuiTick  struct{}
)

// tuiMode is what keys do: act on the room list's rooms, act in the open room, write on the
// input line, or pick a button.
type tuiMode int

const (
	navigating tuiMode = iota
	inRoom
	typing
	choosing
)

// placeholders are what the empty input line says in each mode.
var placeholders = [...]string{
	navigating: "Enter to go into the room, ? for keys",
	inRoom:     "Enter to write here, ? for keys",
	typing:     "Message, /command or @agent …",
	choosing:   "Space writes a message. Enter taps, Esc goes back",
}

// tuiButton is a message's button: the message's ID and the button's index across its rows.
type tuiButton struct{ msg, i int }

// tuiConfirm is a question the status line asks before a key acts: y does do, and any other key
// cancels it. yes says what y does, in the key bar. The zero value asks nothing.
type tuiConfirm struct {
	question, yes string
	do            func()
}

// tuiPoint is a cell of the open room's messages: a line of what the room draws, and a column
// of the room's box, inside its border and the space after it.
type tuiPoint struct{ line, col int }

// tuiSel is text selected with the mouse in the open room, from anchor, where the drag started,
// to cursor, where the pointer went. As in a terminal, it takes in the cells from the earlier
// point to the later one, both included, and the whole lines between them. The zero value
// selects nothing.
type tuiSel struct {
	anchor, cursor tuiPoint
	on             bool
}

// cols are the columns of line that the selection takes in, from `from` to just before `to`,
// in lines w wide; from == to for none.
func (s tuiSel) cols(line, w int) (from, to int) {
	first, last := s.anchor, s.cursor
	if last.line < first.line || last.line == first.line && last.col < first.col {
		first, last = last, first
	}
	if !s.on || line < first.line || line > last.line {
		return 0, 0
	}
	from, to = 0, w
	if line == first.line {
		from = first.col
	}
	if line == last.line {
		to = last.col + 1
	}
	return from, to
}

// tuiPrompt is a command the input line finishes. Its label stands before the line, where
// Backspace can't reach it, and Enter sends cmd, a space and the line. From word agents on, the
// words name agents: the @ list offers them as a word starts, with or without an @, leaving out
// group's members and the agents the line names. The zero value is plain writing.
type tuiPrompt struct {
	label, cmd, hint string
	agents           int    // the first word that names agents; -1 for none
	group            string // a group whose members the list leaves out
}

// findKind is a find the input line is in, or the hit list that find opened.
// findNone is plain writing and every other prompt.
type findKind int

const (
	findNone findKind = iota
	findRooms
	findText
	findHits
)

// findPanelID is the hit list's panel. It is not a message the room filed, so it is never 0,
// which is an empty panel, and never an id the room hands out.
const findPanelID = -1

// roomFilter is the room list's find. An empty query is the full list and has no mark.
// mark is the room Enter opens. The open room stays where it is until then.
type roomFilter struct {
	query, mark string
}

// textHit is one message the open room's find matched. id is that message.
// label is its author and a short slice around the match.
type textHit struct {
	id    int
	label string
}

// tuiModel is the screen. It starts in the room list, where single keys act on its rooms. Enter
// goes into the open room, where single keys act in it: Enter moves to the input line and Tab to
// the room's buttons. Esc goes back one step.
type tuiModel struct {
	core      tuiCore
	cfg       *Config
	loops     *Loops
	copy      func(text string) error   // puts text on the clipboard, through the screen's terminal
	ping      func(text string) error   // asks the terminal for a desktop notification
	focused   bool                      // the terminal has the keyboard; a reply here stays quiet
	announced int                       // the newest message already considered for a ping
	pingReady bool                      // the screen has opened, so what was already there stays quiet
	pinged    map[string]time.Time      // pane -> when it last pinged
	edit      func(path string) tea.Cmd // opens a file in the person's editor, the screen set aside meanwhile
	mode      tuiMode
	sections  [3][]string    // the sidebar's rooms: DMs, groups, projects
	pane      string         // the open room
	button    tuiButton      // the highlighted button while choosing
	reply     int            // the message the input line replies to, 0 for none
	newID     int            // the open room's first message that was unread when it opened
	drawn     []string       // the screen as last drawn, a line a row
	roomAt    []string       // the room each of the room list's rows shows, "" for none
	spans     map[int][2]int // message ID -> its first line in the pane and its buttons' line
	confirm   tuiConfirm     // a question the status line asks, until the next key answers it
	down      *tea.MouseMsg  // the left button's press while it's held, nil while it's up
	sel       tuiSel         // the text the mouse selected in the open room
	pick      int            // the highlighted agent in the @ list
	hushed    string         // the line when Esc closed the @ list; it opens again once the line changes
	prompt    tuiPrompt      // the command the input line finishes, while typing
	filter    roomFilter     // the room list's find, while finding a room
	finding   findKind       // which find is underway, if one is
	hits      []textHit      // the open room's matches, newest first, while their list is open
	hitPanel  tuiMsg         // that list, drawn as a panel the room did not file
	back      tuiMode        // where Esc goes from the input line
	view      viewport.Model
	side      viewport.Model // the panel's answer
	sideOf    [4]int         // the panel answer side holds: its id, its width, the entry chosen (-1 for none), how its buttons look
	sideTitle string         // the title of the panel side holds
	over      int            // the panel's height over the room's box on a narrow terminal; 0 beside it or with none
	sideAt    []int          // the line in side of each entry the panel lists to pick from
	shownID   int            // the panel the screen last showed, and its command
	shownCmd  string
	trail     []tuiStep // the lists the panel came from by picking, the last on top; Esc goes back to it
	drill     bool      // the next panel takes the keys, its entry at drillAt chosen: one picked or gone back to
	drillAt   int
	roomKeys  bool           // the open room has the scroll keys and its shortcuts while a panel is also open
	came      *tuiStep       // the panel whose button was tapped, its button chosen, until another panel shows
	input     textarea.Model // focused while typing
	w, h      int
	snap      tuiSnapshot
	cache     map[int]*tuiBlock // message ID -> how it's drawn, at width cacheW
	cacheW    int
	shown     string                        // the viewport's content
	renderers map[int]*glamour.TermRenderer // by width: the room's and the panel's
}

func newTUIModel(core tuiCore, cfg *Config) *tuiModel {
	m := &tuiModel{core: core, cfg: cfg, loops: NewLoops(cfg), copy: func(text string) error { return osc52(os.Stdout, text) },
		ping: func(text string) error { return osc9(os.Stdout, text) }, focused: true,
		edit: editFile, view: viewport.New(80, 20), side: viewport.New(0, 0), input: newInput(),
		cache: map[int]*tuiBlock{}, renderers: map[int]*glamour.TermRenderer{}}
	m.refresh()
	return m
}

// newInput is the input line: as many lines as the message has, a new one with ctrl+j or
// alt+enter. Terminals send shift+enter and ctrl+enter as a plain Enter, which sends.
func newInput() textarea.Model {
	in := textarea.New()
	in.ShowLineNumbers, in.MaxHeight, in.CharLimit = false, 0, 0
	in.FocusedStyle.CursorLine, in.BlurredStyle.CursorLine = lipgloss.NewStyle(), lipgloss.NewStyle()
	in.KeyMap.InsertNewline = binding.NewBinding(binding.WithKeys("ctrl+j", "alt+enter"))
	in.SetHeight(1)
	return in
}

func (m *tuiModel) Init() tea.Cmd { return tea.Batch(m.waitDirty(), tick(false)) }

func (m *tuiModel) waitDirty() tea.Cmd {
	ch := m.core.changed()
	return func() tea.Msg { <-ch; return tuiDirty{} }
}

// tick redraws in a second, or sooner while an agent works, so its dots move.
func tick(working bool) tea.Cmd {
	d := time.Second
	if working {
		d = 400 * time.Millisecond
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return tuiTick{} })
}

func (m *tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.refresh()
		return m, nil
	case tuiDirty:
		m.refresh()
		return m, m.waitDirty()
	case tuiTick:
		m.refresh()
		return m, tick(len(m.snap.working) > 0)
	case tea.FocusMsg:
		m.focused = true
		return m, nil
	case tea.BlurMsg:
		m.focused = false
		return m, nil
	case tea.KeyMsg:
		if cmd, done := m.key(msg); done {
			return m, cmd
		}
	case tea.MouseMsg:
		return m, m.mouse(msg)
	case tuiEdited:
		if msg.err != nil {
			m.core.notice("❌ Couldn't open " + filepath.Base(msg.path) + ": " + msg.err.Error())
		}
		m.refresh()
		// Handing the terminal to the editor turned the mouse off, and Bubble Tea doesn't turn
		// it back on, so a click would go to the terminal's own selection instead of here.
		return m, tea.EnableMouseCellMotion
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.finding == findRooms {
		m.syncRoomFilter()
	}
	return m, cmd
}

// key handles a key in any mode. done is false for a key the input line takes.
func (m *tuiModel) key(k tea.KeyMsg) (tea.Cmd, bool) {
	s := k.String()
	switch s {
	case "ctrl+c":
		return m.quit(), true
	case "pgup":
		m.scroller().PageUp()
		return nil, true
	case "pgdown":
		m.scroller().PageDown()
		return nil, true
	}
	if m.confirm.do != nil { // a question in the status line takes the key, even while writing
		return m.act(s), true
	}
	if m.mode != typing && k.Type == tea.KeyRunes { // keys typed fast come as one
		var cmds []tea.Cmd
		for i, r := range k.Runes {
			if m.mode == typing { // the rest is written
				var cmd tea.Cmd
				m.input, cmd = m.input.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: k.Runes[i:]})
				if m.finding == findRooms {
					m.syncRoomFilter()
				}
				return tea.Batch(append(cmds, cmd)...), true
			}
			cmds = append(cmds, m.act(string(r)))
		}
		return tea.Batch(cmds...), true
	}
	if m.mode != typing {
		return m.act(s), true
	}
	if cmd, done := m.findKey(s); done {
		return cmd, true
	}
	if at, handles, _ := m.mention(); len(handles) > 0 {
		switch s {
		case "enter":
			m.complete(at, handles[min(m.pick, len(handles)-1)])
			return nil, true
		case "tab", "down", "shift+tab", "up":
			step, n := map[string]int{"tab": 1, "down": 1, "shift+tab": -1, "up": -1}[s], len(handles)
			m.pick = (min(m.pick, n-1) + step + n) % n // past either end it goes round
			return nil, true
		case "esc":
			if m.prompt.cmd == "" {
				m.hushed = m.input.Value()
				return nil, true
			}
		}
	}
	m.pick = 0
	text := strings.TrimSpace(m.input.Value())
	switch {
	case s == "esc" && m.reply != 0:
		m.reply = 0
	case s == "esc":
		m.stopWriting()
	case s == "enter" && m.prompt.cmd != "":
		if text != "" {
			m.came = nil
			m.say(m.pane, m.prompt.cmd+" "+text)
		}
		m.stopWriting()
	case s == "enter" && text != "":
		m.input.Reset()
		m.hushed, m.came = "", nil
		m.core.sayTo(m.pane, text, m.reply)
		m.reply = 0
		m.stopWriting()
	case s != "enter":
		return nil, false
	}
	return nil, true
}

// mouse scrolls with the wheel. The left button let go where it went down clicks there, as
// click says; dragged over the open room's messages, it selects text for y to copy, and a new
// press lets the selection go. While the input line finishes a command, the left button does
// nothing. A right-click on a message copies it as it was sent, Markdown and all.
func (m *tuiModel) mouse(e tea.MouseMsg) tea.Cmd {
	switch {
	case e.Button == tea.MouseButtonWheelUp:
		m.scroller().ScrollUp(3)
	case e.Button == tea.MouseButtonWheelDown:
		m.scroller().ScrollDown(3)
	case e.Action == tea.MouseActionPress && e.Button == tea.MouseButtonRight:
		m.confirm = tuiConfirm{}
		if msg, ok := m.byID(m.msgAt(e.X, e.Y)); ok {
			m.copyText(msg.text, msg.from+"'s message")
		}
	case m.prompt.cmd != "": // the left button does nothing
	case e.Action == tea.MouseActionPress && e.Button == tea.MouseButtonLeft:
		m.confirm, m.sel, m.down = tuiConfirm{}, tuiSel{}, &e
	case e.Action == tea.MouseActionMotion && m.down != nil:
		m.drag(e.X, e.Y)
	case e.Action == tea.MouseActionRelease && m.down != nil:
		at := m.down
		m.down = nil
		if !m.sel.on && e.X == at.X && e.Y == at.Y {
			return m.click(e.X, e.Y)
		}
	}
	return nil
}

// drag selects the open room's text from the cell the left button went down on to the one
// drawn at column x and row y, once the pointer leaves the first. Past the room's top or bottom
// edge it scrolls the room a line. A drag that starts while writing leaves the input line as Esc
// does, keeping what was written, so y copies rather than being typed.
func (m *tuiModel) drag(x, y int) {
	anchor, ok := m.pointAt(m.down.X, m.down.Y)
	if !ok || !m.sel.on && x == m.down.X && y == m.down.Y {
		return
	}
	if !m.sel.on {
		if m.mode == typing {
			m.stopWriting()
		}
		m.mode, m.sel = inRoom, tuiSel{anchor: anchor, on: true}
	}
	switch row := y - m.roomTop(); {
	case row < 0:
		m.view.ScrollUp(1)
	case row >= m.view.Height:
		m.view.ScrollDown(1)
	}
	m.sel.cursor, _ = m.pointAt(x, y)
}

// copyText puts text on the clipboard and says in the status line that it copied what.
func (m *tuiModel) copyText(text, what string) {
	if err := m.copy(text); err != nil {
		m.core.notice("❌ Couldn't copy " + what + ": " + err.Error())
		return
	}
	m.core.answer("📋 Copied " + what)
}

// copySel copies the selected text, as selText has it, and lets the selection go. With nothing
// selected it says how to select.
func (m *tuiModel) copySel() {
	text := m.selText()
	if text == "" {
		m.core.answer("Drag over text to select it, then y. Right-click copies a whole message.")
		return
	}
	m.sel = tuiSel{}
	what := "1 line"
	if n := strings.Count(text, "\n") + 1; n > 1 {
		what = fmt.Sprintf("%d lines", n)
	}
	m.copyText(text, what)
}

// frame are the runes of a bubble's border.
const frame = "│╭╮╰╯─"

// selText is the selected text as the room draws it, without colour: each line cut at the
// selection's columns, without a bubble's border at either end, the space beside it, or
// trailing spaces. A row of code loses its bar, and a row after "↪" joins the line above. Of a bubble's top border only the sender and time stay. Its bottom border,
// the "new" rule and blank lines at either end are left out; a blank line inside a bubble
// stays.
func (m *tuiModel) selText() string {
	var out []string
	rule := ansi.Strip(newRule(m.view.Width))
	for i, l := range strings.Split(m.shown, "\n") {
		from, to := m.sel.cols(i, m.view.Width)
		if from == to || ansi.Strip(l) == rule {
			continue
		}
		if strings.Contains(ansi.Strip(l), "╰") { // a bottom border, with its actions
			continue
		}
		cut := ansi.Strip(ansi.Cut(l, from, to))
		text := strings.TrimRight(cut, " ")
		if t := strings.TrimLeft(text, " "); strings.IndexAny(t, frame) == 0 {
			text = strings.TrimPrefix(strings.TrimLeft(t, frame), " ")
		}
		if t := strings.TrimRight(text, frame); t != text {
			text = strings.TrimRight(t, " ")
		}
		if t, ok := strings.CutPrefix(text, "▎"); ok { // a row of code, after its bar
			text = strings.TrimPrefix(t, " ")
			if t, ok := strings.CutPrefix(text, "↪"); ok && len(out) > 0 { // the rest of the line above
				out[len(out)-1] += t
				continue
			}
		}
		if text != "" || !strings.ContainsAny(cut, "╭╮╰╯─") { // a top or bottom border
			out = append(out, text)
		}
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

// reverse draws line's cells from column from to just before column to reversed, without their
// colours, as a terminal draws its selection. A wide character that from cuts through is
// reversed whole, and one that to cuts through is left as it is, so the line keeps its width.
func reverse(line string, from, to int) string {
	head, mid := ansi.Truncate(line, from, ""), ansi.Cut(line, from, to)
	tail := ansi.TruncateLeft(line, lipgloss.Width(head)+lipgloss.Width(mid), "")
	return head + selected.Render(ansi.Strip(mid)) + tail
}

// click acts on what's drawn at column x and row y: it opens a room in the room list, taps a
// button, closes the panel at its "x close", or does what a message's ↩ (reply), 📋 (copy) or
// ✕ (delete) says. A click elsewhere on a message does nothing, so selecting its text doesn't
// reply.
func (m *tuiModel) click(x, y int) tea.Cmd {
	if x < m.listW() {
		if y < len(m.roomAt) && m.roomAt[y] != "" {
			if m.mode == typing {
				m.stopWriting()
			}
			m.core.show(m.roomAt[y])
			m.refresh()
			m.mode = inRoom
			m.core.hush()
		}
		return nil
	}
	if y >= len(m.drawn) {
		return nil
	}
	line := ansi.Strip(m.drawn[y])
	if p := m.snap.panel; p.id != 0 {
		left, bottom := m.w-m.panelWidth(), len(m.drawn)-1
		if m.over > 0 {
			left, bottom = m.listW(), 1+m.over
		}
		if x >= left && y < bottom {
			if y == 1 && cellAt(line, "x close", left, x) {
				m.core.closePanel()
				m.refresh()
			} else if i := slices.Index(m.sideAt, m.side.YOffset+y-2); i >= 0 && y-2 < m.side.Height {
				if m.mode == typing {
					m.stopWriting()
				}
				m.roomKeys = false
				m.mode, m.button = choosing, tuiButton{p.id, i}
				return m.press(m.button)
			} else if i := buttonAt(line, slices.Concat(panelButtonRows(p)...), left, x); i >= 0 {
				m.roomKeys = false
				return m.press(tuiButton{p.id, picks(p) + i})
			}
			m.focusPanel()
			return nil
		}
	}
	if _, in := m.pointAt(x, y); in {
		m.focusRoom()
	}
	id := m.msgAt(x, y)
	if id == 0 {
		return nil
	}
	msg, _ := m.byID(id)
	span, at := m.spans[id], m.view.YOffset+y-m.roomTop()
	if len(msg.buttons) > 0 && at == span[1] {
		if i := buttonAt(line, m.buttons(id), m.listW(), x); i >= 0 {
			return m.press(tuiButton{id, i})
		}
		return nil
	}
	if bottom := span[1] - min(1, len(msg.buttons)); at != bottom {
		return nil
	}
	switch {
	case cellAt(line, replyIcon, m.listW(), x):
		m.reply = id
		if m.mode != typing {
			return m.write("")
		}
	case cellAt(line, copyIcon, m.listW(), x):
		m.copyText(msg.text, msg.from+"'s message")
	case cellAt(line, deleteIcon, m.listW(), x):
		m.confirm = tuiConfirm{"Delete " + msg.from + "'s message? y/n", "delete", func() {
			if m.reply == id {
				m.reply = 0
			}
			m.core.remove(id)
		}}
	}
	return nil
}

// buttonAt is the index of the button among buttons drawn at column x of line, from column
// from on; -1 for none.
func buttonAt(line string, buttons []Button, from, x int) int {
	for i, b := range buttons {
		if cellAt(line, "["+b.Label+"]", from, x) {
			return i
		}
	}
	return -1
}

// cellAt reports whether text is drawn in line, from column from on, over column x.
func cellAt(line, text string, from, x int) bool {
	rest, at := ansi.Cut(line, from, lipgloss.Width(line)), from
	for {
		i := strings.Index(rest, text)
		if i < 0 {
			return false
		}
		start := at + lipgloss.Width(rest[:i])
		end := start + lipgloss.Width(text)
		if x >= start && x < end {
			return true
		}
		at, rest = end, rest[i+len(text):]
	}
}

// msgAt is the ID of the message drawn at column x and row y of the screen, 0 for none.
func (m *tuiModel) msgAt(x, y int) int {
	p, ok := m.pointAt(x, y)
	if !ok {
		return 0
	}
	for id, span := range m.spans {
		if span[0] <= p.line && p.line <= span[1] {
			return id
		}
	}
	return 0
}

// pointAt is the cell of the open room's messages nearest column x and row y of the screen, and
// whether they're drawn there, the space before them counted in. The room's lines start under
// the title bar, the box's top border and its head.
func (m *tuiModel) pointAt(x, y int) (tuiPoint, bool) {
	row, col := y-m.roomTop(), x-m.listW()-2
	in := row >= 0 && row < m.view.Height && col >= -1 && col < m.view.Width
	return tuiPoint{m.view.YOffset + min(max(row, 0), m.view.Height-1), min(max(col, 0), m.view.Width-1)}, in
}

// firstUnread is the open room's first message from others since it was last on screen, 0 for
// none.
func (m *tuiModel) firstUnread() int {
	n := m.snap.seen[m.pane]
	for _, msg := range m.snap.msgs {
		if msg.pane != m.pane || msg.from == m.snap.user {
			continue
		}
		if n == 0 {
			return msg.id
		}
		n--
	}
	return 0
}

// byID is message id as the screen last read it; ok is false for none.
func (m *tuiModel) byID(id int) (tuiMsg, bool) {
	for _, msg := range m.snap.msgs {
		if msg.id == id {
			return msg, true
		}
	}
	return tuiMsg{}, false
}

// stopWriting leaves the input line for where it was opened from. A prompt's line goes with it;
// a message's stays for next time.
func (m *tuiModel) stopWriting() {
	if m.prompt.cmd != "" || m.finding == findRooms || m.finding == findText {
		m.input.Reset()
	}
	if m.finding == findRooms {
		m.filter = roomFilter{}
		m.core.hush()
	}
	if m.finding == findRooms || m.finding == findText {
		m.finding = findNone
	}
	m.mode, m.prompt = m.back, tuiPrompt{}
	m.input.Blur()
}

// act handles a key in a mode where single keys act: the room list, a room, or its buttons. A
// question in the status line takes the key first. x closes the panel in any of them.
func (m *tuiModel) act(s string) tea.Cmd {
	if c := m.confirm; c.do != nil {
		m.confirm = tuiConfirm{}
		if s == "y" {
			c.do()
		}
		return nil
	}
	if s == "x" && m.finding == findHits {
		m.clearHits()
		if m.mode == choosing {
			m.mode = inRoom
		}
		m.refresh()
		return nil
	}
	if s == "x" && m.snap.panel.id != 0 {
		m.core.closePanel()
		if m.mode == choosing {
			m.mode = inRoom
		}
		m.refresh()
		return nil
	}
	if s == "shift+tab" && m.snap.panel.id != 0 && (m.mode == inRoom || m.mode == choosing) {
		m.switchBox()
		return nil
	}
	// A key that opened the panel closes it. On the room list those letters keep their own meaning.
	if m.mode != navigating && m.samePanel(panelKey(s)) {
		return m.dismissPanel()
	}
	switch m.mode {
	case navigating:
		return m.navKey(s)
	case inRoom:
		return m.roomKey(s)
	}
	return m.buttonKey(s)
}

// navKey handles a key in the room list, where keys act on its rooms. A key that acts in a room
// says to go into it.
func (m *tuiModel) navKey(s string) tea.Cmd {
	switch s {
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "enter":
		m.mode = inRoom
		m.core.hush()
	case "q":
		return m.quit()
	case "r":
		m.refresh()
		return tea.ClearScreen
	case "f":
		return m.findRooms()
	case "n":
		return m.ask(tuiPrompt{label: "new group", cmd: "/group", hint: "name, then @agents", agents: 1})
	case "?":
		if m.samePanel("/menu") {
			return m.dismissPanel()
		}
		m.core.menu()
	case "e":
		if m.inGroup("e renames a group") {
			g := parseChat(m.pane).Name
			return m.ask(tuiPrompt{label: "rename " + g, cmd: "/rename " + g, hint: "new name", agents: -1})
		}
	case "d":
		if m.inGroup("d deletes a group") {
			pane, g := m.pane, parseChat(m.pane).Name
			m.confirm = tuiConfirm{"Delete group " + g + "? y/n", "delete", func() { m.say(pane, "/ungroup "+g) }}
		}
	default:
		if slices.Contains([]string{"tab", "o", "/", "i", "m", "y"}, s) || menuCmd(s) != "" {
			m.core.answer("Press Enter to go into the room first.")
		}
	}
	return nil
}

// roomKey handles a key in the open room, where keys act in it. A key that acts on the room
// list says to go back to it. Esc lets the mouse's selection go before it leaves the room.
func (m *tuiModel) roomKey(s string) tea.Cmd {
	switch s {
	case "up", "k":
		m.scroller().ScrollUp(1)
	case "down", "j":
		m.scroller().ScrollDown(1)
	case "enter":
		return m.write("")
	case "f":
		return m.findInRoom()
	case "/":
		return m.write("/")
	case "y":
		m.copySel()
	case "esc":
		if m.sel.on {
			m.sel = tuiSel{}
			return nil
		}
		if m.finding == findHits {
			m.clearHits()
			m.refresh()
			return nil
		}
		if !m.roomKeys && m.goBack() {
			return nil
		}
		m.roomKeys = false
		m.mode = navigating
		m.core.hush()
	case "q":
		return m.quit()
	case "?":
		m.core.menu()
	case "o":
		m.openFile()
	case "tab":
		m.choose()
	case "i":
		if g := parseChat(m.pane); g.Kind == GroupChat {
			return m.ask(tuiPrompt{label: "invite to " + g.Name, cmd: "/invite", hint: "@agents to invite", group: g.Name})
		}
		m.core.answer("i invites agents in a group room.")
	case "m":
		if parseChat(m.pane).Kind == GroupChat {
			m.say(m.pane, "/members")
		} else {
			m.core.answer("m lists the members in a group room.")
		}
	case "b":
		m.noodle()
	case "s":
		m.stopAsk()
	case "n", "e", "d":
		m.core.answer("Press Esc to go back to the room list first.")
	default:
		if cmd := menuCmd(s); cmd != "" {
			m.trail, m.drill, m.came = nil, true, nil // a list it shows takes the keys
			m.say(m.pane, cmd)
		}
	}
	return nil
}

// noodle asks, in the status line, whether to start Noodle for the open room's project, or to
// stop it while it runs. In a room that works in no project, /noodle says so.
func (m *tuiModel) noodle() {
	pane, project := m.pane, m.snap.project(m.pane)
	if project == "" {
		m.say(pane, "/noodle")
		return
	}
	verb, question := "start", "Start Noodle for "+project+"? y/n"
	if m.loops.Running(project) {
		verb, question = "stop", "Stop Noodle for "+project+"? y/n"
	}
	m.confirm = tuiConfirm{question, verb, func() { m.say(pane, "/noodle "+verb+" "+project) }}
}

// stopAsk asks, in the status line, whether to stop the agent that has been working longest
// in the open room. With none working, it says so.
func (m *tuiModel) stopAsk() {
	agent := m.snap.typing[m.pane]
	if agent == "" {
		m.core.answer("Nobody is working on a turn here.")
		return
	}
	pane := m.pane
	m.confirm = tuiConfirm{"Stop " + agent + "? y/n", "stop", func() { m.say(pane, "/stop "+agent) }}
}

// panelKey is the command key s shows in the panel, "" for a key that doesn't.
func panelKey(s string) string {
	switch s {
	case "?":
		return "/menu"
	case "m":
		return "/members"
	}
	return menuCmd(s)
}

// samePanel reports whether the open panel is what cmd shows. A plan opened from the
// plans list still counts as /plans.
func (m *tuiModel) samePanel(cmd string) bool {
	if cmd == "" || m.snap.panel.id == 0 {
		return false
	}
	open, _ := splitCommand(m.snap.cmd)
	want, _ := splitCommand(cmd)
	return open != "" && open == want
}

// dismissPanel closes the panel. Choosing its buttons returns to the room.
func (m *tuiModel) dismissPanel() tea.Cmd {
	m.core.closePanel()
	if m.mode == choosing {
		m.mode = inRoom
	}
	m.refresh()
	return nil
}

// menuCmd is the /menu command key s sends in a room, "" for none.
func menuCmd(s string) string {
	for _, k := range tuiMenu {
		if s == string(k.key) {
			return k.cmd
		}
	}
	return ""
}

// mention is the agent being named at the cursor: where its word starts, the handles of the
// agents it may name, and how many of them come first. A word names an agent by the start of
// its handle or its name. In plain writing the word starts with @, and in a group its members
// come first, the rest after them. In a prompt the list is its own, all first; once the line
// names an agent, it opens again only as the next word starts.
func (m *tuiModel) mention() (at int, handles []string, first int) {
	if m.finding != findNone {
		return 0, nil, 0
	}
	line, pos := m.cursorLine()
	at = pos
	for at > 0 && !unicode.IsSpace(line[at-1]) {
		at--
	}
	word, before := string(line[at:pos]), len(strings.Fields(string(line[:at])))
	p := m.prompt
	switch {
	case p.cmd == "" && (m.input.Value() == m.hushed || !strings.HasPrefix(word, "@")):
		return 0, nil, 0
	case p.cmd != "" && (p.agents < 0 || before < p.agents || (word == "" && before > p.agents)):
		return 0, nil, 0
	}
	prefix := strings.ToLower(strings.TrimPrefix(word, "@"))
	chat, group := parseChat(m.pane), p.group
	if p.cmd == "" && chat.Kind == GroupChat {
		group = chat.Name
	}
	members := m.snap.members[group]
	named := map[string]bool{}
	for _, w := range strings.Fields(string(line[:at])) {
		named[strings.ToLower(strings.TrimPrefix(w, "@"))] = true
	}
	var in, out []string
	for _, name := range slices.Sorted(maps.Keys(m.cfg.Agents)) {
		h := m.cfg.Agents[name].Handle()
		member := slices.Contains(members, name)
		switch {
		case !strings.HasPrefix(strings.ToLower(h), prefix) && !strings.HasPrefix(strings.ToLower(name), prefix):
		case p.cmd != "" && (member || named[strings.ToLower(h)] || named[strings.ToLower(name)]):
		case p.cmd != "" || group == "" || member:
			in = append(in, h)
		default:
			out = append(out, h)
		}
	}
	return at, append(in, out...), len(in)
}

// complete puts "@handle " in place of the @ being written at the cursor, which starts at at.
func (m *tuiModel) complete(at int, handle string) {
	_, pos := m.cursorLine()
	for range pos - at {
		m.input, _ = m.input.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	m.input.InsertString("@" + handle + " ")
}

// cursorLine is the input's line the cursor is on, and the cursor's place in it.
func (m *tuiModel) cursorLine() ([]rune, int) {
	line := []rune(strings.Split(m.input.Value(), "\n")[m.input.Line()])
	li := m.input.LineInfo()
	return line, min(len(line), li.StartColumn+li.ColumnOffset)
}

// mentionList draws the @ list: the highlighted agent reversed, agents outside the group dim.
func (m *tuiModel) mentionList(handles []string, first int) string {
	var parts []string
	for i, h := range handles {
		style := lipgloss.NewStyle()
		if i >= first {
			style = dim
		}
		if i == min(m.pick, len(handles)-1) {
			style = selected
		}
		parts = append(parts, style.Render("@"+h))
	}
	return strings.Join(parts, "  ")
}

// write moves to the input line, starting it with text unless text is "".
func (m *tuiModel) write(text string) tea.Cmd {
	if text != "" {
		m.input.SetValue(text)
		m.input.CursorEnd()
	}
	m.mode, m.back = typing, m.mode
	return m.input.Focus()
}

// ask moves to the input line to finish p's command, on a line of its own.
func (m *tuiModel) ask(p tuiPrompt) tea.Cmd {
	m.prompt, m.pick = p, 0
	m.input.Reset()
	return m.write("")
}

// findKey handles a key while a find prompt is open. done is false for a key the line takes.
func (m *tuiModel) findKey(s string) (tea.Cmd, bool) {
	switch m.finding {
	case findRooms:
		return m.roomFindKey(s)
	case findText:
		return m.textFindKey(s)
	}
	return nil, false
}

// roomFindKey moves the mark, opens it, or clears the filter. Other keys type the query.
func (m *tuiModel) roomFindKey(s string) (tea.Cmd, bool) {
	switch s {
	case "up", "k", "down", "j":
		m.moveMark(map[string]int{"up": -1, "k": -1, "down": 1, "j": 1}[s])
		return nil, true
	case "esc":
		m.stopWriting()
		return nil, true
	case "enter":
		if strings.TrimSpace(m.input.Value()) == "" {
			m.stopWriting()
			return nil, true
		}
		if m.filter.mark == "" {
			return nil, true
		}
		mark := m.filter.mark
		m.stopWriting()
		m.core.show(mark)
		m.refresh()
		m.mode = inRoom
		m.core.hush()
		return nil, true
	}
	return nil, false
}

// textFindKey searches on Enter and cancels on Esc. Other keys type the query.
func (m *tuiModel) textFindKey(s string) (tea.Cmd, bool) {
	switch s {
	case "esc":
		m.stopWriting()
		return nil, true
	case "enter":
		q := strings.TrimSpace(m.input.Value())
		m.stopWriting()
		if q != "" {
			m.showHits(q)
		}
		return nil, true
	}
	return nil, false
}

// findRooms opens the room list's find. The list narrows as the line changes.
func (m *tuiModel) findRooms() tea.Cmd {
	m.filter = roomFilter{}
	m.finding = findRooms
	m.prompt = tuiPrompt{label: "find room", hint: "a room's name", agents: -1}
	m.input.Reset()
	return m.write("")
}

// findInRoom opens the open room's find. Enter lists the matches.
func (m *tuiModel) findInRoom() tea.Cmd {
	m.clearHits()
	m.finding = findText
	m.prompt = tuiPrompt{label: "find", hint: "text in this room", agents: -1}
	m.input.Reset()
	return m.write("")
}

// syncRoomFilter keeps the filter on the line. The mark stays on a visible room, and moves
// to the open room when that room still matches, else to the first visible room.
func (m *tuiModel) syncRoomFilter() {
	q := strings.TrimSpace(m.input.Value())
	if q == "" {
		m.filter = roomFilter{}
		m.core.hush()
		return
	}
	m.filter.query = q
	visible := m.visibleRooms()
	switch {
	case len(visible) == 0:
		m.filter.mark = ""
		m.core.answer("No room matches.")
	case slices.Contains(visible, m.filter.mark):
		m.core.hush()
	case slices.Contains(visible, m.pane):
		m.filter.mark = m.pane
		m.core.hush()
	default:
		m.filter.mark = visible[0]
		m.core.hush()
	}
}

// moveMark moves the mark d rooms through the rooms the filter leaves visible.
func (m *tuiModel) moveMark(d int) {
	visible := m.visibleRooms()
	if len(visible) == 0 {
		return
	}
	i := slices.Index(visible, m.filter.mark)
	if i < 0 {
		i = 0
	} else {
		i += d
		if i < 0 {
			i = 0
		}
		if i >= len(visible) {
			i = len(visible) - 1
		}
	}
	m.filter.mark = visible[i]
}

// visibleRooms are the rooms the filter leaves on screen, in list order.
func (m *tuiModel) visibleRooms() []string {
	var keys []string
	for _, section := range m.rows() {
		for _, r := range section {
			keys = append(keys, r.key)
		}
	}
	return keys
}

// showHits lists query's matches in the open room, or says there are none.
func (m *tuiModel) showHits(query string) {
	m.refresh()
	hits := m.textHits(query)
	if len(hits) == 0 {
		m.core.answer("No message matches.")
		return
	}
	if m.snap.panel.id != 0 {
		m.core.closePanel()
	}
	m.core.hush()
	m.hits = hits
	m.hitPanel = hitsPanel(hits)
	m.finding = findHits
	m.roomKeys = false
	m.mode, m.button = choosing, tuiButton{findPanelID, 0}
	m.refresh()
}

// clearHits closes the hit list. The room's viewport stays where it is.
func (m *tuiModel) clearHits() {
	m.finding = findNone
	m.hits = nil
	m.hitPanel = tuiMsg{}
}

// jumpToHit closes the hit list and puts that message's first drawn line in view.
func (m *tuiModel) jumpToHit(i int) {
	if i < 0 || i >= len(m.hits) {
		return
	}
	id := m.hits[i].id
	m.clearHits()
	m.mode = inRoom
	m.refresh()
	if span, ok := m.spans[id]; ok {
		m.view.SetYOffset(span[0])
	}
}

// textHits are the open room's matches for query, one per message, newest first.
// Only the newest paneKeep messages count, the ones the room can scroll to.
func (m *tuiModel) textHits(query string) []textHit {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	var shown []tuiMsg
	for _, msg := range m.snap.msgs {
		if msg.pane == m.pane {
			shown = append(shown, msg)
		}
	}
	if hidden := len(shown) - paneKeep; hidden > 0 {
		shown = shown[hidden:]
	}
	var hits []textHit
	for i := len(shown) - 1; i >= 0; i-- {
		label, ok := hitLabel(shown[i], q)
		if ok {
			hits = append(hits, textHit{shown[i].id, label})
		}
	}
	return hits
}

// hitWindow is how many runes of a match's message sit either side of the match in its label.
const hitWindow = 24

// hitLabel is msg's author and a short slice around query. ok is false when the text has none.
func hitLabel(msg tuiMsg, query string) (string, bool) {
	text := []rune(msg.text)
	needle := []rune(strings.ToLower(query))
	at := runeIndex([]rune(strings.ToLower(msg.text)), needle)
	if at < 0 {
		return "", false
	}
	from := max(0, at-hitWindow)
	to := min(len(text), at+len(needle)+hitWindow)
	slice := strings.ReplaceAll(string(text[from:to]), "\n", " ")
	if from > 0 {
		slice = "…" + slice
	}
	if to < len(text) {
		slice += "…"
	}
	return msg.from + ": " + slice, true
}

// runeIndex is the first place needle sits in text, or -1.
func runeIndex(text, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(text) {
		return -1
	}
	for i := 0; i+len(needle) <= len(text); i++ {
		if slices.Equal(text[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}

// hitsPanel is the list the hit panel draws. Each entry is one hit.
func hitsPanel(hits []textHit) tuiMsg {
	p := tuiMsg{id: findPanelID}
	for _, h := range hits {
		p.list = append(p.list, Button{Label: h.label, Data: "hit"})
	}
	return p
}

// overlayHits draws the hit list in place of an empty panel. A panel the room opened
// takes the screen back, and the hit list goes.
func (m *tuiModel) overlayHits() {
	if m.finding != findHits {
		return
	}
	if m.snap.panel.id != 0 {
		m.clearHits()
		return
	}
	m.snap.panel = m.hitPanel
	m.snap.title = "matches"
	m.snap.cmd = ""
}

// inGroup reports whether the open room is a group. Elsewhere it says what the key is for.
func (m *tuiModel) inGroup(what string) bool {
	if parseChat(m.pane).Kind == GroupChat {
		return true
	}
	m.core.answer(what + ". Open one, or press n to make one.")
	return false
}

func (m *tuiModel) quit() tea.Cmd {
	m.core.leave()
	return tea.Quit
}

// move opens the room d rows down the sidebar (up for d < 0).
func (m *tuiModel) move(d int) {
	m.sections = m.core.snapshot().rooms
	all := slices.Concat(m.sections[:]...)
	if i := slices.Index(all, m.pane) + d; i >= 0 && i < len(all) && slices.Contains(all, m.pane) {
		m.core.show(all[i])
		m.refresh()
	}
}

// panelHasKeys reports whether the open panel has the scroll keys and its own shortcuts.
func (m *tuiModel) panelHasKeys() bool {
	return m.snap.panel.id != 0 && !m.roomKeys && (m.mode == inRoom || m.mode == choosing)
}

// roomHasKeys reports whether the open room's box has the keys. The input line has its own.
func (m *tuiModel) roomHasKeys() bool {
	switch {
	case m.mode == navigating || m.mode == typing:
		return false
	case m.snap.panel.id == 0:
		return true
	default:
		return m.roomKeys && m.mode == inRoom
	}
}

// scroller is what the scroll keys scroll. A panel has them until shift+tab gives them to the room.
func (m *tuiModel) scroller() *viewport.Model {
	if m.snap.panel.id != 0 && !m.roomKeys {
		return &m.side
	}
	return &m.view
}

// switchBox moves the keys between the open panel and the room. The panel stays open.
func (m *tuiModel) switchBox() {
	if m.roomKeys {
		m.focusPanel()
		return
	}
	m.focusRoom()
}

// focusRoom gives the open room the scroll keys and the room's shortcuts.
func (m *tuiModel) focusRoom() {
	if m.snap.panel.id == 0 || m.mode == typing || m.mode == navigating {
		return
	}
	m.roomKeys = true
	if m.mode == choosing {
		m.mode = inRoom
	}
}

// focusPanel gives the panel the scroll keys. A list takes the shortcuts again, its item still chosen.
func (m *tuiModel) focusPanel() {
	if m.snap.panel.id == 0 || m.mode == typing || m.mode == navigating {
		return
	}
	m.roomKeys = false
	p := m.snap.panel
	if m.mode == choosing || picks(p) == 0 {
		return
	}
	n := m.buttonCount(p.id)
	if n == 0 {
		return
	}
	i := 0
	if m.button.msg == p.id {
		i = min(m.button.i, n-1)
	}
	m.mode, m.button = choosing, tuiButton{p.id, i}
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

// choose highlights the first button of the panel while it's open, else of the open room's
// newest message with buttons.
func (m *tuiModel) choose() {
	m.refresh()
	if p := m.snap.panel; p.id != 0 {
		if len(panelRows(p)) == 0 {
			m.core.answer("The panel has no buttons. x closes it.")
			return
		}
		m.roomKeys = false
		m.mode, m.button = choosing, tuiButton{p.id, 0}
		m.refresh()
		return
	}
	ids := m.withButtons()
	if len(ids) == 0 {
		m.core.answer("No buttons here")
		return
	}
	m.mode, m.button = choosing, tuiButton{ids[len(ids)-1], 0}
	m.refresh()
	m.reveal()
}

// buttonKey handles a key while choosing a button. Enter on an entry the panel lists opens it and
// keeps the keys in the panel; Esc there goes back to the list it came from, if any.
func (m *tuiModel) buttonKey(s string) tea.Cmd {
	var cmd tea.Cmd
	ids := m.withButtons()
	at := slices.Index(ids, m.button.msg)
	switch s {
	case "left", "h":
		m.button.i = max(0, m.button.i-1)
	case "right", "l":
		m.button.i = min(m.buttonCount(m.button.msg)-1, m.button.i+1)
	case "up", "k", "down", "j":
		d := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1}[s]
		switch {
		case m.button.msg == m.snap.panel.id:
			m.button.i = rowStep(panelRows(m.snap.panel), m.button.i, d)
		case at+d >= 0 && at+d < len(ids):
			m.button = tuiButton{ids[at+d], 0}
		}
	case "enter":
		if p := m.snap.panel; m.button.msg != p.id || m.button.i >= picks(p) {
			m.mode = inRoom
			m.view.GotoBottom() // where its answer comes
		}
		cmd = m.press(m.button)
	case " ", "space":
		cmd = m.write("")
	case "esc":
		if m.finding == findHits {
			m.clearHits()
			m.mode = inRoom
			break
		}
		if m.button.msg != m.snap.panel.id || !m.goBack() {
			m.mode = inRoom
		}
	}
	m.refresh()
	m.reveal()
	return cmd
}

// goBack shows again the panel the open one came from, its entry or button chosen, if any.
func (m *tuiModel) goBack() bool {
	n := len(m.trail)
	if n == 0 || m.snap.panel.id == 0 {
		return false
	}
	back := m.trail[n-1]
	m.trail = m.trail[:n-1]
	m.drill, m.drillAt = true, back.at
	m.say(back.pane, back.cmd)
	return true
}

// press taps button b, or for a tap that can't be undone asks first, in the status line. An
// entry the panel lists opens its file in the editor, or what it shows in the panel's place.
func (m *tuiModel) press(b tuiButton) tea.Cmd {
	if m.finding == findHits && b.msg == findPanelID {
		m.jumpToHit(b.i)
		return nil
	}
	buttons := m.buttons(b.msg)
	if b.i >= len(buttons) {
		return nil
	}
	data := buttons[b.i].Data
	if path, ok := strings.CutPrefix(data, openFile); ok {
		return m.edit(path)
	}
	if p := m.snap.panel; b.msg == p.id && b.i < picks(p) {
		m.trail = append(m.trail, tuiStep{m.snap.cmd, p.pane, b.i})
		m.drill, m.drillAt = true, 0
	} else if b.msg == p.id {
		m.came = &tuiStep{m.snap.cmd, p.pane, b.i}
	}
	if q, yes := question(data); q != "" {
		if yes.Data != "" {
			m.confirm = tuiConfirm{q + " y/n", "yes", func() { m.core.tap(b.msg, yes.Data) }}
		}
		return nil
	}
	m.core.tap(b.msg, data)
	return nil
}

// buttons are message id's buttons, in the panel or a room, across their rows.
func (m *tuiModel) buttons(id int) []Button {
	if p := m.snap.panel; id != 0 && p.id == id {
		return slices.Concat(panelRows(p)...)
	}
	for _, msg := range m.snap.msgs {
		if msg.id == id {
			return slices.Concat(msg.buttons...)
		}
	}
	return nil
}

// buttonCount is how many buttons message id, in the panel or a room, has across its rows.
func (m *tuiModel) buttonCount(id int) int { return len(m.buttons(id)) }

// rowStep is the index, across kb's rows, of the first button d rows from the row that holds
// button i; i when there's no such row.
func rowStep(kb [][]Button, i, d int) int {
	var starts []int
	row, n := 0, 0
	for r, buttons := range kb {
		if i >= n && i < n+len(buttons) {
			row = r
		}
		starts = append(starts, n)
		n += len(buttons)
	}
	if row+d < 0 || row+d >= len(kb) {
		return i
	}
	return starts[row+d]
}

// reveal scrolls the pane, while choosing, so the highlighted button's message shows; when it's
// taller than the pane, so its buttons do.
func (m *tuiModel) reveal() {
	span, ok := m.spans[m.button.msg]
	if m.mode != choosing || !ok {
		return
	}
	top, h := m.view.YOffset, m.view.Height
	switch {
	case span[1]-span[0] >= h:
		top = span[1] - h + 1
	case span[0] < top:
		top = span[0]
	case span[1] >= top+h:
		top = span[1] - h + 1
	}
	m.view.SetYOffset(top)
}

// say sends text as typed by the person in pane.
func (m *tuiModel) say(pane, text string) { m.core.sayTo(pane, text, 0) }

// members are group's members that are agents in the config.
func (m *tuiModel) members(group string) []string {
	return slices.DeleteFunc(slices.Clone(m.snap.members[group]), func(name string) bool { return m.cfg.Agents[name] == nil })
}

// newestFile is the path of the open room's newest file, "" for none.
func (m *tuiModel) newestFile() string {
	file := ""
	for _, msg := range m.snap.msgs {
		if msg.pane == m.pane && msg.file != "" {
			file = msg.file
		}
	}
	return file
}

func (m *tuiModel) openFile() {
	file := m.newestFile()
	if file == "" {
		m.core.answer("No file in this room yet.")
		return
	}
	for _, opener := range []string{"xdg-open", "open"} {
		if path, err := exec.LookPath(opener); err == nil {
			if err := exec.Command(path, file).Start(); err == nil {
				m.core.answer("Opened " + file)
				return
			}
		}
	}
	m.core.answer("The file is at " + file)
}

// tuiEdited is the editor closing on path, with the error it ended with.
type tuiEdited struct {
	path string
	err  error
}

// editFile opens path in the person's editor: $VISUAL, else $EDITOR, else nvim, vim or vi. The
// screen is set aside while it runs and comes back when it closes.
func editFile(path string) tea.Cmd {
	editor := cmp(os.Getenv("VISUAL"), os.Getenv("EDITOR"))
	for _, e := range []string{"nvim", "vim", "vi"} {
		if editor != "" {
			break
		}
		if _, err := exec.LookPath(e); err == nil {
			editor = e
		}
	}
	if editor == "" {
		return func() tea.Msg {
			return tuiEdited{path, errors.New("no editor: set $EDITOR, or install nvim or vim")}
		}
	}
	args := strings.Fields(editor)
	return tea.ExecProcess(exec.Command(args[0], append(args[1:], path)...),
		func(err error) tea.Msg { return tuiEdited{path, err} })
}

// The screen, top to bottom: the title bar, the boxes, the key bar. On the right the room's box
// holds its header (three lines and a rule) above its messages; below it come the status line
// and the input's box.
const (
	bars     = 2 // the title bar and the key bar
	chatHead = 3 // where the room works, whether Noodle runs there, a rule
	inputMax = 6 // the input line's most rows; a longer message scrolls in it
)

// inputRows are the status line and the input's box, as tall as its text.
func (m *tuiModel) inputRows() int { return 3 + m.input.Height() }

// sizeInput fits the input line to a column w wide: its prompt, and a row for each line of its
// text and each time one wraps, up to inputMax. The textarea scrolls by the height it had when
// a key came, so a line added while it was a row shorter would hide the first one.
func (m *tuiModel) sizeInput(w int) {
	prompt, hint := "› ", placeholders[m.mode]
	if m.prompt.label != "" {
		prompt, hint = m.prompt.label+" › ", m.prompt.hint
	}
	m.input.Placeholder = hint
	m.input.SetPromptFunc(lipgloss.Width(prompt), func(i int) string {
		if i == 0 {
			return prompt
		}
		return ""
	})
	m.input.SetWidth(max(1, w-4))
	rows := 0
	for _, l := range strings.Split(m.input.Value(), "\n") {
		rows += lipgloss.Width(l)/max(1, m.input.Width()) + 1
	}
	m.input.SetHeight(min(rows, inputMax))
	if rows <= inputMax { // it fits: show it from its first line, though it scrolled while shorter
		row := m.input.Line()
		_, col := m.cursorLine()
		m.input.SetValue(m.input.Value())
		for m.input.Line() > row {
			m.input.CursorUp()
		}
		m.input.SetCursor(col)
	}
	m.input, _ = m.input.Update(nil) // scrolls to the cursor
}

// panelFrom is how wide a terminal shows the panel beside the room's box. On a narrower one the
// panel sits over the box, so the room stays in sight.
const panelFrom = 140

// panelWidth is how wide the panel is beside the room's box: 0 while there's none, or while it
// sits over the box.
func (m *tuiModel) panelWidth() int {
	if m.snap.panel.id == 0 || m.w < panelFrom {
		return 0
	}
	return (m.w - m.listW()) * 2 / 5
}

// layout sizes the room's messages and the panel's answer to the screen. Beside the room's box
// the panel is as tall as the screen's boxes. Over it, on a narrow terminal, the panel is as tall
// as its answer, up to half the box's height, and the room keeps the rest. Buttons under the
// answer stay in sight, under a rule, unless each part of the answer carries its own.
func (m *tuiModel) layout() {
	if m.w <= 0 || m.h <= 0 {
		return
	}
	pw := m.panelWidth()
	m.sizeInput(m.w - m.listW() - pw)
	boxes := m.h - bars - m.inputRows() // the room's box, and the panel's over it
	w, h := pw, m.h-bars
	if pw == 0 {
		w = m.w - m.listW()
	}
	m.side.Width = max(1, w-4)
	rows := 0
	if len(m.snap.panel.parts) == 0 {
		rows = len(panelButtons(m.snap.panel.buttons, plainButtons, m.side.Width))
		if rows > 0 {
			rows++
		}
	}
	m.over = 0
	if m.snap.panel.id != 0 && pw == 0 {
		m.over = max(3, min(m.side.TotalLineCount()+2+rows, boxes/2))
		h = m.over
	}
	m.side.Height = max(1, h-2-rows)
	atBottom := m.view.AtBottom()
	m.view.Width = max(20, m.w-m.listW()-pw-4) // the box's borders and a space each side
	m.view.Height = max(3, boxes-m.over-2-chatHead)
	if atBottom {
		m.view.GotoBottom()
	}
}

// roomTop is the screen row of the room's first message line: under the title bar, the panel
// when it sits over the room, the box's top border and its head.
func (m *tuiModel) roomTop() int { return 2 + m.over + chatHead }

// refresh rereads the room's state and redraws the open pane. The open room is the one the
// front end says when that room is in the list. A rename changes the list and the open room
// together, so the open room stays in the list. A pane that is no longer a room falls back to
// the active project, then the first room.
func (m *tuiModel) refresh() {
	m.snap = m.core.snapshot()
	m.overlayHits()
	m.sections = m.snap.rooms
	m.followPanel()
	m.layout()
	all := slices.Concat(m.sections[:]...)
	was := m.pane
	switch {
	case slices.Contains(all, m.snap.open):
		m.pane = m.snap.open
	case slices.Contains(all, m.pane):
	default:
		m.pane = m.snap.active
		if !slices.Contains(all, m.pane) && len(all) > 0 {
			m.pane = all[0]
		}
		m.core.show(m.pane)
	}
	if m.pane != was {
		m.reply, m.newID = 0, m.firstUnread()
	}
	m.core.look(m.pane, m.snap.counts[m.pane])
	m.snap.seen[m.pane] = m.snap.counts[m.pane]
	if m.mode == choosing {
		n := m.buttonCount(m.button.msg)
		if m.pane != was || n == 0 {
			m.mode = inRoom
		}
		m.button.i = min(m.button.i, n-1)
	}
	m.showPanel()
	if c := m.content(); c != m.shown {
		if m.sel.on && !strings.HasPrefix(ansi.Strip(c), ansi.Strip(m.shown)) {
			m.sel = tuiSel{} // the text it took in moved or changed; what's added after it doesn't
		}
		atBottom := m.view.AtBottom() || m.pane != was
		m.shown = c
		m.view.SetContent(c)
		if atBottom {
			m.view.GotoBottom()
		}
	}
	m.pingNew()
}

// pingGap is the quiet between desktop notifications for one room.
const pingGap = 10 * time.Second

// pingNew asks the terminal to show a notification for a message that arrived since the
// screen opened. A reply in another room always counts, and so does any card with buttons.
// A reply in the open room counts only while the terminal is in the background. The messages
// already on screen at open stay quiet, and a room pings at most once per pingGap.
func (m *tuiModel) pingNew() {
	if !m.pingReady {
		for _, msg := range m.snap.msgs {
			m.announced = max(m.announced, msg.id)
		}
		m.pingReady = true
		return
	}
	if m.ping == nil || !m.cfg.notifies() {
		for _, msg := range m.snap.msgs {
			m.announced = max(m.announced, msg.id)
		}
		return
	}
	if m.pinged == nil {
		m.pinged = map[string]time.Time{}
	}
	for _, msg := range m.snap.msgs {
		if msg.id <= m.announced {
			continue
		}
		if !m.wantsPing(msg) {
			m.announced = msg.id
			continue
		}
		if since, ok := m.pinged[msg.pane]; ok && time.Since(since) < pingGap {
			m.announced = msg.id
			continue
		}
		room := parseChat(msg.pane).Name
		if room == "" {
			room = msg.pane
		}
		if err := m.ping(msg.from + " in " + room + ": " + firstLine(msg.text)); err != nil {
			return
		}
		m.pinged[msg.pane] = time.Now()
		m.announced = msg.id
	}
}

// wantsPing reports whether msg should ping. The person's own messages never do.
func (m *tuiModel) wantsPing(msg tuiMsg) bool {
	if msg.from == "" || msg.from == m.snap.user || strings.TrimSpace(msg.text) == "" {
		return false
	}
	if len(msg.buttons) > 0 {
		return true
	}
	if _, ok := m.cfg.Agents[msg.from]; !ok {
		return false
	}
	if msg.pane != m.pane {
		return true
	}
	return !m.focused
}

// followPanel keeps the keys with the panel as it changes. A panel that comes from picking an
// entry, or from going back, takes them, its entry chosen. The same panel shown again keeps the
// choice and the way back. One a button on the panel showed, as Docs does, takes them too, and
// Esc comes back; any other drops the way back.
func (m *tuiModel) followPanel() {
	p := m.snap.panel
	if p.id == m.shownID {
		return
	}
	was := m.shownID
	switch {
	case p.id == 0:
		m.trail, m.roomKeys = nil, false
	case m.drill && m.mode != typing:
		m.roomKeys = false // a list this opens takes the keys
		if picks(p) > 0 {  // a panel that lists nothing to pick leaves the keys where they were
			m.mode, m.button = choosing, tuiButton{p.id, min(m.drillAt, m.buttonCount(p.id)-1)}
		}
	case m.snap.cmd == m.shownCmd:
		if m.mode == choosing && m.button.msg == was {
			m.button.msg = p.id
		}
	case m.came != nil && m.came.cmd == m.shownCmd && m.mode != typing:
		m.roomKeys = false
		m.trail = append(m.trail, *m.came)
		if m.buttonCount(p.id) > 0 {
			m.mode, m.button = choosing, tuiButton{p.id, 0}
		}
	default:
		m.trail, m.roomKeys = nil, false
	}
	m.drill, m.drillAt, m.came = false, 0, nil
	m.shownID, m.shownCmd = p.id, m.snap.cmd
}

// picks is how many entries panel p lists to pick from; they come first among its buttons.
func picks(p tuiMsg) int {
	n := 0
	for _, e := range p.list {
		if e.Data != "" {
			n++
		}
	}
	return n
}

// panelButtonRows are the button rows drawn for p. Parts draw each row under that part.
// Anything else draws the footer rows. The two are not both drawn.
func panelButtonRows(p tuiMsg) [][]Button {
	if len(p.parts) == 0 {
		return p.buttons
	}
	var rows [][]Button
	for _, part := range p.parts {
		if len(part.Buttons) > 0 {
			rows = append(rows, part.Buttons)
		}
	}
	return rows
}

// panelRows are panel p's buttons by rows: each entry it lists, a row of its own, then its
// button rows.
func panelRows(p tuiMsg) [][]Button {
	var rows [][]Button
	for _, e := range p.list {
		if e.Data != "" {
			rows = append(rows, []Button{e})
		}
	}
	return append(rows, panelButtonRows(p)...)
}

// listLines draws what panel p lists, w wide: headings bold, entries indented, the entry at sel
// (-1 for none) marked. at is the line of each entry among them.
func listLines(p tuiMsg, w, sel int) (lines []string, at []int) {
	for _, e := range p.list {
		label := ansi.Truncate(oneCell.Replace(e.Label), max(1, w-2), "…")
		if e.Data == "" {
			lines = append(lines, "", bold.Render(label))
			continue
		}
		if len(at) == sel {
			label = focus.Render("› ") + highlight.Render(label)
		} else {
			label = "  " + label
		}
		at = append(at, len(lines))
		lines = append(lines, label)
	}
	return lines, at
}

// showPanel puts the panel's answer in side, drawn as a room draws a message's text. A new
// panel starts at its top; the same one shown again keeps its place. Parts draw each stretch
// and then its buttons. The cache includes how those buttons look, so a highlight move redraws.
func (m *tuiModel) showPanel() {
	p := m.snap.panel
	sel := -1
	if m.mode == choosing && m.button.msg == p.id && m.button.i < picks(p) {
		sel = m.button.i
	}
	look := plainButtons
	if len(p.parts) > 0 && m.mode == choosing && m.button.msg == p.id && m.button.i >= picks(p) {
		look = m.button.i - picks(p)
	}
	if p.id == 0 || m.sideOf == [4]int{p.id, m.side.Width, sel, look} {
		return
	}
	m.sideOf = [4]int{p.id, m.side.Width, sel, look}
	var lines []string
	focus := -1
	if len(p.parts) > 0 {
		lines, focus = m.partLines(p, m.side.Width, look)
	} else {
		lines = m.body(p, m.side.Width)
	}
	list, at := listLines(p, m.side.Width, sel)
	m.sideAt = m.sideAt[:0]
	for _, l := range at {
		m.sideAt = append(m.sideAt, len(lines)+1+l)
	}
	if len(list) > 0 {
		lines = append(append(lines, ""), list...)
	}
	m.side.SetContent(strings.Join(lines, "\n"))
	opened := m.snap.title != m.sideTitle
	if opened {
		m.sideTitle = m.snap.title
		m.side.GotoTop()
	}
	line := focus
	if sel >= 0 && sel < len(m.sideAt) {
		line = m.sideAt[sel]
	}
	// The paint that opened the panel stays at the top. A plan's first list entry is its
	// file, under the steps, and scrolling to it would hide them. A later paint still
	// brings the choice into view.
	if line >= 0 && !opened {
		switch {
		case line < m.side.YOffset:
			m.side.SetYOffset(line)
		case line >= m.side.YOffset+m.side.Height:
			m.side.SetYOffset(line - m.side.Height + 1)
		}
	}
}

// partLines draws each stretch of p and the buttons under it, then a blank line before the
// next stretch. focus is the line of the highlighted button, -1 when none is. look is that
// button's index across the stretches, or plainButtons.
func (m *tuiModel) partLines(p tuiMsg, w, look int) (lines []string, focus int) {
	focus = -1
	at := 0
	for i, part := range p.parts {
		piece := p
		piece.text = part.Text
		lines = append(lines, m.body(piece, w)...)
		if n := len(part.Buttons); n > 0 {
			rowLook := plainButtons
			if look >= at && look < at+n {
				rowLook = look - at
			}
			drawn := panelButtons([][]Button{part.Buttons}, rowLook, w)
			if rowLook >= 0 {
				label := "[" + part.Buttons[rowLook].Label + "]"
				for j, l := range drawn {
					if strings.Contains(ansi.Strip(l), label) {
						focus = len(lines) + j
						break
					}
				}
			}
			lines = append(lines, drawn...)
			at += n
		}
		if i+1 < len(p.parts) {
			lines = append(lines, "")
		}
	}
	return lines, focus
}

var (
	dim       = lipgloss.NewStyle().Faint(true)
	bold      = lipgloss.NewStyle().Bold(true)
	selected  = lipgloss.NewStyle().Reverse(true)
	highlight = selected.Bold(true)
	palette   = []string{"39", "170", "214", "42", "203", "141", "45"}
)

func fg(color string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(color)) }

// isPerson reports whether name is a person's, "@name", rather than an agent's or agentroom's.
func isPerson(name string) bool { return strings.HasPrefix(name, "@") }

// colorOf gives each author a steady colour; people are plain.
func colorOf(name string) lipgloss.Style {
	if isPerson(name) {
		return bold
	}
	h := fnv.New32a()
	h.Write([]byte(name))
	return bold.Foreground(lipgloss.Color(palette[int(h.Sum32())%len(palette)]))
}

func (m *tuiModel) content() string {
	w := m.view.Width
	if w != m.cacheW {
		m.cache, m.cacheW, m.renderers = map[int]*tuiBlock{}, w, map[int]*glamour.TermRenderer{}
	}
	var shown []tuiMsg
	for _, msg := range m.snap.msgs {
		if msg.pane == m.pane {
			shown = append(shown, msg)
		}
	}
	var b strings.Builder
	line := 0
	if hidden := len(shown) - paneKeep; hidden > 0 {
		shown = shown[hidden:]
		b.WriteString(dim.Render(fmt.Sprintf("… %d older messages aren't shown", hidden)) + "\n")
		line = 1
	}
	m.spans = map[int][2]int{}
	for i, msg := range shown {
		c := m.cache[msg.id]
		if c == nil {
			c = &tuiBlock{body: m.body(msg, bubbleText(w))}
			m.cache[msg.id] = c
		}
		cont := i > 0 && follows(shown[i-1], msg) && msg.id != m.newID
		look := plainButtons
		switch {
		case m.mode == choosing && msg.id == m.button.msg:
			look = m.button.i
		case m.mode == choosing:
			look = dimButtons
		case m.mode == typing && msg.id == m.reply:
			look = replyLook
		}
		if msg.id == m.newID {
			b.WriteString("\n" + newRule(w) + "\n")
			line += 2
		}
		if c.full == "" || c.look != look || c.buttons != len(msg.buttons) || c.cont != cont {
			c.full, c.look, c.buttons, c.cont = drawMsg(msg, c.body, look, cont, w), look, len(msg.buttons), cont
			c.lines = strings.Count(c.full, "\n")
		}
		gap := 1
		if cont {
			gap = 0
		}
		m.spans[msg.id] = [2]int{line + gap, line + c.lines - 1} // a message ends in its buttons
		line += c.lines
		b.WriteString(c.full)
	}
	g := parseChat(m.pane)
	nobody := g.Kind == GroupChat && len(m.members(g.Name)) == 0
	switch {
	case nobody && b.Len() == 0:
		return dim.Render(nobodyHere)
	case nobody:
		b.WriteString("\n" + dim.Render(nobodyHere))
	case b.Len() == 0:
		return dim.Render(m.emptyLine(g))
	}
	return b.String()
}

// emptyLine is what a room with no messages says. A DM names the agent a message starts.
// A project room, or a group that has members, says who answers. An empty group says
// nobodyHere instead, from content.
func (m *tuiModel) emptyLine(g Chat) string {
	if g.Kind == DMChat {
		return "A message here starts " + g.Name + ". Press ? for the keys."
	}
	return "Nothing here yet. " + whoAnswers(m.cfg.Agents)
}

// tuiBlock is a message as drawn, in lines lines. Its body is drawn once; the rest again when
// how its buttons look, how many rows of them it has, or whether it follows its sender's
// previous message change.
type tuiBlock struct {
	body          []string
	full          string
	look, buttons int
	cont          bool
	lines         int
}

// How a message's buttons look: plain, dim, or, from 0, the index of the highlighted one.
// replyLook is plain buttons on the message the input line replies to, its border pink.
const (
	plainButtons = -1
	dimButtons   = -2
	replyLook    = -3
)

// newRule is the dim line w wide over the first message that came while the room was away.
func newRule(w int) string {
	label := " new "
	left := max(0, (w-lipgloss.Width(label))/2)
	return dim.Render(strings.Repeat("─", left) + label + strings.Repeat("─", max(0, w-left-lipgloss.Width(label))))
}

// follows reports whether msg comes from prev's sender, about the same project, within a few
// minutes: it draws without its own header, right under prev.
func follows(prev, msg tuiMsg) bool {
	return prev.from == msg.from && prev.tag == msg.tag && msg.at.Sub(prev.at) < 3*time.Minute
}

// bubbleText is how wide a message's text may be in a pane w wide: a bubble is at most three
// quarters of the pane, its borders and a space each side included.
func bubbleText(w int) int { return max(1, w*3/4-4) }

// drawMsg draws msg in a pane w wide, after a blank line unless it follows its sender's
// previous message (cont): the line it replies to, its body and its file in a rounded bubble
// shrink-wrapped to them, on the right for a person's message and on the left for others'. The
// bubble's top border says who sent it, about which project and when, unless cont. Its
// buttons, as look says, go under it. An error's border is red, and it turns pink while one of
// its buttons is highlighted or the input line replies to it.
func drawMsg(msg tuiMsg, body []string, look int, cont bool, w int) string {
	lines := body
	if msg.quote != "" {
		lines = append([]string{dim.Render("↩ " + msg.quote)}, body...)
	}
	if msg.file != "" {
		lines = slices.Clone(lines)
		for _, l := range strings.Split(wrapPath("📎 "+msg.file, bubbleText(w)), "\n") {
			lines = append(lines, dim.Render(l))
		}
	}
	head := ""
	if !cont {
		head = colorOf(msg.from).Render(msg.from) + " " + dim.Render(msg.tag+msg.at.Format("15:04"))
	}
	in := 0 // the text's width inside the bubble
	for _, l := range lines {
		in = max(in, lipgloss.Width(l))
	}
	if head != "" {
		in = max(in, lipgloss.Width(head)+2)
	}
	in = min(max(in, lipgloss.Width(msgActions)), bubbleText(w))
	edge, indent := border, ""
	switch {
	case isPerson(msg.from):
		edge, indent = yours, strings.Repeat(" ", max(0, w-in-4))
	case strings.HasPrefix(msg.text, "⚠"):
		edge = failed
	}
	if look >= 0 || look == replyLook {
		edge = focus
	}
	top := edge.Render("╭" + strings.Repeat("─", in+2) + "╮")
	if head != "" {
		head = ansi.Truncate(head, in-2, "…")
		left, right := 1, in-lipgloss.Width(head)-1
		if isPerson(msg.from) {
			left, right = right, left
		}
		top = edge.Render("╭"+strings.Repeat("─", left)) + " " + head + " " + edge.Render(strings.Repeat("─", right)+"╮")
	}
	var b strings.Builder
	if !cont {
		b.WriteString("\n")
	}
	b.WriteString(indent + top + "\n")
	for _, l := range lines {
		l = ansi.Truncate(l, in, "…")
		b.WriteString(indent + edge.Render("│") + " " + l + strings.Repeat(" ", in-lipgloss.Width(l)) + " " + edge.Render("│") + "\n")
	}
	bottom := edge.Render("╰" + strings.Repeat("─", in+2) + "╯")
	if pad := in - lipgloss.Width(msgActions); pad >= 0 { // the message's actions, at its bottom right
		bottom = edge.Render("╰"+strings.Repeat("─", pad+1)) + dim.Render(msgActions) + edge.Render("─╯")
	}
	b.WriteString(indent + bottom + "\n")
	if len(msg.buttons) > 0 {
		b.WriteString(indent + " " + buttonLine(msg.buttons, look) + "\n")
	}
	return b.String()
}

// msgActions are what a bubble's bottom border offers to do with its message: reply, copy and
// delete, each an icon to click with a space either side. 🗑 isn't one: terminals draw it two
// cells wide where lipgloss counts one, which would shift the border.
const (
	replyIcon, copyIcon, deleteIcon = " ↩ ", " 📋 ", " ✕ "
	msgActions                      = replyIcon + " " + copyIcon + " " + deleteIcon
)

// wrapPath breaks path after a "/" wherever it would pass w, so a file's name stays whole.
func wrapPath(path string, w int) string {
	var lines []string
	line := ""
	for _, part := range strings.SplitAfter(path, "/") {
		if line != "" && lipgloss.Width(line+part) > w {
			lines, line = append(lines, line), ""
		}
		line += part
	}
	return strings.Join(append(lines, line), "\n")
}

// buttonLine draws a message's buttons as look says.
func buttonLine(kb [][]Button, look int) string {
	var parts []string
	for _, row := range kb {
		for _, b := range row {
			parts = append(parts, buttonCell(b, len(parts), look))
		}
	}
	return strings.Join(parts, " ")
}

// panelButtons draws the panel's buttons as look says: a row to a line, and a row wider than w
// on as many lines as it takes.
func panelButtons(kb [][]Button, look, w int) []string {
	var lines []string
	i := 0
	for _, row := range kb {
		line := ""
		for _, b := range row {
			cell := buttonCell(b, i, look)
			if line != "" && lipgloss.Width(line)+1+lipgloss.Width(cell) > w {
				lines, line = append(lines, line), ""
			}
			if line != "" {
				line += " "
			}
			line += cell
			i++
		}
		lines = append(lines, line)
	}
	return lines
}

// buttonCell draws button b, the i-th across its message's rows, as look says.
func buttonCell(b Button, i, look int) string {
	style := lipgloss.NewStyle()
	switch {
	case look == dimButtons:
		style = dim
	case i == look:
		style = highlight
	}
	return style.Render("[" + b.Label + "]")
}

func (m *tuiModel) View() string {
	if m.w <= 0 || m.h <= 0 {
		return ""
	}
	m.layout() // the input line grows and shrinks with what's typed
	rows := m.rows()
	body := max(1, m.h-bars)
	pw := m.panelWidth()
	left, right := m.sidebar(rows, body), m.main(m.w-m.listW()-pw, body)
	lines := make([]string, 0, m.h)
	lines = append(lines, ansi.Truncate(m.titleBar(rows), m.w, "…"))
	var side []string
	if pw > 0 {
		side = m.panelBox(pw, body)
	}
	for i := range body {
		line := left[i] + right[i]
		if pw > 0 {
			line += side[i]
		}
		lines = append(lines, line)
	}
	lines = append(lines, ansi.Truncate(keyBar(m.keys(), m.w), m.w, "…"))
	m.drawn = lines[:min(len(lines), m.h)]
	return strings.Join(m.drawn, "\n")
}

var (
	brand    = fg("212").Bold(true)
	border   = fg("240")
	yours    = fg("61") // a person's bubble
	focus    = fg("212")
	failed   = fg("203") // an error's bubble
	keyStyle = fg("250")
)

// titleBar is the app's name, then what needs a look, each in its rooms' colour: the agents at
// work, the rooms waiting on you and the unread messages, each left out while it's 0. Then the
// open room.
func (m *tuiModel) titleBar(rows [3][]tuiRow) string {
	waiting, unread := 0, 0
	for _, section := range rows {
		for _, r := range section {
			if r.state == roomWaiting {
				waiting++
			}
			unread += r.unread
		}
	}
	var counts []string
	for _, c := range []struct {
		n     int
		what  string
		state roomState
	}{{len(m.snap.working), "working", roomWorking}, {waiting, "waiting", roomWaiting}, {unread, "unread", roomUnread}} {
		if c.n > 0 {
			counts = append(counts, roomLooks[c.state].style.Render(fmt.Sprintf("%d %s", c.n, c.what)))
		}
	}
	bar := brand.Render("agentroom") + "  "
	if len(counts) > 0 {
		bar += strings.Join(counts, dim.Render(" · ")) + "  "
	}
	return bar + dim.Render("│") + "  " + parseChat(m.pane).Name
}

// sidebar is the room list, h lines: a box per section, BOTS and GROUPS as tall as their rooms
// and PROJECTS the rest. A section with more rooms than its box shows the open one.
func (m *tuiModel) sidebar(rows [3][]tuiRow, h int) []string {
	heights, now := sectionHeights([3]int{len(rows[0]), len(rows[1]), len(rows[2])}, h), time.Now()
	var out []string
	m.roomAt = []string{""} // the title bar
	for i, title := range []string{"BOTS", "GROUPS", "PROJECTS"} {
		var lines []string
		if i == 1 && len(m.sections[1]) == 0 {
			lines = append(lines, dim.Render(" n: new group"))
		}
		shown, from := heights[i]-2, 0
		want := m.pane
		if m.filter.query != "" && m.filter.mark != "" {
			want = m.filter.mark
		}
		if sel := slices.IndexFunc(rows[i], func(r tuiRow) bool { return r.key == want }); sel >= shown {
			from = min(sel-shown+1, len(rows[i])-shown)
		}
		at := make([]string, heights[i]) // under the box's top border, a row a line
		for _, r := range rows[i][from:min(len(rows[i]), from+shown)] {
			if 1+len(lines) < len(at)-1 {
				at[1+len(lines)] = r.key
			}
			look := rowPlain
			switch {
			case m.filter.query != "" && r.key == m.filter.mark:
				look = rowSelected
			case r.key == m.pane:
				look = rowOpen
				if m.mode == navigating {
					look = rowSelected
				}
			}
			lines = append(lines, r.draw(m.listW()-2, look, now))
		}
		out = append(out, box(title, lines, m.listW(), heights[i], border)...)
		m.roomAt = append(m.roomAt, at...)
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", m.listW()))
	}
	return out[:h]
}

// sectionHeights splits h lines among the room list's boxes, whose sections hold n rooms:
// each box as tall as its rooms, at least one, the tallest giving way first when they don't
// fit, and PROJECTS taking what's left.
func sectionHeights(n [3]int, h int) [3]int {
	rows := [3]int{max(1, n[0]), max(1, n[1]), max(1, n[2])}
	for avail := h - 6; rows[0]+rows[1]+rows[2] > avail; {
		i := 0
		for j := range rows {
			if rows[j] > rows[i] {
				i = j
			}
		}
		if rows[i] == 1 {
			break
		}
		rows[i]--
	}
	rows[2] = max(1, h-6-rows[0]-rows[1])
	return [3]int{rows[0] + 2, rows[1] + 2, rows[2] + 2}
}

// box draws lines in a rounded box w wide and h tall, its title set into the top border. A line
// too wide is cut, and missing lines are blank.
func box(title string, lines []string, w, h int, edge lipgloss.Style) []string {
	in := max(0, w-2)
	if title != "" {
		title = " " + ansi.Truncate(title, max(0, in-2), "…") + " "
	}
	if lipgloss.Width(title) > in {
		title = ""
	}
	out := []string{edge.Render("╭") + fg("244").Render(title) + edge.Render(strings.Repeat("─", in-lipgloss.Width(title))+"╮")}
	side := edge.Render("│")
	for i := range max(0, h-2) {
		line := ""
		if i < len(lines) {
			line = ansi.Truncate(lines[i], in, "")
		}
		out = append(out, side+line+strings.Repeat(" ", in-lipgloss.Width(line))+side)
	}
	return append(out, edge.Render("╰"+strings.Repeat("─", in)+"╯"))
}

// roomState is what a room's row says at a glance. A room shows the most urgent state that
// holds: working, then waiting, then unread.
type roomState int

const (
	roomIdle    roomState = iota
	roomUnread            // messages came since it was last on screen
	roomWaiting           // its newest message has buttons nobody tapped: it waits on you
	roomWorking           // an agent's turn answers there; in a DM, while its agent works anywhere
)

// roomLooks draws each state: the frames its glyph moves through, one per 400ms, in
// claude-monitor's status colours. A working room's dot pulses.
var roomLooks = [...]struct {
	frames []string
	style  lipgloss.Style
}{
	roomIdle:    {[]string{"○"}, fg("244")},
	roomUnread:  {[]string{"●"}, fg("39")},
	roomWaiting: {[]string{"?"}, fg("208")},
	roomWorking: {[]string{"·", "•", "●", "•"}, fg("42")},
}

func (s roomState) glyph(now time.Time) string {
	f := roomLooks[s].frames
	return f[now.UnixMilli()/400%int64(len(f))]
}

// tuiRow is a room's line in the room list.
type tuiRow struct {
	key, name string
	state     roomState
	unread    int       // messages from others since it was last on screen
	last      time.Time // when its newest message came; zero for none
	noodle    bool      // a Noodle loop runs in the project
}

// rows are the room list's rows, section by section. A find keeps the rooms whose names
// contain the query, and leaves a section with no match empty of rooms.
func (m *tuiModel) rows() [3][]tuiRow {
	q := strings.ToLower(m.filter.query)
	var out [3][]tuiRow
	for i, keys := range m.sections {
		for _, key := range keys {
			r := m.row(key)
			if q != "" && !strings.Contains(strings.ToLower(r.name), q) {
				continue
			}
			out[i] = append(out[i], r)
		}
	}
	return out
}

func (m *tuiModel) row(key string) tuiRow {
	c := parseChat(key)
	r := tuiRow{key: key, name: c.Name, unread: m.snap.counts[key] - m.snap.seen[key]}
	working := m.snap.busy[key]
	switch c.Kind {
	case ProjectChat:
		r.noodle = m.loops.Running(key)
	case DMChat:
		_, working = m.snap.working[c.Name] // its bot is busy wherever its turn runs
	}
	var newest *tuiMsg
	if i, ok := m.snap.last[key]; ok {
		newest = &m.snap.msgs[i]
		r.last = newest.at
	}
	switch {
	case working:
		r.state = roomWorking
	case newest != nil && len(newest.buttons) > 0 && !newest.tapped:
		r.state = roomWaiting
	case r.unread > 0:
		r.state = roomUnread
	}
	return r
}

const colW = 4 // the room list's right column: "99+", "now", "17s", "6m", "3h", "2d"

// column is what r's right column says: how many messages came since it was on screen, else
// how long ago its newest one came.
func (r tuiRow) column(now time.Time) string {
	switch {
	case r.unread > 99:
		return "99+"
	case r.unread > 0:
		return strconv.Itoa(r.unread)
	case r.last.IsZero():
		return ""
	}
	return age(now.Sub(r.last))
}

// age is d as claude-monitor shows it: now, 17s, 6m, 3h, 2d.
func age(d time.Duration) string {
	switch {
	case d < 10*time.Second:
		return "now"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// rowLook is how a room's row shows it's the open room: not at all, reversed while the room
// list has the keys, or its name underlined while the room has them.
type rowLook int

const (
	rowPlain rowLook = iota
	rowSelected
	rowOpen
)

// draw draws r w wide, as look says: its glyph, its name, 🍜 while a Noodle loop runs, and the
// right column. The name gives way, so the column never moves. Unread, the name and the count
// are bold.
func (r tuiRow) draw(w int, look rowLook, now time.Time) string {
	tail := ""
	if r.noodle {
		tail = " 🍜"
	}
	right := fmt.Sprintf(" %*s ", colW, ansi.Truncate(r.column(now), colW, ""))
	nameW := max(0, w-3-lipgloss.Width(tail)-colW-2)
	name := ansi.Truncate(r.name, nameW, "…")
	pad := strings.Repeat(" ", nameW-lipgloss.Width(name))
	glyph := r.state.glyph(now)
	if look == rowSelected {
		return highlight.Render(" " + glyph + " " + name + pad + tail + right)
	}
	text, col := lipgloss.NewStyle(), dim
	if r.unread > 0 {
		text, col = bold, bold
	}
	if look == rowOpen {
		text = text.Underline(true)
	}
	return " " + roomLooks[r.state].style.Render(glyph) + " " + text.Render(name) + pad + tail + col.Render(right)
}

// header is the open room's name and, to draw dim under it, what it is and where its agents
// work, then whether Noodle runs for that project ("" for a room in the workspace).
func (m *tuiModel) header() (place, noodle string) {
	c := parseChat(m.pane)
	what := "project"
	switch c.Kind {
	case DMChat:
		what = "private chat · a message starts " + c.Name
	case GroupChat:
		members := m.snap.members[c.Name]
		who := strings.Join(members, ", ")
		if who == "" {
			who = "nobody yet"
		}
		what = "group: " + who
	}
	project := m.snap.project(m.pane)
	return what + " · works in " + cmp(project, "the workspace"), m.noodleLine(project)
}

// noodleLine says whether Noodle runs for project, green since when it started or dim stopped,
// and what b does about it. It's "" for no project.
func (m *tuiModel) noodleLine(project string) string {
	if project == "" {
		return ""
	}
	since, running := m.loops.Since(project)
	if !running {
		return dim.Render("noodle: stopped") + "   " + keyStyle.Render("b") + dim.Render(" start")
	}
	at := since.Format("15:04")
	if day := "2006-01-02"; since.Format(day) != time.Now().Format(day) {
		at = since.Format("Jan 2 15:04")
	}
	return fg("42").Render("noodle: running · since "+at) + "   " + keyStyle.Render("b") + dim.Render(" stop")
}

// tuiKey is a key and what it does, for the key bar. When the bar doesn't fit, the keys of the
// highest rank give way first.
type tuiKey struct {
	key, does string
	rank      int
}

// keys are the keys that work now.
func (m *tuiModel) keys() []tuiKey {
	_, handles, _ := m.mention()
	panel := m.snap.panel
	switch {
	case m.confirm.do != nil:
		return []tuiKey{{"y", m.confirm.yes, 0}, {"any other key", "cancels", 0}}
	case m.mode == typing && m.finding == findRooms:
		return []tuiKey{{"↑↓", "choose", 0}, {"enter", "open", 0}, {"esc", "cancel", 0}}
	case m.mode == typing && m.finding == findText:
		return []tuiKey{{"enter", "find", 0}, {"esc", "cancel", 0}}
	case m.mode == typing && len(handles) > 0 && m.prompt.cmd != "":
		return []tuiKey{{"enter", "pick", 0}, {"tab/shift+tab", "choose", 0}, {"esc", "cancel", 0}}
	case m.mode == typing && len(handles) > 0:
		return []tuiKey{{"enter", "pick", 0}, {"tab/shift+tab", "choose", 0}, {"esc", "close the list", 0}}
	case m.mode == typing && m.prompt.cmd != "":
		return []tuiKey{{"enter", "send", 0}, {"esc", "cancel", 0}}
	case m.mode == typing && m.reply != 0:
		return []tuiKey{{"enter", "send the reply", 0}, {"esc", "don't reply", 0}, {"ctrl+enter", "new line", 1},
			{"@", "an agent", 1}, {"pgup/pgdn", "scroll", 2}, {"ctrl+c", "quit", 1}}
	case m.mode == typing:
		return []tuiKey{{"enter", "send", 0}, {"ctrl+enter", "new line", 1}, {"@", "an agent", 1}, {"esc", "back", 0},
			{"pgup/pgdn", "scroll", 2}, {"ctrl+c", "quit", 1}}
	case m.mode == choosing && m.button.msg == panel.id && m.button.i < picks(panel):
		return []tuiKey{{"↑/↓", "choose", 0}, {"enter", "open", 0}, {"esc", "back", 0}, {"space", "type", 2}, {"x", "close panel", 0},
			{"shift+tab", "room", 1}}
	case m.mode == choosing && panel.id != 0:
		return []tuiKey{{"←/→", "choose", 0}, {"enter", "tap", 0}, {"↑/↓", "other row", 1}, {"esc", "back", 0},
			{"x", "close panel", 0}, {"space", "type", 2}, {"shift+tab", "room", 1}}
	case m.mode == choosing:
		return []tuiKey{{"←/→", "choose", 0}, {"enter", "tap", 0}, {"↑/↓", "other message", 1}, {"esc", "back", 0}}
	case m.mode == inRoom:
		keys := []tuiKey{{"enter", "type", 0}, {"esc", "back", 0}}
		if m.sel.on {
			keys = []tuiKey{{"y", "copy", 0}, {"esc", "unselect", 0}, {"enter", "type", 0}}
		}
		if panel.id != 0 {
			keys = append(keys, tuiKey{"x", "close panel", 0})
			does := "room"
			if m.roomKeys {
				does = "panel"
			}
			keys = append(keys, tuiKey{"shift+tab", does, 1})
		}
		if (panel.id != 0 && len(panelRows(panel)) > 0) || (panel.id == 0 && len(m.withButtons()) > 0) {
			keys = append(keys, tuiKey{"tab", "buttons", 1})
		}
		if parseChat(m.pane).Kind == GroupChat {
			keys = append(keys, tuiKey{"i", "invite", 1}, tuiKey{"m", "members", 1})
		}
		if m.newestFile() != "" {
			keys = append(keys, tuiKey{"o", "open file", 2})
		}
		for _, k := range tuiMenu {
			keys = append(keys, tuiKey{string(k.key), k.label, 1})
		}
		keys = append(keys, tuiKey{"s", "stop", 1})
		return append(keys, tuiKey{"↑↓", "scroll", 3}, tuiKey{"pgup/pgdn", "scroll", 4},
			tuiKey{"?", "help", 2}, tuiKey{"q", "close", 3}, tuiKey{"f", "find", 6})
	}
	keys := []tuiKey{{"↑↓", "move", 0}, {"enter", "room", 0}}
	if panel.id != 0 {
		keys = append(keys, tuiKey{"x", "close panel", 0})
	}
	keys = append(keys, tuiKey{"n", "new group", 3})
	if parseChat(m.pane).Kind == GroupChat {
		keys = append(keys, tuiKey{"e", "rename", 3}, tuiKey{"d", "delete", 3})
	}
	return append(keys, tuiKey{"r", "refresh", 5}, tuiKey{"pgup/pgdn", "scroll", 4}, tuiKey{"?", "help", 1}, tuiKey{"q", "close", 1}, tuiKey{"f", "find", 6})
}

// keyBar draws keys as claude-monitor's help line, "key does • key does", in w cells. While it
// doesn't fit, the last key of the highest rank gives way.
func keyBar(keys []tuiKey, w int) string {
	width := func() int {
		n := 3 * (len(keys) - 1)
		for _, k := range keys {
			n += lipgloss.Width(k.key) + 1 + lipgloss.Width(k.does)
		}
		return n
	}
	for len(keys) > 1 && width() > w {
		drop := len(keys) - 1
		for i, k := range keys {
			if k.rank >= keys[drop].rank {
				drop = i
			}
		}
		keys = slices.Delete(slices.Clone(keys), drop, drop+1)
	}
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = keyStyle.Render(k.key) + dim.Render(" "+k.does)
	}
	return strings.Join(parts, dim.Render(" • "))
}

// panelBox draws the panel w wide and h tall: its title and how to close it in the top border,
// its answer, and under a rule its footer buttons. Parts carry their buttons in the answer,
// so they take no footer and no rule. Its border is pink while it has the keys.
func (m *tuiModel) panelBox(w, h int) []string {
	p := m.snap.panel
	edge, look := border, plainButtons
	if m.panelHasKeys() {
		edge = focus
	}
	if m.mode == choosing && m.button.msg == p.id && m.button.i >= picks(p) {
		look = m.button.i - picks(p)
	}
	var lines []string
	for _, l := range strings.Split(m.side.View(), "\n") {
		lines = append(lines, " "+l)
	}
	rule := len(lines) + 1
	var buttons []string
	if len(p.parts) == 0 {
		buttons = panelButtons(p.buttons, look, m.side.Width)
	}
	if len(buttons) > 0 {
		lines = append(lines, "")
		for _, l := range buttons {
			lines = append(lines, " "+l)
		}
	}
	out := box(m.snap.title+" ─ x close", lines, w, h, edge)
	if len(buttons) > 0 && rule < len(out)-1 {
		out[rule] = edge.Render("├" + strings.Repeat("─", max(0, w-2)) + "┤")
	}
	return out
}

// main is the open room's box, the status line and the input's box, w wide and h tall. On a
// narrow screen the panel takes the room's box's place.
func (m *tuiModel) main(w, h int) []string {
	status := dim.Render(m.snap.status)
	if _, handles, first := m.mention(); m.mode == typing && len(handles) > 0 {
		status = m.mentionList(handles, first)
	} else if m.confirm.do != nil {
		status = bold.Render(m.confirm.question)
	} else if m.snap.status == "" && len(m.snap.working) > 0 {
		var w []string
		for a, since := range m.snap.working {
			d := time.Since(since).Round(time.Second)
			w = append(w, fmt.Sprintf("%s is working… %d:%02d", a, int(d.Minutes()), int(d.Seconds())%60))
		}
		sort.Strings(w)
		status = dim.Render(strings.Join(w, " · "))
	}
	room, edge := border, border // the box that has the keys is pink
	switch {
	case m.mode == typing:
		edge = focus
	case m.roomHasKeys():
		room = focus
	}
	var out []string
	if m.over > 0 {
		out = m.panelBox(w, m.over)
	}
	place, noodle := m.header()
	lines := []string{" " + dim.Render(place), " " + noodle, ""}
	for i, l := range strings.Split(m.view.View(), "\n") {
		if from, to := m.sel.cols(m.view.YOffset+i, m.view.Width); from < to {
			l = reverse(l, from, to)
		}
		lines = append(lines, " "+l)
	}
	chat := box(bold.Render(parseChat(m.pane).Name), lines, w, max(3, h-m.inputRows()-m.over), room)
	if len(chat) > chatHead+1 {
		chat[chatHead] = room.Render("├" + strings.Repeat("─", max(0, w-2)) + "┤")
	}
	out = append(out, chat...)
	title := ""
	if q, ok := m.byID(m.reply); ok {
		title = "↩ " + q.from + ": " + firstLine(q.text)
	}
	out = append(out, ansi.Truncate(" "+status, w, "…")+strings.Repeat(" ", max(0, w-1-lipgloss.Width(status))))
	var in []string
	for _, l := range strings.Split(m.input.View(), "\n") {
		in = append(in, " "+l)
	}
	return append(out, box(title, in, w, 2+m.input.Height(), edge)...)
}
