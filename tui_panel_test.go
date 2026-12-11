package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// panel is the panel's title and text, both "" while there's none.
func (h *tuiHarness) panel() (title, text string) {
	h.ui.mu.Lock()
	defer h.ui.mu.Unlock()
	if h.ui.panel == nil {
		return "", ""
	}
	return h.ui.panel.title, h.ui.panel.msg.text
}

// panelButtons are the panel's buttons' labels, across their rows.
func (h *tuiHarness) panelButtons() []string {
	h.ui.mu.Lock()
	defer h.ui.mu.Unlock()
	var labels []string
	if h.ui.panel != nil {
		for _, row := range h.ui.panel.msg.buttons {
			for _, b := range row {
				labels = append(labels, b.Label)
			}
		}
	}
	return labels
}

// waitPanel fails unless the panel is titled title and shows want within 5s.
func (h *tuiHarness) waitPanel(t *testing.T, title, want string) {
	t.Helper()
	waitFor(t, "the panel "+title+" to show "+want, func() bool {
		got, text := h.panel()
		return got == title && strings.Contains(text, want)
	})
}

// panelList is what the panel lists, an entry's label after "· ", a heading's alone.
func (h *tuiHarness) panelList() []string {
	h.ui.mu.Lock()
	defer h.ui.mu.Unlock()
	var got []string
	if h.ui.panel != nil {
		for _, e := range h.ui.panel.msg.list {
			if e.Data != "" {
				got = append(got, "· "+e.Label)
			} else {
				got = append(got, e.Label)
			}
		}
	}
	return got
}

// sayAndShow types text into pane and waits until the panel titled title shows want. Neither
// the typed line nor its answer may show in a room.
func (h *tuiHarness) sayAndShow(t *testing.T, pane, text, title, want string) {
	t.Helper()
	before := h.said(pane)
	h.ui.say(pane, text)
	h.waitPanel(t, title, want)
	if got := h.said(pane); got != before {
		t.Errorf("%s left a message in %s:\n%s", text, pane, strings.TrimPrefix(got, before))
	}
}

// returnIDs seeds item 1, a plan waiting for approval with its TRD, and item 2, another.
func (h *tuiHarness) returnIDs(t *testing.T) {
	seedItems(t, h.room.cfg.WorkspaceRoot,
		seed{title: "Return IDs", kind: "feature", plan: "# Return IDs\n\n## Plan\n1. Add id to both responses.\n",
			trd: "# TRD: #1 Return IDs\n\n## Compatibility\nAdditive field.\n"},
		seed{title: "Export CSV", kind: "feature", plan: "# Export CSV\n\n## Plan\n1. Add a CSV button.\n"})
}

// The commands that show a list or a plan answer in the panel, titled by what it shows: neither
// they nor their answers are in the room or its transcript, and a plan shown there isn't
// announced, so the room still gets its card.
func TestTUIListCommandsShowInThePanel(t *testing.T) {
	h := newTUIHarness(t)
	h.returnIDs(t)
	h.goTo(t, "proj")
	for _, c := range []struct{ text, title, want string }{
		{"/todos", "todos · proj", "📋 Backlog for proj"},
		{"/plans", "plans · proj", "🗂 Plans in proj · 2 waiting for approval:"},
		{"/plans 1", "plan #1", "📋 Plan for #1 Return IDs (.backlog/items/0001-return-ids/plan.md)\n1. Add id to both responses."},
		{"/plans detail 1", "plan #1 docs", "Add id to both responses.\n\n---\n\n📐 **TRD** · .backlog/items/0001-return-ids/trd.md\n\n# TRD: #1 Return IDs"},
		{"/plans 9", "plans", "📋 No item 9 in the backlog."},
		{"/where", "where · proj", "📂 This room is proj."},
		{"/projects", "projects", "📁 Projects in"},
	} {
		h.sayAndShow(t, "proj", c.text, c.title, c.want)
		want := map[string]string{
			"/todos":   "Awaiting approval|· 1. Return IDs #feature|· 2. Export CSV #feature",
			"/plans":   "· #1 Return IDs|· #2 Export CSV",
			"/plans 1": "· 📄 Plan · .backlog/items/0001-return-ids/plan.md|· 📐 TRD · .backlog/items/0001-return-ids/trd.md",
		}[c.text]
		if got := strings.Join(h.panelList(), "|"); got != want {
			t.Errorf("%s lists %q, want %q", c.text, got, want)
		}
	}
	if got := h.panelButtons(); strings.Join(got, " ") != "▶ other ▶ proj" {
		t.Errorf("/projects' buttons in the panel: %q", got)
	}
	h.sayAndShow(t, "proj", "/plans 1", "plan #1", "Approve to let Noodle build it.")
	if got := h.panelButtons(); len(got) < 2 || got[0] != "✅ Approve plan" || got[1] != "✏ Change" {
		t.Errorf("plan #1's buttons in the panel: %q", got)
	}
	h.goTo(t, "dm:product")
	h.sayAndShow(t, "dm:product", "/todos", "todos · workspace", "📋 Backlog for the workspace")
	for _, e := range h.room.state.Transcript() {
		t.Errorf("the transcript holds %s's %q in %s", e.Author, e.Text, e.Project)
	}
	if readLines(h.room.announcedPath())["1"] {
		t.Error("a plan shown in the panel counts as announced")
	}
	h.goTo(t, "proj")
	if s := h.screen(); !strings.Contains(s, "todos · workspace ─ x close") || !strings.Contains(s, "Backlog for the workspace") {
		t.Errorf("the panel on screen:\n%s", s)
	}
}

// t, p, a, w, c and r show in the panel.
func TestTUIMenuLettersSendTheirCommandsInARoom(t *testing.T) {
	for _, c := range []struct {
		key                rune
		cmd, title, answer string // title is "" for an answer in the room
	}{
		{'t', "/todos", "todos · proj", "The proj backlog has no items"},
		{'p', "/plans", "plans · proj", "No plan in proj yet"},
		{'a', "/projects", "projects", "Projects in"},
		{'w', "/where", "where · proj", "This room is proj."},
		{'c', "/prd", "PRDs", "No PRDs yet"},
		{'r', "/routines", "routines", "No routines."},
	} {
		t.Run(string(c.key), func(t *testing.T) {
			h := newTUIHarness(t)
			h.goTo(t, "proj")
			h.press(enter, letter(c.key))
			if c.title == "" {
				if s := h.waitFor(t, c.answer); !strings.Contains(s, c.cmd+" ") {
					t.Errorf("%c didn't send %s into the room:\n%s", c.key, c.cmd, s)
				}
				return
			}
			h.waitPanel(t, c.title, c.answer)
			if s := h.screen(); h.said("proj") != "" || !strings.Contains(s, c.title+" ─ x close") || !strings.Contains(s, c.answer) {
				t.Errorf("%c: proj holds %q; the screen:\n%s", c.key, h.said("proj"), s)
			}
		})
	}
}

// The key that opened the panel closes it, including while its list has the keys.
// A different panel key still replaces it.
func TestTUISamePanelKeyClosesIt(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, letter('t'))
	h.waitPanel(t, "todos · proj", "The proj backlog has no items")
	h.press(letter('t'))
	if title, _ := h.panel(); title != "" {
		t.Fatalf("t again left %q open", title)
	}
	h.press(letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	h.press(letter('p'))
	h.waitPanel(t, "plans · proj", "No plan in proj yet")
	h.press(letter('p'))
	if title, _ := h.panel(); title != "" {
		t.Fatalf("p again left %q open", title)
	}
	h.press(letter('?'))
	h.waitPanel(t, "keys", "Keys in a room")
	h.press(letter('?'))
	if title, _ := h.panel(); title != "" {
		t.Fatalf("? again left %q open", title)
	}

	h.returnIDs(t)
	h.press(letter('t'))
	h.waitPanel(t, "todos · proj", "Backlog for proj")
	waitFor(t, "the list to take the keys", func() bool { return strings.Contains(h.screen(), "› 1. Return IDs #feature") })
	if h.m.mode != choosing {
		t.Fatalf("the todo list left the keys in %v", h.m.mode)
	}
	h.press(letter('t'))
	if title, _ := h.panel(); title != "" || h.m.mode != inRoom {
		t.Fatalf("t again left %q open in %v", title, h.m.mode)
	}
}

// A plan opens on its steps, not scrolled down to the plan file. A doc with no "## Plan"
// section says so on that first screen. Neither case pages up.
func TestTUIPlanOpensAtTheTop(t *testing.T) {
	h := newTUIHarness(t)
	var steps strings.Builder
	steps.WriteString("# Ledger\n\n## Plan\n1. Ship the ledger.\n")
	for i := 2; i <= 40; i++ {
		fmt.Fprintf(&steps, "%d. Filler step %d.\n", i, i)
	}
	seedItems(t, h.room.cfg.WorkspaceRoot,
		seed{title: "Ledger", kind: "feature", plan: steps.String()},
		seed{title: "Notes", kind: "feature", plan: "# Notes\n\nThis explains the work in prose.\nIt never reaches a plan section.\n"},
	)
	h.goTo(t, "proj")
	h.typeLine("/plans 1")
	waitFor(t, "the step on the first screen", func() bool { return strings.Contains(h.screen(), "Ship the ledger") })
	h.typeLine("/plans 2")
	waitFor(t, "the missing section on the first screen", func() bool {
		return strings.Contains(h.screen(), `No "## Plan" section`)
	})
}

// Tab in the panel picks its buttons. A tap's outcome is the room's history; the panel then
// shows how things stand.
func TestTUIApprovingAPlanInThePanel(t *testing.T) {
	h := newTUIHarness(t)
	h.returnIDs(t)
	h.goTo(t, "proj")
	h.typeLine("/plans 1")
	h.waitPanel(t, "plan #1", "Approve to let Noodle build it.")
	h.press(tab, arrow(tea.KeyDown), arrow(tea.KeyDown)) // past the plan and the TRD to open
	if s := h.screen(); !strings.Contains(s, "←/→ choose • enter tap • ↑/↓ other row • esc back • x close panel") {
		t.Fatalf("Tab with the panel open:\n%s", s)
	}
	h.press(enter)
	h.waitIn(t, "proj", "product: ✅ Plan #1 approved by "+h.ui.user+". Noodle picks it up on its next cycle.")
	h.waitPanel(t, "plan #1", "✅ Approved: Noodle builds it on its next cycle.")
	if got := h.panelButtons(); len(got) != 2 || got[0] != "📄 Docs" || got[1] != "🚫 Cancel" {
		t.Errorf("the approved plan's buttons: %q", got)
	}
	if e := h.room.state.Transcript(); len(e) != 1 || !strings.HasPrefix(e[0].Text, "✅ Plan #1 approved") {
		t.Errorf("the transcript: %+v", e)
	}

	h.typeLine("/plans 2")
	h.waitPanel(t, "plan #2", "Approve to let Noodle build it.")
	h.press(tab, arrow(tea.KeyDown), arrow(tea.KeyRight), enter) // past the plan to open
	h.waitIn(t, "proj", "product: ✏ "+h.ui.user+" wants changes to plan #2.")
	waitFor(t, "plan #2 shown again", func() bool { return len(h.panelButtons()) > 0 && h.panelButtons()[0] == "✅ Approve plan" })
	if readLines(h.room.announcedPath())["2"] {
		t.Error("showing plan #2 again after Change counts as announcing it, so its revision wouldn't be")
	}
	if heard := h.heard("proj"); strings.Contains(heard, "📋 Plan for") {
		t.Errorf("a plan card landed in the room:\n%s", heard)
	}
}

// x closes the panel from the room list and from a room; Esc still goes back one step. While
// writing, x is an x.
func TestTUIXClosesThePanel(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(letter('x'))
	if got := h.notice(); got != "" {
		t.Errorf("x with no panel said %q", got)
	}
	h.press(enter, letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	if s := h.screen(); !strings.Contains(s, "enter type • esc back • x close panel") {
		t.Errorf("a room's keys with the panel open:\n%s", s)
	}
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if lines := strings.Split(h.screen(), "\n"); !strings.Contains(lines[len(lines)-1], "x close panel") {
		t.Errorf("a room's key bar at 100 columns leaves out x:\n%s", lines[len(lines)-1])
	}
	h.press(escape)
	if s := h.screen(); h.m.mode != navigating || !strings.Contains(s, "projects ─ x close") || !strings.Contains(s, "enter room • x close panel") {
		t.Fatalf("Esc should go back to the room list, the panel still open:\n%s", s)
	}
	h.press(letter('x'))
	if title, _ := h.panel(); title != "" || h.m.mode != navigating {
		t.Fatalf("x in the room list left the panel %q", title)
	}
	h.press(enter, letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	h.press(letter('x'))
	if title, _ := h.panel(); title != "" || h.m.mode != inRoom || strings.Contains(h.screen(), "x close panel") {
		t.Fatalf("x in the room left the panel %q:\n%s", title, h.screen())
	}
	h.press(letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	h.press(tab, letter('x'))
	if title, _ := h.panel(); title != "" || h.m.mode != inRoom {
		t.Fatalf("x while choosing left the panel %q, mode %v", title, h.m.mode)
	}
	h.press(letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	h.press(enter, letter('x'))
	if title, _ := h.panel(); title != "projects" || h.m.input.Value() != "x" {
		t.Errorf("x while writing: the panel is %q, the line holds %q", title, h.m.input.Value())
	}
}

// A chat sent with the panel open is a new message. Enter writes it beside the panel.
// Space writes it while a list has the keys. Neither one is a reply.
func TestTUIAChatSendsWhileThePanelIsOpen(t *testing.T) {
	h := newTUIHarness(t)
	h.returnIDs(t)
	h.goTo(t, "proj")
	h.m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	h.press(enter, letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	h.press(enter)
	h.write("plain chat")
	h.press(enter)
	h.waitFor(t, "plain chat")
	if title, _ := h.panel(); title != "projects" {
		t.Fatalf("the projects panel is %q", title)
	}
	chatText(t, h, "plain chat")

	h.press(letter('t'))
	h.waitPanel(t, "todos · proj", "Backlog for proj")
	waitFor(t, "the list to take the keys", func() bool { return strings.Contains(h.screen(), "enter open") })
	h.press(tea.KeyMsg{Type: tea.KeySpace})
	if h.m.mode != typing || h.m.reply != 0 {
		t.Fatalf("space with the list open: mode %v, reply %d", h.m.mode, h.m.reply)
	}
	h.write("second chat")
	h.press(enter)
	h.waitFor(t, "second chat")
	if title, _ := h.panel(); title != "todos · proj" {
		t.Fatalf("the todos panel is %q", title)
	}
	chatText(t, h, "second chat")
}

// Shift+tab gives the open room the keys while the panel stays open. Messages scroll, and a
// room key runs. Shift+tab again gives a list the keys back.
func TestTUIShiftTabGivesTheRoomTheKeys(t *testing.T) {
	h := newTUIHarness(t)
	h.returnIDs(t)
	ctx := context.Background()
	h.goTo(t, "proj")
	h.m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	h.press(enter)
	for i := range 40 {
		h.ui.Post(ctx, Post{Project: "proj", Text: fmt.Sprintf("filler %d", i)})
	}
	h.screen()
	at := h.m.view.YOffset
	if at == 0 {
		t.Fatalf("the room fits without scrolling: %d lines in %d", h.m.view.TotalLineCount(), h.m.view.Height)
	}
	h.press(letter('t'))
	h.waitPanel(t, "todos · proj", "Backlog for proj")
	waitFor(t, "the list to take the keys", func() bool { return strings.Contains(h.screen(), "shift+tab room") })
	if h.m.mode != choosing {
		t.Fatalf("the list left mode %v", h.m.mode)
	}
	h.press(arrow(tea.KeyUp))
	if h.m.view.YOffset != at {
		t.Fatalf("↑ scrolled the room while the panel has the keys: %d to %d", at, h.m.view.YOffset)
	}
	h.press(letter('w'))
	if title, _ := h.panel(); title != "todos · proj" {
		t.Fatalf("w ran while the panel has the keys and left %q", title)
	}
	h.press(tea.KeyMsg{Type: tea.KeyShiftTab})
	if title, _ := h.panel(); title != "todos · proj" || h.m.mode != inRoom {
		t.Fatalf("shift+tab left the panel %q in mode %v", title, h.m.mode)
	}
	if s := h.screen(); !strings.Contains(s, "shift+tab panel") {
		t.Fatalf("the room's keys:\n%s", s)
	}
	h.press(arrow(tea.KeyUp))
	if h.m.view.YOffset >= at {
		t.Fatalf("↑ didn't scroll the room: %d to %d", at, h.m.view.YOffset)
	}
	scrolled := h.m.view.YOffset
	h.press(tea.KeyMsg{Type: tea.KeyPgUp})
	if h.m.view.YOffset >= scrolled {
		t.Fatalf("pgup didn't scroll the room: %d to %d", scrolled, h.m.view.YOffset)
	}
	h.press(tea.KeyMsg{Type: tea.KeyShiftTab})
	if h.m.mode != choosing {
		t.Fatalf("shift+tab back left mode %v", h.m.mode)
	}
	if s := h.screen(); !strings.Contains(s, "shift+tab room") {
		t.Fatalf("the list doesn't have the keys:\n%s", s)
	}
	back := h.m.view.YOffset
	h.press(arrow(tea.KeyUp))
	if h.m.view.YOffset != back {
		t.Fatalf("↑ scrolled the room after the keys went back to the list: %d to %d", back, h.m.view.YOffset)
	}
	h.press(tea.KeyMsg{Type: tea.KeyShiftTab})
	h.press(letter('w'))
	h.waitPanel(t, "where · proj", "This room is proj.")
}

// Beside the room, a panel that is not a list still takes the scroll keys. Shift+tab gives
// them to the room, and a click on a message does too.
func TestTUIShiftTabScrollsTheRoomBesideThePanel(t *testing.T) {
	h := newTUIHarness(t)
	ctx := context.Background()
	h.goTo(t, "proj")
	h.m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	h.press(enter)
	for i := range 40 {
		h.ui.Post(ctx, Post{Project: "proj", Text: fmt.Sprintf("note %d", i)})
	}
	h.screen()
	at := h.m.view.YOffset
	if at == 0 {
		t.Fatalf("the room fits without scrolling: %d lines in %d", h.m.view.TotalLineCount(), h.m.view.Height)
	}
	h.press(letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	if h.m.mode != inRoom {
		t.Fatalf("projects left mode %v", h.m.mode)
	}
	h.press(arrow(tea.KeyUp))
	if h.m.view.YOffset != at {
		t.Fatalf("↑ scrolled the room while the panel has the keys: %d to %d", at, h.m.view.YOffset)
	}
	h.press(tea.KeyMsg{Type: tea.KeyShiftTab})
	h.press(arrow(tea.KeyUp))
	if title, _ := h.panel(); title != "projects" {
		t.Fatalf("shift+tab closed the panel: %q", title)
	}
	if h.m.view.YOffset >= at {
		t.Fatalf("↑ didn't scroll the room: %d to %d", at, h.m.view.YOffset)
	}
	h.press(tea.KeyMsg{Type: tea.KeyShiftTab})
	back := h.m.view.YOffset
	h.press(arrow(tea.KeyUp))
	if h.m.view.YOffset != back {
		t.Fatalf("↑ scrolled the room after the keys went back to the panel: %d to %d", back, h.m.view.YOffset)
	}
	h.clickOn(t, "note 39")
	h.press(arrow(tea.KeyUp))
	if title, _ := h.panel(); title != "projects" {
		t.Fatalf("the click closed the panel: %q", title)
	}
	if h.m.view.YOffset >= back {
		t.Fatalf("a click on the room didn't give it the scroll keys: %d to %d", back, h.m.view.YOffset)
	}
}

// The screen shows a typed line before the room records it: sayTo hands it to the room in the
// background. So chatText waits for the transcript, not for the screen.
func chatText(t *testing.T, h *tuiHarness, text string) {
	t.Helper()
	waitFor(t, fmt.Sprintf("the transcript has %q", text), func() bool {
		for _, e := range h.room.state.Transcript() {
			if e.Text == text {
				return true
			}
			if strings.Contains(e.Text, text) && strings.Contains(e.Text, "replying to") {
				t.Fatalf("the chat was a reply: %q", e.Text)
			}
		}
		return false
	})
}

// On a wide screen the panel sits beside the room's box; on a narrow one it takes its place
// until x closes it.
// On a narrow terminal the panel sits over the room, so the room's messages stay in sight: a
// message typed while it's open shows under it, and a click on that message replies to it.
func TestTUIOnANarrowScreenThePanelSitsOverTheRoom(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	h.press(enter)
	h.write("hello under the panel")
	h.press(enter)
	h.waitFor(t, "hello under the panel")
	lines := strings.Split(h.screen(), "\n")
	_, room := h.find(t, "╭ proj ")
	if column(lines[1], "╭ projects ─ x close") != h.m.listW() || room <= 1 || column(lines[room], "╭ proj ") != h.m.listW() {
		t.Fatalf("the panel isn't over the room's box:\n%s", h.screen())
	}
	if _, y := h.find(t, "hello under the panel"); y <= room {
		t.Errorf("the message shows at row %d, above the room's box at %d:\n%s", y, room, h.screen())
	}
	h.press(escape)
	h.act(t, "hello under the panel", "reply")
	if s := h.screen(); !strings.Contains(s, "↩ "+h.ui.user+": hello under the panel") {
		t.Errorf("reply under the message didn't reply to it:\n%s", s)
	}
	if title, _ := h.panel(); title != "projects" {
		t.Errorf("the panel closed: %q", title)
	}
}

func TestTUIThePanelSitsBesideTheRoomOnlyWhenWide(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	for _, c := range []struct {
		w, h   int
		beside bool
	}{{160, 45, true}, {100, 30, false}} {
		h.m.Update(tea.WindowSizeMsg{Width: c.w, Height: c.h})
		top := strings.Split(h.screen(), "\n")[1]
		room, panel := column(top, "╭ proj "), column(top, "╭ projects ─ x close")
		list := h.m.listW() // the room list is narrower on a narrow screen
		if beside := room == list && panel > room; beside != c.beside || (!c.beside && (panel != list || room != -1)) {
			t.Errorf("%dx%d: the room's box at %d, the panel at %d:\n%s", c.w, c.h, room, panel, h.screen())
		}
		if c.beside && panel != c.w-(c.w-sidebarWidth)*2/5 {
			t.Errorf("%dx%d: the panel starts at %d, want 40%% of the right", c.w, c.h, panel)
		}
	}
	h.press(letter('x'))
	if top := strings.Split(h.screen(), "\n")[1]; column(top, "╭ proj ") != h.m.listW() {
		t.Errorf("after x the room's box is back:\n%s", h.screen())
	}
}

// A long answer scrolls in the panel; its buttons stay in sight.
func TestTUIThePanelScrollsAndKeepsItsButtonsInSight(t *testing.T) {
	h := newTUIHarness(t)
	var plan strings.Builder
	plan.WriteString("# Huge\n\n## Plan\n")
	for i := range 80 {
		fmt.Fprintf(&plan, "Step %d of a long plan.\n\n", i)
	}
	seedItems(t, h.room.cfg.WorkspaceRoot, seed{title: "Huge", kind: "feature", plan: plan.String()})
	h.goTo(t, "proj")
	h.press(enter)
	h.typeLine("/plans detail 1")
	h.waitPanel(t, "plan #1 docs", "Step 79")
	if s := h.screen(); !strings.Contains(s, "#1 Huge") || strings.Contains(s, "Step 79") || !strings.Contains(s, "[✅ Approve plan]") {
		t.Fatalf("the panel's top:\n%s", s)
	}
	for range 200 {
		h.press(letter('j'))
	}
	if s := h.screen(); strings.Contains(s, "#1 Huge") || !strings.Contains(s, "Step 79") || !strings.Contains(s, "[✅ Approve plan]") {
		t.Errorf("the panel's bottom:\n%s", s)
	}
}

// A panel of a room's own (a group's members, a project's backlog or plans) closes when another
// room opens, so it never shows beside another room. One of the workspace's stays.
func TestTUIARoomsPanelClosesWhenAnotherRoomOpens(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	h.goTo(t, "group:core")
	h.press(enter, letter('m'))
	h.waitPanel(t, "members · core", "👥 core:\n@engineer")
	if h.said("group:core") != "" {
		t.Errorf("m left messages in core:\n%s", h.said("group:core"))
	}
	h.press(escape, letter('k'))
	if title, _ := h.panel(); title != "" || strings.Contains(h.screen(), "@engineer") {
		t.Fatalf("core's members stay beside %s:\n%s", h.m.pane, h.screen())
	}
	h.goTo(t, "proj")
	h.press(enter, letter('t'))
	h.waitPanel(t, "todos · proj", "The proj backlog has no items")
	h.press(escape, letter('k'))
	if title, _ := h.panel(); title != "" {
		t.Errorf("proj's backlog stays beside %s", h.m.pane)
	}
	h.press(enter, letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	h.press(escape, letter('k'))
	if title, _ := h.panel(); title != "projects" {
		t.Errorf("the projects closed when another room opened")
	}
}

// /members in a group shows its members in the panel; outside one it's a notice that names no
// group and no agent.
func TestMembersListsTheGroupItIsTypedIn(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.sayAndNotice(t, "proj", "/group core product engineer", "core: @engineer, @pm_bot.")
	h.goTo(t, "group:core")
	h.sayAndShow(t, "group:core", "/members", "members · core", "👥 core:\n@engineer\n@pm_bot (product)\nWorks in the workspace.")
	h.setMode("wait")
	h.ui.say("group:core", "@engineer a long job")
	waitFor(t, "the turn to start", func() bool { return h.file("cwd") != "" })
	h.sayAndShow(t, "group:core", "/members other", "members · core", "👥 core:\n@engineer ⏳ working\n@pm_bot (product)\nWorks in the workspace.")
	os.WriteFile(filepath.Join(h.bin, "go"), nil, 0o644)
	h.waitIn(t, "group:core", "engineer: on it")
}

func TestMembersOutsideAGroupNamesNoGroupAndNoAgent(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	for _, text := range []string{"/members", "/members core"} {
		h.sayAndNotice(t, "proj", text, "/members works in a group room.")
		if title, _ := h.panel(); title != "" {
			t.Errorf("%s outside a group opened the panel %q", text, title)
		}
	}
	if said := h.said("proj"); said != "" {
		t.Errorf("proj holds:\n%s", said)
	}
}

// A member's ➖ in the panel asks y/n in the status line; y removes it, and the panel shows who's
// left.
func TestTUIMembersButtonRemovesAMemberAfterYes(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.sayAndNotice(t, "proj", "/group core engineer product", "core: @engineer, @pm_bot.")
	h.goTo(t, "group:core")
	h.press(enter, letter('m'))
	h.waitPanel(t, "members · core", "@engineer")
	h.waitFor(t, "[➖ @engineer] [➖ @pm_bot]")
	h.press(tab, enter)
	if got := h.status(); got != "Remove engineer from this group? y/n" || !strings.Contains(h.screen(), "y yes • any other key cancels") {
		t.Fatalf("➖ @engineer asks %q:\n%s", got, h.screen())
	}
	h.press(letter('n'))
	time.Sleep(200 * time.Millisecond)
	if members, _ := h.room.state.Members("core"); len(members) != 2 {
		t.Fatalf("n removed: %v", members)
	}
	h.press(tab, enter, letter('y'))
	waitFor(t, "the notice", func() bool { return h.notice() == "👥 core: @pm_bot. @name asks one." })
	if members, _ := h.room.state.Members("core"); strings.Join(members, ",") != "product" {
		t.Errorf("core's members after the yes: %v", members)
	}
	waitFor(t, "the panel to show who's left", func() bool {
		_, text := h.panel()
		return !strings.Contains(text, "@engineer") && strings.Contains(text, "@pm_bot")
	})
	if said := h.said("group:core"); said != "" {
		t.Errorf("core holds:\n%s", said)
	}
}

// In the terminal a plan waiting for approval is announced in its room as one line without
// buttons: approving happens in the panel, so no card is left behind with stale buttons.
func TestTUIAnnouncesAPlanAsALineWithoutButtons(t *testing.T) {
	h := newTUIHarness(t)
	h.returnIDs(t)
	h.room.announcePlans(context.Background())
	h.waitIn(t, "proj", "product: 📋 Plan #1 Return IDs waits for approval · /plans 1 opens it\n")
	h.waitIn(t, "proj", "product: 📋 Plan #2 Export CSV waits for approval · /plans 2 opens it\n")
	if heard := h.heard("proj"); strings.Contains(heard, "📋 Plan for") {
		t.Errorf("a plan card landed in the room:\n%s", heard)
	}
	h.ui.mu.Lock()
	for _, m := range h.ui.msgs {
		if len(m.buttons) > 0 {
			t.Errorf("%q has buttons %v", m.text, m.buttons)
		}
	}
	h.ui.mu.Unlock()
	if a := readLines(h.room.announcedPath()); !a["1"] || !a["2"] {
		t.Errorf("announced %v, want 1 and 2", a)
	}
}

// c lists the PRDs in the panel. 🔄 sits under its page, then 🗑, so l moves from sync to the
// trash. The 🗑 asks y/n, the status line says what it removed, and the panel shows the list as it
// then stands. /prd's add, sync and rm, typed, answer on the status line too, an error included,
// and leave the room as it was. With two pages, each button stays under its own line at 160 and
// 140 columns, and Sync all is absent.
func TestTUIPRDPanelRemovesAPageAfterYes(t *testing.T) {
	h := newTUIHarness(t)
	if _, err := writePRD(prdDir(h.room.cfg), prdPage{ID: "111", Title: "Checkout v2", Version: 3, Body: "Pay."}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.goTo(t, "proj")
	h.press(enter, letter('c'))
	h.waitPanel(t, "PRDs", "111 Checkout v2 (v3")
	sync, trash := "[🔄 Checkout v2]", "[🗑 Checkout v2]"
	waitFor(t, "sync and the trash", func() bool {
		s := h.screen()
		return strings.Contains(s, sync) && strings.Contains(s, trash) && !strings.Contains(s, "🔄 Sync all")
	})
	h.press(tab, letter('l'), enter)
	if got := h.status(); got != "Stop tracking PRD 111? Its file in .prds goes. y/n" {
		t.Fatalf("🗑 asks %q:\n%s", got, h.screen())
	}
	h.press(letter('y'))
	waitFor(t, "the notice of what went", func() bool { return h.notice() == "🗑 Stopped tracking Checkout v2" })
	waitFor(t, "the panel to show the list as it stands", func() bool {
		_, text := h.panel()
		return strings.Contains(text, "No PRDs yet")
	})
	t.Setenv("CONFLUENCE_URL", "")
	h.sayAndNotice(t, "proj", "/prd add 222", "❌ set CONFLUENCE_URL")
	if said := h.said("proj"); said != "" {
		t.Errorf("proj holds:\n%s", said)
	}

	if _, err := writePRD(prdDir(h.room.cfg), prdPage{ID: "111", Title: "Checkout v2", Version: 3, Body: "Pay."}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := writePRD(prdDir(h.room.cfg), prdPage{ID: "222", Title: "Refunds", Version: 1, Body: "Back."}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.ui.say("proj", "/prd")
	h.waitPanel(t, "PRDs", "222 Refunds (v1")
	want := []string{
		"📄 PRDs in ",
		"111 Checkout v2 (v3, synced ",
		sync,
		trash,
		"222 Refunds (v1, synced ",
		"[🔄 Refunds]",
		"[🗑 Refunds]",
	}
	for _, w := range []int{160, 140} {
		h.m.Update(tea.WindowSizeMsg{Width: w, Height: 40})
		s := h.screen()
		at := make([]int, len(want))
		ok := true
		for i, label := range want {
			at[i] = strings.Index(s, label)
			if at[i] < 0 || (i > 0 && at[i] <= at[i-1]) {
				ok = false
			}
		}
		if strings.Contains(s, "🔄 Sync all") {
			t.Errorf("width %d still shows Sync all:\n%s", w, s)
		}
		if !ok {
			t.Errorf("width %d: places %v for %q:\n%s", w, at, want, s)
		}
	}
}

// t lists the backlog with its first item chosen. Enter on an item lists its documents over its
// Approve and Change; Enter on a document opens it in the editor. Esc goes back a list at a time,
// the item it came from still chosen, and from the first list back to the room.
func TestTUITodosPickAnItemThenADocument(t *testing.T) {
	h := newTUIHarness(t)
	var opened []string
	h.m.edit = func(path string) tea.Cmd { opened = append(opened, path); return nil }
	h.returnIDs(t)
	h.goTo(t, "proj")
	h.press(enter, letter('t'))
	h.waitPanel(t, "todos · proj", "Backlog for proj")
	waitFor(t, "the list to take the keys", func() bool { return strings.Contains(h.screen(), "› 1. Return IDs #feature") })
	if s := h.screen(); !strings.Contains(s, "↑/↓ choose • enter open • esc back") {
		t.Fatalf("the keys while the list has them:\n%s", s)
	}
	h.press(arrow(tea.KeyDown))
	if s := h.screen(); !strings.Contains(s, "› 2. Export CSV #feature") {
		t.Fatalf("↓ didn't choose item 2:\n%s", s)
	}
	h.press(arrow(tea.KeyUp), enter)
	h.waitPanel(t, "plan #1", "Approve to let Noodle build it.")
	waitFor(t, "the plan's documents to take the keys", func() bool {
		return strings.Contains(h.screen(), "› 📄 Plan · .backlog/items/0001-return-ids/plan.md")
	})
	if got := h.panelButtons(); len(got) < 2 || got[0] != "✅ Approve plan" || got[1] != "✏ Change" {
		t.Errorf("the buttons under the documents: %q", got)
	}
	h.press(arrow(tea.KeyDown), enter)
	trd := filepath.Join(h.room.cfg.WorkspaceRoot, ".backlog", "items", "0001-return-ids", "trd.md")
	if len(opened) != 1 || opened[0] != trd {
		t.Fatalf("Enter on the TRD opened %q, want %s", opened, trd)
	}
	if title, _ := h.panel(); title != "plan #1" || h.m.mode != choosing {
		t.Errorf("after the editor the panel is %q, the mode %v", title, h.m.mode)
	}
	h.press(escape)
	h.waitPanel(t, "todos · proj", "Backlog for proj")
	waitFor(t, "item 1 chosen again", func() bool { return strings.Contains(h.screen(), "› 1. Return IDs #feature") })
	h.press(escape)
	if title, _ := h.panel(); h.m.mode != inRoom || title != "todos · proj" {
		t.Errorf("Esc from the first list: mode %v, panel %q", h.m.mode, title)
	}
	if said := h.said("proj"); said != "" {
		t.Errorf("proj holds:\n%s", said)
	}
}

// The panel lists every plan, waiting ones first. An approved or done plan says so on its line,
// and its card has no Approve or Change.
func TestTUIPanelListsPlansAtEveryStage(t *testing.T) {
	h := newTUIHarness(t)
	seedItems(t, h.room.cfg.WorkspaceRoot,
		seed{title: "Shipped", kind: "feature", done: []string{"proj"}, plan: "# Shipped\n\n## Plan\n1. Ship it.\n"},
		seed{title: "Queued", kind: "feature", approved: true, plan: "# Queued\n\n## Plan\n1. Queue it.\n"},
		seed{title: "Waiting", kind: "feature", plan: "# Waiting\n\n## Plan\n1. Wait.\n"})
	h.goTo(t, "proj")
	h.typeLine("/plans")
	h.waitPanel(t, "plans · proj", "🗂 Plans in proj · 1 waiting for approval:")
	if got, want := strings.Join(h.panelList(), "|"), "· #3 Waiting|· #2 Queued · approved|· #1 Shipped · done"; got != want {
		t.Errorf("/plans lists %q, want %q", got, want)
	}
	h.sayAndShow(t, "proj", "/plans 1", "plan #1", "Done: built and committed.")
	for _, b := range h.panelButtons() {
		if strings.Contains(b, "Approve") || strings.Contains(b, "Change") {
			t.Errorf("the done plan's buttons: %q", h.panelButtons())
		}
	}
}

// Docs under a plan shows its documents in the panel; Esc comes back to the plan, Docs still
// chosen, and Esc again to the list of plans. A done plan's documents have no buttons, so the
// keys stay in the room, and Esc there comes back all the same.
func TestTUIEscFromAPlansDocsComesBackToThePlan(t *testing.T) {
	h := newTUIHarness(t)
	seedItems(t, h.room.cfg.WorkspaceRoot,
		seed{title: "Shipped", kind: "feature", done: []string{"proj"}, plan: "# Shipped\n\n## Plan\n1. Ship it.\n"},
		seed{title: "Waiting", kind: "feature", plan: "# Waiting\n\n## Plan\n1. Wait.\n"})
	h.goTo(t, "proj")
	h.press(enter, letter('p'))
	h.waitPanel(t, "plans · proj", "Plans in proj")
	chosen := func() string { // the label of the button or entry the keys choose
		h.screen()
		if b := h.m.buttons(h.m.button.msg); h.m.mode == choosing && h.m.button.i < len(b) {
			return b[h.m.button.i].Label
		}
		return ""
	}
	for _, c := range []struct {
		down         int // from the list's first entry
		id, label    string
		toDocs       int // ↓ from the plan's first document to Docs
		docsChoosing bool
	}{
		{0, "2", "#2 Waiting", 2, true},
		{1, "1", "#1 Shipped · done", 1, false},
	} {
		waitFor(t, "the list to take the keys", func() bool { return strings.HasPrefix(chosen(), "#2 Waiting") })
		for range c.down {
			h.press(arrow(tea.KeyDown))
		}
		h.press(enter)
		waitFor(t, "plan #"+c.id+" to take the keys", func() bool { return strings.HasPrefix(chosen(), "📄 Plan") })
		for range c.toDocs {
			h.press(arrow(tea.KeyDown))
		}
		if got := chosen(); got != "📄 Docs" {
			t.Fatalf("plan #%s: chosen %q, want Docs", c.id, got)
		}
		h.press(enter)
		h.waitPanel(t, "plan #"+c.id+" docs", "## Plan")
		if h.screen(); (h.m.mode == choosing) != c.docsChoosing {
			t.Errorf("plan #%s's docs: mode %v", c.id, h.m.mode)
		}
		h.press(escape)
		h.waitPanel(t, "plan #"+c.id, "📋 Plan for #"+c.id)
		waitFor(t, "Docs chosen again", func() bool { return chosen() == "📄 Docs" })
		h.press(escape)
		h.waitPanel(t, "plans · proj", "Plans in proj")
		waitFor(t, c.label+" chosen again", func() bool { return chosen() == c.label })
		for range c.down {
			h.press(arrow(tea.KeyUp))
		}
	}
	if said := h.said("proj"); said != "" {
		t.Errorf("proj holds:\n%s", said)
	}
}

// A click on an entry picks it, as Enter does.
func TestTUIAClickOnAListedPlanOpensIt(t *testing.T) {
	h := newTUIHarness(t)
	h.returnIDs(t)
	h.goTo(t, "proj")
	h.press(enter, letter('p'))
	h.waitPanel(t, "plans · proj", "Plans in proj")
	waitFor(t, "the plans listed", func() bool { return strings.Contains(h.screen(), "#2 Export CSV") })
	h.clickOn(t, "#2 Export CSV")
	h.waitPanel(t, "plan #2", "Add a CSV button.")
}

func TestAClickOnAListRowWhileWritingKeepsTheDraft(t *testing.T) {
	h := newTUIHarness(t)
	h.returnIDs(t)
	h.goTo(t, "proj")
	h.m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	h.press(enter, letter('p'))
	h.waitPanel(t, "plans · proj", "Plans in proj")
	waitFor(t, "the list to take the keys", func() bool { return strings.Contains(h.screen(), "enter open") })
	h.press(tea.KeyMsg{Type: tea.KeySpace})
	h.write("hello")
	if h.m.mode != typing {
		t.Fatal("not writing")
	}
	h.clickOn(t, "#2 Export CSV")
	if got := h.m.input.Value(); got != "hello" || h.m.input.Focused() || h.m.mode == typing {
		t.Errorf("after the click the draft is %q, focused %v, mode %v", got, h.m.input.Focused(), h.m.mode)
	}
	h.press(letter('x'))
	if got := h.m.input.Value(); got != "hello" {
		t.Errorf("a key after the click changed the draft to %q", got)
	}
}

// Each routine's buttons name that routine, so two rows of Pause, Run now and Delete
// are not interchangeable. Clicking morning's Pause pauses morning.
func TestRoutinePanelButtonsNameTheirRoutine(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.sayAndNotice(t, "proj", `/routine add morning product 0 9 * * 1-5 -- what's waiting`, "Added morning.")
	h.sayAndNotice(t, "proj", `/routine add standup product noodle finished -- status`, "Added standup.")
	h.sayAndNotice(t, "proj", "/routine pause standup", "Paused standup.")
	h.ui.say("proj", "/routines")
	h.waitPanel(t, "routines", "morning")

	pause := oneCell.Replace("morning · ⏸ Pause")
	resume := oneCell.Replace("standup · ▶️ Resume")
	for _, w := range []int{160, 140} {
		h.m.Update(tea.WindowSizeMsg{Width: w, Height: 40})
		labels := h.panelButtons()
		if len(labels) != 6 {
			t.Fatalf("width %d: %d buttons %q, want 6", w, len(labels), labels)
		}
		for _, label := range labels {
			owner := ""
			for _, name := range []string{"morning", "standup"} {
				if strings.Contains(label, name) {
					if owner != "" {
						t.Errorf("width %d: %q names two routines", w, label)
					}
					owner = name
				}
			}
			if owner == "" {
				t.Errorf("width %d: %q names no routine", w, label)
			}
			if !strings.Contains(label, "Pause") && !strings.Contains(label, "Resume") &&
				!strings.Contains(label, "Run now") && !strings.Contains(label, "Delete") {
				t.Errorf("width %d: %q names no action", w, label)
			}
		}
		s := h.screen()
		if !strings.Contains(s, pause) || !strings.Contains(s, resume) {
			t.Errorf("width %d: the panel does not show %q and %q:\n%s", w, pause, resume, s)
		}
		morningLast := strings.Index(s, "last:")
		pauseAt := strings.Index(s, pause)
		standupAt := strings.Index(s, "standup ·")
		resumeAt := strings.Index(s, resume)
		standupLast := -1
		if standupAt >= 0 {
			standupLast = strings.Index(s[standupAt:], "last:")
		}
		if morningLast < 0 || pauseAt < morningLast || standupAt < 0 || pauseAt > standupAt ||
			standupLast < 0 || resumeAt < standupAt+standupLast {
			t.Errorf("width %d: Pause %d, morning last %d, standup %d, its last %d, Resume %d:\n%s",
				w, pauseAt, morningLast, standupAt, standupAt+standupLast, resumeAt, s)
		}
	}

	h.m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	h.clickOn(t, pause)
	waitFor(t, "Paused morning.", func() bool { return strings.Contains(h.notice(), "Paused morning.") })
	raw, err := os.ReadFile(h.room.routinesPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"morning", "standup"} {
		if !strings.Contains(routineBlock(string(raw), name), "paused: true") {
			t.Errorf("after morning's Pause, %s is not paused:\n%s", name, raw)
		}
	}
}

// routineBlock is the yaml for the routine named name, through the start of the next one.
func routineBlock(file, name string) string {
	const key = "- name: "
	i := strings.Index(file, key+name+"\n")
	if i < 0 {
		return ""
	}
	rest := file[i:]
	if j := strings.Index(rest[len(key):], "\n"+key); j >= 0 {
		rest = rest[:len(key)+j]
	}
	return rest
}
