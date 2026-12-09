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

// t, p, a, w and c show in the panel.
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

// Tab in the panel picks its buttons. A tap's outcome is the room's history; the panel then
// shows how things stand.
func TestTUIApprovingAPlanInThePanel(t *testing.T) {
	h := newTUIHarness(t)
	h.returnIDs(t)
	h.goTo(t, "proj")
	h.typeLine("/plans 1")
	h.waitPanel(t, "plan #1", "Approve to let Noodle build it.")
	h.press(escape, tab, arrow(tea.KeyDown), arrow(tea.KeyDown)) // past the plan and the TRD to open
	if s := h.screen(); !strings.Contains(s, "←/→ choose • enter tap • ↑/↓ other row • esc back • x close panel") {
		t.Fatalf("Tab with the panel open:\n%s", s)
	}
	h.press(enter)
	h.waitIn(t, "proj", "product: ✅ Plan #1 approved by "+h.ui.user+". Noodle picks it up on its next cycle.")
	h.waitPanel(t, "plan #1", "✅ Approved: Noodle builds it on its next cycle.")
	if got := h.panelButtons(); len(got) != 1 || got[0] != "📄 Docs" {
		t.Errorf("the approved plan's buttons: %q", got)
	}
	if e := h.room.state.Transcript(); len(e) != 1 || !strings.HasPrefix(e[0].Text, "✅ Plan #1 approved") {
		t.Errorf("the transcript: %+v", e)
	}

	h.press(letter('x'))
	h.typeLine("/plans 2")
	h.waitPanel(t, "plan #2", "Approve to let Noodle build it.")
	h.press(escape, tab, arrow(tea.KeyDown), arrow(tea.KeyRight), enter) // past the plan to open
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
	if s := h.screen(); strings.Contains(s, "enter type") || !strings.Contains(s, "esc back • x close panel") {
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
	h.press(enter, letter('z'))
	if title, _ := h.panel(); title != "projects" || h.m.input.Value() != "" || h.m.mode == typing {
		t.Errorf("enter with the panel open: panel %q, line %q, mode %v", title, h.m.input.Value(), h.m.mode)
	}
	if got := h.notice(); got != "Press x to close the panel first." {
		t.Errorf("enter with the panel open said %q", got)
	}
	h.press(letter('x'))
	if title, _ := h.panel(); title != "" {
		t.Fatalf("x left the panel %q", title)
	}
	h.press(enter, letter('x'))
	if h.m.input.Value() != "x" {
		t.Errorf("x while writing, the panel closed: the line holds %q", h.m.input.Value())
	}
}

// The input line stays closed while the panel is open, beside the room and over it.
// Enter and a letter leave it empty, and the status line says to press x. After x, Enter writes.
func TestTUITheInputLineStaysClosedWhileThePanelIsOpen(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter)
	for _, size := range [][2]int{{120, 40}, {160, 40}} {
		h.m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		h.press(letter('a'))
		h.waitPanel(t, "projects", "Projects in")
		h.press(enter, letter('z'))
		if v, focused := h.m.input.Value(), h.m.input.Focused(); v != "" || focused || strings.Contains(h.screen(), "z") {
			t.Fatalf("%v: the line holds %q, focused %v:\n%s", size, v, focused, h.screen())
		}
		if got := h.notice(); got != "Press x to close the panel first." {
			t.Errorf("%v: enter said %q", size, got)
		}
		if title, _ := h.panel(); title != "projects" {
			t.Fatalf("%v: the panel is %q", size, title)
		}
		h.press(letter('x'))
	}
	h.press(enter)
	h.write("typed after close")
	h.press(enter)
	h.waitFor(t, "typed after close")
}

// On a wide screen the panel sits beside the room's box; on a narrow one it takes its place
// until x closes it.
// On a narrow terminal the panel sits over the room, so a message sent before it opened stays
// in sight. ↩ under that message does not start a reply while the panel is open.
func TestTUIOnANarrowScreenThePanelSitsOverTheRoom(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, enter)
	h.write("hello under the panel")
	h.press(enter)
	h.waitFor(t, "hello under the panel")
	h.press(escape, letter('a'))
	h.waitPanel(t, "projects", "Projects in")
	lines := strings.Split(h.screen(), "\n")
	_, room := h.find(t, "╭ proj ")
	if column(lines[1], "╭ projects ─ x close") != h.m.listW() || room <= 1 || column(lines[room], "╭ proj ") != h.m.listW() {
		t.Fatalf("the panel isn't over the room's box:\n%s", h.screen())
	}
	if _, y := h.find(t, "hello under the panel"); y <= room {
		t.Errorf("the message shows at row %d, above the room's box at %d:\n%s", y, room, h.screen())
	}
	h.act(t, "hello under the panel", "reply")
	if s := h.screen(); strings.Contains(s, "↩ "+h.ui.user+": hello under the panel") || h.m.input.Focused() {
		t.Errorf("reply under the panel started writing:\n%s", s)
	}
	if got := h.notice(); got != "Press x to close the panel first." {
		t.Errorf("reply under the panel said %q", got)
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
	h.press(escape)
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

// c lists the PRDs in the panel. Its 🗑 asks y/n, the status line says what it removed, and the
// panel shows the list as it then stands. /prd's add, sync and rm, typed, answer on the status
// line too, an error included, and leave the room as it was.
func TestTUIPRDPanelRemovesAPageAfterYes(t *testing.T) {
	h := newTUIHarness(t)
	if _, err := writePRD(prdDir(h.room.cfg), prdPage{ID: "111", Title: "Checkout v2", Version: 3, Body: "Pay."}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.goTo(t, "proj")
	h.press(enter, letter('c'))
	h.waitPanel(t, "PRDs", "111 Checkout v2 (v3")
	h.waitFor(t, "[🔄 Sync all] [🗑 Checkout v2]")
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
