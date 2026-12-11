package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

type tuiHarness struct {
	*harness
	ui      *tui
	m       *tuiModel
	room    *Room
	stopped atomic.Bool
}

// newTUIHarness is the room of newHarness (projects proj and other, product as @pm_bot, a fake
// claude) with the TUI as its front end, on a 120×40 screen.
func newTUIHarness(t *testing.T) *tuiHarness {
	h := &tuiHarness{harness: newHarness(t)}
	h.harness.room.cfg.Frontend = "tui"
	os.Mkdir(filepath.Join(h.harness.room.cfg.WorkspaceRoot, "other"), 0o755)
	h.ui = newTUI(h.harness.room.cfg, h.harness.room.state, func() { h.stopped.Store(true) }, nil)
	h.room = NewRoom(h.harness.room.cfg, h.harness.room.state, h.ui)
	h.ui.in, h.ui.ctx = h.room.onInbound, context.Background()
	h.m = newTUIModel(h.ui, h.ui.cfg)
	h.m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	t.Cleanup(h.room.runs.Wait)
	t.Cleanup(h.ui.ins.Wait) // first, as in Run: the turns a typed line starts are counted before that wait
	return h
}

// press presses keys. A change waiting to be drawn is drawn first, as the screen's event loop
// does.
func (h *tuiHarness) press(keys ...tea.KeyMsg) {
	for _, k := range keys {
		select {
		case <-h.ui.dirty:
			h.m.Update(tuiDirty{})
		default:
		}
		h.m.Update(k)
	}
}

// typeLine sends s from the input line. From the room list, Enter goes into the room and Enter
// again gets to the line; on an empty line Enter does nothing.
func (h *tuiHarness) typeLine(s string) {
	h.press(enter, enter, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}, enter)
}

var (
	enter  = tea.KeyMsg{Type: tea.KeyEnter}
	escape = tea.KeyMsg{Type: tea.KeyEsc}
)

func letter(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// goTo goes back to the room list and moves down it, from its top, until room is open.
func (h *tuiHarness) goTo(t *testing.T, room string) {
	t.Helper()
	h.press(escape, escape)
	for range 50 {
		h.press(letter('k'))
	}
	for i := 0; h.m.pane != room; i++ {
		if i == 50 {
			t.Fatalf("no room %s in the list:\n%s", room, h.screen())
		}
		h.press(letter('j'))
	}
}

func (h *tuiHarness) screen() string {
	h.m.refresh()
	return ansi.Strip(h.m.View())
}

// listRow is a room's row in the room list as on screen. Its glyph, name and right column
// each sit in their own cells, so a column that moved reads as the wrong text.
type listRow struct{ glyph, name, col, raw string }

// rows are the room list's rows on screen, by name.
func (h *tuiHarness) rows() map[string]listRow {
	h.m.refresh()
	return listRows(h.m.View())
}

func listRows(screen string) map[string]listRow {
	out := map[string]listRow{}
	for _, l := range strings.Split(screen, "\n") {
		raw := ansi.Cut(l, 1, sidebarWidth-1) // inside its box
		plain := ansi.Strip(raw)
		w := lipgloss.Width(plain)
		r := listRow{glyph: ansi.Cut(plain, 1, 2), raw: raw,
			name: strings.TrimSpace(ansi.Cut(plain, 3, w-colW-2)), col: strings.TrimSpace(ansi.Cut(plain, w-colW-1, w-1))}
		if strings.TrimSpace(r.glyph) != "" && ansi.Cut(plain, 2, 3) == " " {
			out[r.name] = r
		}
	}
	return out
}

func (h *tuiHarness) listed(name string) bool { _, ok := h.rows()[name]; return ok }

// isAge reports whether col is an age, as the right column shows one: 17s, 6m, 3h, 2d.
func isAge(col string) bool { return regexp.MustCompile(`^(now|\d+[smhd])$`).MatchString(col) }

// row is room name's row in the room list. It fails the test if there is none.
func (h *tuiHarness) row(t *testing.T, name string) listRow {
	t.Helper()
	r, ok := h.rows()[name]
	if !ok {
		t.Fatalf("no row %q in the room list:\n%s", name, h.screen())
	}
	return r
}

// header is the open room's header: its name in the box's top border, then where it works, as
// "name · place".
func (h *tuiHarness) header() string {
	lines := strings.Split(h.screen(), "\n")
	in := func(l string) string { return strings.TrimSpace(ansi.Cut(l, sidebarWidth+1, h.m.w-1)) }
	return strings.Trim(in(lines[1]), "─ ") + " · " + in(lines[2])
}

// waitHeader fails unless the open room's header starts with want within 5s.
func (h *tuiHarness) waitHeader(t *testing.T, want string) string {
	t.Helper()
	waitFor(t, "a header "+want, func() bool { return strings.HasPrefix(h.header(), want) })
	return h.screen()
}

// waitFor fails unless the screen shows want within 5s.
func (h *tuiHarness) waitFor(t *testing.T, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := h.screen()
		if strings.Contains(s, want) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("the screen never showed %q; it shows:\n%s", want, s)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestTUITypingACommandAnswersInThePane(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.typeLine("/prd")
	s := h.waitFor(t, "No PRDs yet")
	if !strings.Contains(s, "@") || !strings.Contains(s, "/prd") {
		t.Errorf("the typed line isn't on screen:\n%s", s)
	}
	lines := strings.Split(h.m.View(), "\n")
	for _, l := range lines {
		if lipgloss.Width(l) > 120 {
			t.Fatalf("a line is %d wide on a 120-wide screen: %q", lipgloss.Width(l), ansi.Strip(l))
		}
	}
	if len(lines) > 40 {
		t.Errorf("the screen is %d lines on a 40-line terminal", len(lines))
	}
}

// A command that changes a setting isn't conversation: neither it nor its answer shows in a
// room, whether typed or sent from a key's prompt. Its answer shows in the status line.
func TestTUISettingCommandsShowOnlyANotice(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "qa"})
	h.goTo(t, "proj")
	h.press(letter('n'))
	h.write("core @pm_bot ")
	h.press(enter)
	h.waitHeader(t, "core · group: product")
	if got := h.status(); got != "👥 core: @pm_bot. @name asks one." {
		t.Errorf("the status line after n: %q", got)
	}
	h.press(enter, letter('i'))
	h.write("qa")
	h.press(enter, enter)
	h.waitHeader(t, "core · group: product, qa")
	h.press(escape, letter('e'))
	h.write("crew")
	h.press(enter)
	h.waitHeader(t, "crew · group: product, qa")
	if got := h.status(); got != "✏ core is crew now." {
		t.Errorf("the status line after e: %q", got)
	}
	h.sayAndNotice(t, "proj", "/use other", "This room is proj already.")
	h.sayAndNotice(t, "group:crew", "/use other", "📌 This chat works in other now.")
	h.press(letter('d'), letter('y'))
	waitFor(t, "crew to go", func() bool { return !h.listed("crew") })
	if got := h.status(); got != "🗑 Deleted the group crew." {
		t.Errorf("the status line after d: %q", got)
	}
	h.ui.mu.Lock()
	defer h.ui.mu.Unlock()
	for _, m := range h.ui.msgs {
		t.Errorf("%s left a message in %s: %q", m.from, m.pane, m.text)
	}
}

func TestTUIAnEmptyGroupSaysSoWithoutAMessage(t *testing.T) {
	h := newTUIHarness(t)
	h.sayAndNotice(t, "proj", "/group core", "👥 core has nobody yet.")
	if s := h.waitHeader(t, "core · group: nobody yet"); !strings.Contains(s, nobodyHere) || h.said("group:core") != "" {
		t.Errorf("the empty group:\n%s\nholds:\n%s", s, h.said("group:core"))
	}
	h.ui.say("group:core", "hello?")
	waitFor(t, "the notice", func() bool { return h.notice() == nobodyHere })
	if got := h.said("group:core"); got != h.ui.user+": hello?\n" {
		t.Errorf("the group holds:\n%s", got)
	}
	if e := h.room.state.Transcript(); len(e) == 0 || e[len(e)-1].Text != "hello?" || e[len(e)-1].Project != "group:core" {
		t.Errorf("the transcript doesn't keep the message: %+v", e)
	}
	h.sayAndNotice(t, "group:core", "/invite product", "👥 core: @pm_bot.")
	if s := h.screen(); strings.Contains(s, nobodyHere) {
		t.Errorf("the group still says nobody is here:\n%s", s)
	}
}

// A project room keeps a message that names nobody, says so on the status line, and starts
// no turn. Its empty pane says who answers. A name that isn't in a group says so.
func TestTUISaysWhenNobodyWillAnswer(t *testing.T) {
	h := newTUIHarness(t)
	h.room.cfg.Agents["product"].Command = "pm"
	h.addAgent(&AgentConfig{Name: "engineer", Command: "eng", Username: "engineer"})
	h.addAgent(&AgentConfig{Name: "qa", Command: "qa", Username: "qa"})
	want := "/eng, /pm, /qa or @engineer, @pm_bot, @qa answers."
	h.goTo(t, "proj")
	if s := h.screen(); !strings.Contains(s, "Nothing here yet. "+want) {
		t.Fatalf("the empty project room:\n%s", s)
	}
	h.typeLine("hello")
	waitFor(t, "the notice", func() bool { return strings.Contains(h.status(), "Nobody was asked.") })
	if got := h.status(); !strings.Contains(got, "Nobody was asked. "+want) {
		t.Fatalf("the status line: %q", got)
	}
	time.Sleep(300 * time.Millisecond) // a turn would have logged its prompt
	if e := h.room.state.Transcript(); len(e) == 0 || e[len(e)-1].Text != "hello" || e[len(e)-1].Project != "proj" {
		t.Fatalf("the transcript: %+v", e)
	}
	if strings.Contains(h.prompts(), "hello") {
		t.Fatalf("a turn ran for hello:\n%s", h.prompts())
	}

	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	h.ui.say("group:core", "@pm_bot are you there?")
	waitFor(t, "product isn't in this chat", func() bool { return strings.Contains(h.notice(), "product isn't in this chat.") })
	if strings.Contains(h.prompts(), "are you there") {
		t.Fatalf("a turn ran for an agent who isn't in the group:\n%s", h.prompts())
	}
}

// Sending a message leaves the input line, so the next letter is a room key.
func TestTUISendLeavesTheComposer(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.typeLine("note for the room")
	waitFor(t, "the message", func() bool {
		e := h.room.state.Transcript()
		return len(e) > 0 && e[len(e)-1].Text == "note for the room"
	})
	h.press(letter('f'))
	if s := h.screen(); !strings.Contains(s, "find") || !strings.Contains(s, "text in this room") {
		t.Fatalf("f after send:\n%s", s)
	}
	time.Sleep(300 * time.Millisecond) // a sent f would land in the transcript
	for _, e := range h.room.state.Transcript() {
		if e.Text == "f" {
			t.Fatalf("f became a message: %+v", h.room.state.Transcript())
		}
	}
}

// A command that only shows something is conversation: its line and its answer stay in the
// room, and the answer is agentroom's, not the listener agent's.
func TestTUIAnInfoCommandAnswersAsAgentroom(t *testing.T) {
	h := newTUIHarness(t)
	h.sayAndWait(t, "proj", "/backlog", "agentroom: ")
	if said := h.said("proj"); !strings.HasPrefix(said, h.ui.user+": /backlog\n") || strings.Contains(said, "product: ") {
		t.Errorf("proj holds:\n%s", said)
	}
	h.goTo(t, "proj")
	pane := ""
	for _, l := range strings.Split(h.screen(), "\n") {
		pane += ansi.Cut(l, sidebarWidth, h.m.w) + "\n"
	}
	if !strings.Contains(pane, "agentroom") || strings.Contains(pane, "product") {
		t.Errorf("the answer's bubble:\n%s", pane)
	}
}

var tab = tea.KeyMsg{Type: tea.KeyTab}

func arrow(t tea.KeyType) tea.KeyMsg { return tea.KeyMsg{Type: t} }

func TestTUITabThenRightThenEnterTapsTheSecondButton(t *testing.T) {
	h := newTUIHarness(t)
	h.typeLine("/projects")
	waitFor(t, "the project buttons", func() bool {
		s := h.screen()
		return strings.Contains(s, "[▶ other]") && strings.Contains(s, "[▶ proj]")
	})
	want := []string{"📁 Projects in ", "  other", "[▶ other]", "  proj", "[▶ proj]", "Tap one"}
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
		if !ok {
			t.Errorf("width %d: places %v for %q:\n%s", w, at, want, s)
		}
	}
	h.press(letter('1'), letter('2'))
	h.press(tab, arrow(tea.KeyRight), enter)
	h.waitFor(t, "This chat works in proj now")
	if s := h.screen(); strings.Contains(s, "works in other") || !strings.Contains(s, "enter type • esc back") {
		t.Errorf("a digit tapped, or the tap didn't go back to the room:\n%s", s)
	}
}

func TestTUIUpChoosesTheOlderMessagesButtonsAndScrollsToThem(t *testing.T) {
	h := newTUIHarness(t)
	ctx := context.Background()
	h.ui.Post(ctx, Post{Text: "older", Buttons: [][]Button{{{Label: "Old", Data: "run:other:use"}}}})
	for i := range 20 {
		h.ui.Post(ctx, Post{Text: fmt.Sprintf("filler %d", i)})
	}
	h.ui.Post(ctx, Post{Text: "newer", Buttons: [][]Button{{{Label: "New", Data: "run:proj:use"}}}})
	if s := h.screen(); strings.Contains(s, "[Old]") {
		t.Fatalf("the older message should start off screen:\n%s", s)
	}
	h.press(enter, tab, arrow(tea.KeyUp))
	if s := h.screen(); !strings.Contains(s, "[Old]") {
		t.Fatalf("↑ didn't scroll to the older message's buttons:\n%s", s)
	}
	h.press(enter)
	h.waitFor(t, "This chat works in other now")
}

func TestTUIChoosingHighlightsOneButtonAndDimsOtherMessages(t *testing.T) {
	inColour(t)
	h := newTUIHarness(t)
	ctx := context.Background()
	h.ui.Post(ctx, Post{Text: "older", Buttons: [][]Button{{{Label: "Old", Data: "x:proj:1"}}}})
	h.ui.Post(ctx, Post{Text: "newer", Buttons: [][]Button{{{Label: "Go", Data: "x:proj:2"}}, {{Label: "Stop", Data: "x:proj:3"}}}})
	h.press(enter, tab, arrow(tea.KeyRight))
	h.m.refresh()
	v := h.m.View()
	for _, want := range []string{highlight.Render("[Stop]"), lipgloss.NewStyle().Render("[Go]"), dim.Render("[Old]")} {
		if !strings.Contains(v, want) {
			t.Errorf("the screen doesn't draw %q:\n%q", want, v)
		}
	}
	if s := h.screen(); !strings.Contains(s, "←/→ choose • enter tap • ↑/↓ other message • esc back") {
		t.Errorf("the key bar while choosing:\n%s", s)
	}
	lines := strings.Split(v, "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, highlight.Render("[Stop]")) })
	if middle := sidebarWidth + (h.m.w-sidebarWidth)/2; i < 1 || !strings.Contains(lines[i-1], strings.TrimSuffix(focus.Render("╰"), "\x1b[0m")) ||
		column(ansi.Strip(lines[i]), "[Go]") > middle {
		t.Errorf("the buttons should sit under their message's bubble, on the left, its border pink:\n%s", ansi.Strip(v))
	}
}

func TestTUIEscLeavesTheButtonsWithoutTapping(t *testing.T) {
	h := newTUIHarness(t)
	h.typeLine("/projects")
	h.waitFor(t, "[▶ other]")
	h.press(tab)
	if s := h.screen(); !strings.Contains(s, "←/→ choose") {
		t.Fatalf("Tab in the room didn't choose a button:\n%s", s)
	}
	h.press(escape)
	time.Sleep(200 * time.Millisecond)
	if s := h.screen(); strings.Contains(s, "works in other") || !strings.Contains(s, "enter type • esc back") {
		t.Errorf("Esc tapped, or didn't go back to the room:\n%s", s)
	}
}

func TestTUITabWithNoButtonsSaysSo(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, tab)
	if s := h.waitFor(t, "No buttons here"); !strings.Contains(s, "enter type • esc back") || strings.Contains(s, "tab buttons") {
		t.Errorf("Tab with no buttons should stay in the room:\n%s", s)
	}
}

func TestTUIQDoesntQuitWhileChoosingButCtrlCDoes(t *testing.T) {
	h := newTUIHarness(t)
	h.ui.Post(context.Background(), Post{Text: "pick", Buttons: [][]Button{{{Label: "A", Data: "x:proj:1"}}}})
	h.press(enter, tab, letter('q'))
	if h.stopped.Load() || !strings.Contains(h.screen(), "esc back") {
		t.Fatalf("q while choosing quit, or left the buttons:\n%s", h.screen())
	}
	_, cmd := h.m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !h.stopped.Load() || cmd == nil {
		t.Errorf("Ctrl+C while choosing: stopped %v, quit command %v", h.stopped.Load(), cmd != nil)
	}
}

func TestTUIAnAgentAnswersInThePaneItWasAskedIn(t *testing.T) {
	h := newTUIHarness(t)
	h.replyAs("product", "on it, **bold** plan")
	h.goTo(t, "proj")
	h.typeLine("@pm_bot add a health endpoint")
	s := h.waitFor(t, "on it, bold plan")
	if strings.Contains(s, "**bold**") || strings.Contains(s, "[proj]") {
		t.Errorf("the answer in proj's own pane:\n%s", s)
	}
	if !strings.Contains(h.prompts(), "Project: proj") || !strings.Contains(h.prompts(), "add a health endpoint") {
		t.Errorf("the turn wasn't about proj:\n%s", h.prompts())
	}
}

func TestTUICountsNewMessagesInEachRoom(t *testing.T) {
	h := newTUIHarness(t)
	ctx := context.Background()
	h.goTo(t, "proj")
	h.ui.Post(ctx, Post{As: "qa", Project: "other", Text: "PASS", Markdown: true})
	h.ui.Post(ctx, Post{As: "product", Project: "dm:product", Text: "one", Markdown: true})
	h.ui.Post(ctx, Post{As: "product", Project: "dm:product", Text: "two", Markdown: true})
	h.ui.Post(ctx, Post{As: "product", Project: "proj", Text: "seen here", Markdown: true})
	if h.row(t, "product").col != "2" || h.row(t, "other").col != "1" || !isAge(h.row(t, "proj").col) ||
		strings.Contains(h.screen(), "PASS") {
		t.Fatalf("posts in other and in product's DM, seen from proj:\n%s", h.screen())
	}
	h.goTo(t, "dm:product")
	h.ui.Post(ctx, Post{As: "qa", Project: "proj", Text: "later", Markdown: true})
	if !isAge(h.row(t, "product").col) || !strings.Contains(h.screen(), "two") || h.row(t, "proj").col != "1" {
		t.Errorf("after opening product's DM:\n%s", h.screen())
	}
	h.typeLine("mine")
	h.press(escape)
	h.goTo(t, "proj")
	if r := h.row(t, "product"); !isAge(r.col) {
		t.Errorf("the person's own line counts as new: %q", r.col)
	}
}

func TestTUIRepliesStayNextToWhatTheyAnswer(t *testing.T) {
	h := newTUIHarness(t)
	ctx := context.Background()
	h.goTo(t, "other")
	asked := h.ui.add(&tuiMsg{pane: "other", from: "@me", text: "question"})
	h.ui.Post(ctx, Post{As: "product", Project: "proj", Text: "answer", Markdown: true, ReplyTo: asked})
	h.ui.Post(ctx, Post{As: "qa", Project: "proj", Text: "card", Markdown: true})
	h.ui.Post(ctx, Post{Text: "nowhere in particular"})
	s := h.screen()
	if strings.Contains(s, "card") || !strings.Contains(s, "nowhere in particular") {
		t.Errorf("other's pane:\n%s", s)
	}
	lines := strings.Split(s, "\n")
	if i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "product [proj]") }); i < 0 || !strings.Contains(lines[i+1], "answer") {
		t.Errorf("the answer's bubble doesn't say it's about proj:\n%s", s)
	}
	if p, linkable := h.ui.Place(asked); p != "other" || linkable {
		t.Errorf("Place of a message in other = %q, %v", p, linkable)
	}
}

func TestTUIShowsWhoIsWorkingAndTapAnswers(t *testing.T) {
	h := newTUIHarness(t)
	stop := h.ui.Typing(context.Background(), "engineer", 0)
	if s := h.screen(); !strings.Contains(s, "engineer is working… 0:0") {
		t.Errorf("no working line:\n%s", s)
	}
	stop()
	stop()
	h.ui.answer("Nothing of order 7 is waiting for review any more.")
	s := h.screen()
	if strings.Contains(s, "is working") || !strings.Contains(s, "Nothing of order 7") {
		t.Errorf("after the turn and a tap's answer:\n%s", s)
	}
}

func TestTUIFilesAreWrittenAndShown(t *testing.T) {
	h := newTUIHarness(t)
	if _, err := h.ui.File(context.Background(), Post{As: "product", Text: "📄 **#3 Return IDs**"}, "0003-return-ids.html", []byte("<html>")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(h.room.cfg.WorkspaceRoot, ".agentroom", "view", "0003-return-ids.html")
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "<html>" {
		t.Fatalf("file %s: %q %v", path, raw, err)
	}
	if s := h.screen(); !strings.Contains(s, "0003-return-ids.html") {
		t.Errorf("the file's path isn't on screen:\n%s", s)
	}
}

func TestTUIRoomKeysInTheRoomListSendNothingAndSayToGoIn(t *testing.T) {
	keys := map[string]tea.KeyMsg{"tab": tab, "o": letter('o'), "/": letter('/'), "i": letter('i'), "m": letter('m')}
	for _, k := range tuiMenu {
		if k.key == 'r' { // r refreshes the room list
			continue
		}
		keys[string(k.key)] = letter(k.key)
	}
	for name, key := range keys {
		t.Run(name, func(t *testing.T) {
			h := newTUIHarness(t)
			h.ui.Post(context.Background(), Post{Project: "proj", Text: "pick", Buttons: [][]Button{{{Label: "A", Data: "x:proj:1"}}}})
			h.goTo(t, "proj")
			before := h.said("proj")
			h.press(key)
			s := h.waitFor(t, "Press Enter to go into the room first.")
			if h.said("proj") != before || !strings.Contains(s, "↑↓ move • enter room") || h.m.input.Value() != "" {
				t.Errorf("%s in the room list acted; proj holds:\n%s\nthe screen:\n%s", name, h.said("proj"), s)
			}
		})
	}
	t.Run("r", func(t *testing.T) {
		h := newTUIHarness(t)
		h.goTo(t, "proj")
		before := h.said("proj")
		h.press(letter('r'))
		s := h.screen()
		if h.said("proj") != before || h.m.mode != navigating || h.m.input.Value() != "" ||
			strings.Contains(s, "Press Enter to go into the room first.") || !strings.Contains(s, "r refresh") {
			t.Errorf("r in the room list didn't stay a refresh; proj holds:\n%s\nthe screen:\n%s", h.said("proj"), s)
		}
	})
}

func TestTUIEscGoesBackOneStepAtATime(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "other")
	h.press(enter, letter('c'))
	h.waitPanel(t, "PRDs", "No PRDs yet")
	h.press(letter('x'), enter)
	if s := h.screen(); !strings.Contains(s, "enter send") {
		t.Fatalf("Enter in the room didn't go to the input line:\n%s", s)
	}
	h.press(escape, letter('c'))
	h.waitPanel(t, "PRDs", "No PRDs yet")
	h.press(letter('x'), escape, letter('c'))
	if s := h.waitFor(t, "Press Enter to go into the room first."); h.ui.panel != nil {
		t.Errorf("c in the room list opened the panel:\n%s", s)
	}
	h.press(enter)
	if s := h.screen(); strings.Contains(s, "Press Enter to go into the room first.") {
		t.Errorf("the hint stays once in the room:\n%s", s)
	}
	if h.said("proj") != "" || h.said("other") != "" {
		t.Errorf("c sent into a room:\n%s\n%s", h.said("proj"), h.said("other"))
	}
}

func TestTUIUpInARoomScrollsItLineByLine(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	for i := range 50 {
		h.ui.add(&tuiMsg{pane: "proj", from: "qa", text: fmt.Sprintf("note %d", i)})
	}
	h.press(enter)
	before := h.screen()
	h.press(arrow(tea.KeyUp))
	after := h.screen()
	if after == before || !strings.Contains(after, "note 49") {
		t.Fatalf("one ↑ should scroll the room one line, not a page:\n%s", after)
	}
	h.press(arrow(tea.KeyUp), letter('k'), letter('k'), letter('k'), letter('k'))
	if s := h.screen(); strings.Contains(s, "note 49") || h.m.pane != "proj" || !strings.Contains(s, "enter type • esc back") {
		t.Errorf("↑ and k in the room should scroll it and stay in it:\n%s", s)
	}
	h.press(arrow(tea.KeyDown), letter('j'), letter('j'), letter('j'), letter('j'), letter('j'))
	if s := h.screen(); !strings.Contains(s, "note 49") {
		t.Errorf("↓ and j should scroll back down:\n%s", s)
	}
}

func TestTUIRoomListKeysInARoomSayToGoBack(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, letter('n'))
	if s := h.waitFor(t, "Press Esc to go back to the room list first."); h.m.input.Value() != "" || !strings.Contains(s, "enter type • esc back") {
		t.Errorf("n in a room acted:\n%s", s)
	}
}

func TestTUIHelpListsTheMenuLettersUnderARoomsKeys(t *testing.T) {
	h := newTUIHarness(t)
	h.press(letter('?'))
	h.waitPanel(t, "keys", "Keys in the room list")
	_, s := h.panel()
	room := strings.Index(s, "Keys in a room")
	if room < strings.Index(s, "Keys in the room list") {
		t.Fatalf("the help doesn't list a room's keys after the room list's:\n%s", s)
	}
	for _, k := range []string{"t /todos", "p /plans", "b /noodle", "a /projects", "w /where", "c /prd", "r /routines"} {
		if i := strings.Index(s, k); i < room {
			t.Errorf("the help doesn't list %q under a room's keys:\n%s", k, s)
		}
	}
	if strings.Contains(strings.ToLower(s), "f1") {
		t.Errorf("the help still names F-keys:\n%s", s)
	}
}

func TestTUIMenuLettersTypeWhileWriting(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, enter, letter('t'))
	if v := h.m.input.Value(); v != "t" {
		t.Errorf("t while writing: the line holds %q", v)
	}
	if s := h.screen(); strings.Contains(s, "/todos") {
		t.Errorf("t while writing sent /todos:\n%s", s)
	}
}

func TestTUIFKeysDoNothing(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	fkeys := []tea.KeyMsg{{Type: tea.KeyF1}, {Type: tea.KeyF2}, {Type: tea.KeyF3}, {Type: tea.KeyF4},
		{Type: tea.KeyF5}, {Type: tea.KeyF6}}
	h.press(fkeys...) // in the room list
	h.press(enter)
	h.press(fkeys...) // in the room
	h.press(enter)
	h.press(fkeys...) // on the input line
	time.Sleep(200 * time.Millisecond)
	s := h.screen()
	for _, k := range tuiMenu {
		if strings.Contains(s, k.cmd+" ") {
			t.Errorf("an F-key sent %s:\n%s", k.cmd, s)
		}
	}
	if v := h.m.input.Value(); v != "" {
		t.Errorf("F-keys while writing put %q on the line", v)
	}
}

func TestTUICtrlCStopsWhileWriting(t *testing.T) {
	h := newTUIHarness(t)
	h.press(enter, enter)
	_, cmd := h.m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !h.stopped.Load() || cmd == nil {
		t.Errorf("Ctrl+C while writing: stopped %v, quit command %v", h.stopped.Load(), cmd != nil)
	}
}

func TestTUIQQuitsFromTheListAndARoomButNotWhileWriting(t *testing.T) {
	for _, c := range []struct {
		where string
		keys  []tea.KeyMsg
		quits bool
	}{
		{"the room list", nil, true},
		{"a room", []tea.KeyMsg{enter}, true},
		{"the input line", []tea.KeyMsg{enter, enter}, false},
		{"the input line and back", []tea.KeyMsg{enter, enter, escape}, true},
	} {
		t.Run(c.where, func(t *testing.T) {
			h := newTUIHarness(t)
			h.press(c.keys...)
			_, cmd := h.m.Update(letter('q'))
			if h.stopped.Load() != c.quits || (c.quits && cmd == nil) {
				t.Errorf("q in %s: stopped %v, quit command %v; want stopped %v", c.where, h.stopped.Load(), cmd != nil, c.quits)
			}
			if !c.quits && h.m.input.Value() != "q" {
				t.Errorf("q in %s: the line holds %q", c.where, h.m.input.Value())
			}
		})
	}
}

func TestTUIRefreshFindsNewProjects(t *testing.T) {
	h := newTUIHarness(t)
	os.Mkdir(filepath.Join(h.room.cfg.WorkspaceRoot, "fresh"), 0o755)
	listed := func() bool { _, ok := listRows(h.m.View())["fresh"]; return ok }
	if listed() {
		t.Fatalf("the list shows fresh before r:\n%s", ansi.Strip(h.m.View()))
	}
	h.press(letter('r'))
	if !listed() {
		t.Errorf("after r:\n%s", ansi.Strip(h.m.View()))
	}
}

func TestTUIShowsTheThreeSections(t *testing.T) {
	h := newTUIHarness(t)
	h.room.state.SetActive("proj")
	h.addAgent(&AgentConfig{Name: "engineer"})
	s := h.screen()
	for _, want := range []string{"BOTS", "GROUPS", "n: new group", "PROJECTS"} {
		if !strings.Contains(s, want) {
			t.Errorf("the room list has no %q:\n%s", want, s)
		}
	}
	for _, name := range []string{"engineer", "product", "other", "proj"} {
		h.row(t, name)
	}
	if strings.Contains(s, "▶") {
		t.Errorf("the room list marks an active project:\n%s", s)
	}
	if !strings.Contains(s, "↑↓ move • enter room • n new group") {
		t.Errorf("the room list's keys:\n%s", s)
	}
	h.press(enter)
	if s := h.screen(); !strings.Contains(s, "enter type • esc back") {
		t.Errorf("a room's keys:\n%s", s)
	}
	h.press(enter)
	if s := h.screen(); !strings.Contains(s, "enter send • ctrl+enter new line • @ an agent • esc back") {
		t.Errorf("the input line's keys:\n%s", s)
	}
}

func TestTUIStartsWithTheTranscript(t *testing.T) {
	h := newTUIHarness(t)
	h.room.state.Append("proj", "@me", "earlier ask")
	h.room.state.Append("proj", "product", "earlier _answer_")
	h.room.state.SetActive("proj")
	ui := newTUI(h.room.cfg, h.room.state, func() {}, nil)
	m := newTUIModel(ui, ui.cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	s := ansi.Strip(m.View())
	if !strings.Contains(s, "earlier ask") || !strings.Contains(s, "earlier answer") || strings.Contains(s, "proj (") {
		t.Errorf("proj's pane after a restart:\n%s", s)
	}
}

// BenchmarkTUIRedraw is the redraw after a new message, in a pane holding 2000 or more
// messages already rendered once.
func BenchmarkTUIRedraw(b *testing.B) {
	cfg := &Config{WorkspaceRoot: b.TempDir()}
	ui := newTUI(cfg, LoadState(filepath.Join(b.TempDir(), "s.json")), func() {}, nil)
	for i := 0; i < 2000; i++ {
		ui.add(&tuiMsg{from: "product", text: "Step **" + strings.Repeat("x", i%40) + "** done, see `plan.md`.", md: i%2 == 0,
			buttons: [][]Button{{{Label: "Plan", Data: "run:-:plans"}}}})
	}
	m := newTUIModel(ui, ui.cfg)
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ui.add(&tuiMsg{from: "qa", text: "one more **new** one", md: true})
		m.refresh()
		_ = m.View()
	}
}

func TestTUIAPaneDrawsItsNewestMessages(t *testing.T) {
	h := newTUIHarness(t)
	for i := 0; i < paneKeep+3; i++ {
		h.ui.add(&tuiMsg{pane: h.m.pane, from: "qa", text: "note " + strconv.Itoa(i)})
	}
	h.screen()
	lines := map[string]bool{}
	for _, l := range strings.Split(ansi.Strip(h.m.shown), "\n") {
		lines[strings.Trim(l, " │")] = true
	}
	if !lines["… 3 older messages aren't shown"] || lines["note 2"] || !lines["note 3"] || !lines["note "+strconv.Itoa(paneKeep+2)] {
		t.Errorf("the pane's top:\n%s", ansi.Strip(h.m.shown[:300]))
	}
}

// said is what pane holds, one "from: text" line per message.
func (h *tuiHarness) said(pane string) string {
	h.ui.mu.Lock()
	defer h.ui.mu.Unlock()
	var b strings.Builder
	for _, m := range h.ui.msgs {
		if m.pane == pane {
			b.WriteString(m.from + ": " + m.text + "\n")
		}
	}
	return b.String()
}

// heard is what pane holds from others than the person, one "from: text" line per message.
func (h *tuiHarness) heard(pane string) string {
	var lines []string
	for _, l := range strings.SplitAfter(h.said(pane), "\n") {
		if !strings.HasPrefix(l, h.ui.user+": ") {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "")
}

// sayAndWait types text into pane and waits until pane shows want.
func (h *tuiHarness) sayAndWait(t *testing.T, pane, text, want string) {
	t.Helper()
	h.ui.say(pane, text)
	h.waitIn(t, pane, want)
}

func (h *tuiHarness) waitIn(t *testing.T, pane, want string) {
	t.Helper()
	waitFor(t, pane+" shows "+want, func() bool { return strings.Contains(h.said(pane), want) })
}

// notice is what the status line says, "" once it has gone.
func (h *tuiHarness) notice() string {
	h.ui.mu.Lock()
	defer h.ui.mu.Unlock()
	if time.Now().After(h.ui.until) {
		return ""
	}
	return h.ui.status
}

// sayAndNotice types text into pane and waits until the status line shows want. Neither the
// typed line nor its answer may show in any room.
func (h *tuiHarness) sayAndNotice(t *testing.T, pane, text, want string) {
	t.Helper()
	h.ui.mu.Lock()
	h.ui.status = ""
	h.ui.mu.Unlock()
	h.ui.say(pane, text)
	waitFor(t, "the notice "+want, func() bool { return strings.Contains(h.notice(), want) })
	h.ui.mu.Lock()
	defer h.ui.mu.Unlock()
	for _, m := range h.ui.msgs {
		if m.text == text || strings.Contains(m.text, want) {
			t.Errorf("%s left %s's message %q in %s", text, m.from, m.text, m.pane)
		}
	}
}

func (h *tuiHarness) file(name string) string {
	raw, _ := os.ReadFile(filepath.Join(h.bin, name))
	return string(raw)
}

func TestADMTurnRunsInTheWorkspaceWithItsOwnTranscript(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.replyAs("engineer", "eng here")
	h.room.state.SetActive("other")
	h.sayAndWait(t, "proj", "@pm_bot project question", "product: on it")
	h.sayAndWait(t, "dm:engineer", "private note for @pm_bot", "engineer: eng here")

	turns := h.turns()
	if len(turns) != 2 || !strings.HasPrefix(turns[1], "New messages in this chat") ||
		!strings.Contains(turns[1], "private note") || strings.Contains(turns[1], "project question") {
		t.Fatalf("the DM's turn, the second of:\n%s", strings.Join(turns, "----\n"))
	}
	if cwd := strings.TrimSpace(h.file("cwd")); cwd != h.room.cfg.WorkspaceRoot {
		t.Errorf("the DM's turn ran in %s, not the workspace %s", cwd, h.room.cfg.WorkspaceRoot)
	}
	if env, want := h.file("env"), "AGENTROOM_AGENT=engineer\nAGENTROOM_PROJECT=\nAGENTROOM_WORKSPACE="+h.room.cfg.WorkspaceRoot+"\n"; env != want {
		t.Errorf("the DM's turn was told:\n%s", env)
	}
	if !strings.Contains(h.file("system.txt"), "workspace folder "+h.room.cfg.WorkspaceRoot) {
		t.Errorf("the DM's system prompt: %s", h.file("system.txt"))
	}
	if !strings.HasPrefix(h.room.state.Session("engineer", "dm:engineer"), "fresh-1@") || h.room.state.Session("engineer", "other") != "" {
		t.Errorf("sessions: %v", h.room.state.Sessions)
	}

	h.sayAndWait(t, "proj", "@pm_bot and now?", "product: on it\n@")
	waitFor(t, "a third turn", func() bool { return len(h.turns()) == 3 })
	if last := h.turns()[2]; strings.Contains(last, "private note") || strings.Contains(last, "eng here") {
		t.Errorf("the DM leaked into proj's room:\n%s", last)
	}
}

func TestAGroupAnswersFromItsMembersOnly(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.addAgent(&AgentConfig{Name: "qa"})
	h.replyAs("engineer", "@qa can you check?")
	h.sayAndNotice(t, "proj", "/invite qa", "Usage: /invite <agent> … in a group")
	h.sayAndNotice(t, "proj", "/group core", "core has nobody yet")
	h.ui.say("group:core", "anyone?")
	waitFor(t, "the empty group's notice", func() bool { return h.notice() == nobodyHere })
	if said := h.said("group:core"); said != h.ui.user+": anyone?\n" {
		t.Errorf("core holds:\n%s", said)
	}
	h.sayAndNotice(t, "group:core", "/invite engineer nobody", "No agent nobody")
	h.sayAndNotice(t, "group:core", "/invite engineer", "core: @engineer.")

	// Like a project's room: a message that names no member is just said to the room.
	h.ui.say("group:core", "@pm_bot are you there?")
	h.ui.say("group:core", "morning all")
	time.Sleep(300 * time.Millisecond) // a turn would have started
	if n := len(h.turns()); n != 0 {
		t.Fatalf("%d turns for messages that name no member", n)
	}
	h.sayAndWait(t, "group:core", "@engineer status?", "engineer: @qa can you check?")
	if turn := h.turns()[0]; !strings.Contains(turn, "morning all") {
		t.Errorf("the engineer's turn didn't get the earlier messages:\n%s", turn)
	}
	time.Sleep(300 * time.Millisecond) // a handoff to qa, who isn't a member, would have started
	if n := len(h.turns()); n != 1 {
		t.Errorf("%d turns; only the engineer is in the group", n)
	}

	h.sayAndNotice(t, "group:core", "/invite qa", "core: @engineer, @qa.")
	h.replyAs("engineer", "ok")
	h.sayAndWait(t, "group:core", "@qa your turn", "qa: on it")
	if members, _ := h.room.state.Members("core"); strings.Join(members, ",") != "engineer,qa" {
		t.Errorf("members: %v", members)
	}
}

func TestGroupCommandsTakeAnAgentsNameOrHandle(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "qa"})
	h.sayAndNotice(t, "proj", "/group core @pm_bot qa", "core: @pm_bot, @qa.")
	for _, c := range [][2]string{
		{"/remove @PM_bot", "core: @qa."},
		{"/invite product", "core: @pm_bot, @qa."},
		{"/remove product @qa", "core has nobody yet"},
		{"/invite pm_bot", "core: @pm_bot."},
		{"/invite @nobody", "No agent @nobody. Agents: @pm_bot, @qa"},
	} {
		h.sayAndNotice(t, "group:core", c[0], c[1])
	}
	if members, _ := h.room.state.Members("core"); strings.Join(members, ",") != "product" {
		t.Errorf("core's members: %v", members)
	}
}

func TestGroupWithATakenNameNamesNoMemberOutsideIt(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.addAgent(&AgentConfig{Name: "qa"})
	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	inCore := h.said("group:core")
	h.sayAndNotice(t, "proj", "/group core qa", "There is a group core already. Open it to invite agents.")
	if members, _ := h.room.state.Members("core"); strings.Join(members, ",") != "engineer" || h.said("group:core") != inCore {
		t.Errorf("/group core from proj changed core: members %v, core holds:\n%s", members, h.said("group:core"))
	}
	if heard := h.heard("proj"); strings.Contains(heard, "engineer") {
		t.Errorf("proj heard core's members:\n%s", heard)
	}
	h.sayAndNotice(t, "group:core", "/group core qa", "core: @engineer, @qa.")
}

func TestTUIMOutsideAGroupRoomSaysWhereItWorks(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "dm:product")
	before := h.said("dm:product")
	h.press(enter, letter('m'))
	if s := h.waitFor(t, "m lists the members in a group room."); h.said("dm:product") != before {
		t.Errorf("m in a DM sent something:\n%s", s)
	}
}

func TestTelegramHasNoGroups(t *testing.T) {
	h := newHarness(t)
	h.room.onInbound(context.Background(), Inbound{Msg: 1, From: "@me", Text: "/group core product"})
	h.room.runs.Wait()
	if names := h.room.state.GroupNames(); len(names) != 0 {
		t.Errorf("groups made from Telegram: %v", names)
	}
}

func TestRenamingAGroupKeepsItsConversation(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	h.sayAndNotice(t, "proj", "/group crowd", "crowd has nobody")
	h.room.state.SetSession("engineer", "group:core", stamped(t, h.room, "engineer", "", "sess-core"))
	h.room.state.Append("group:core", "@me", "said before the rename")
	h.ui.say("group:core", "a note for whoever reads this")

	h.sayAndNotice(t, "group:core", "/rename core crowd", "There is a group crowd already")
	h.sayAndNotice(t, "group:core", "/rename core no/slash", "Usage: /rename")
	h.sayAndNotice(t, "group:core", "/rename nope crew", "No group nope")
	h.sayAndNotice(t, "group:core", "/rename core crew", "core is crew now")
	if h.said("group:core") != "" || !strings.Contains(h.said("group:crew"), "a note for whoever reads this") {
		t.Errorf("the room's messages didn't move:\ncore:\n%s\ncrew:\n%s", h.said("group:core"), h.said("group:crew"))
	}
	if _, ok := h.room.state.Members("core"); ok {
		t.Errorf("core is still a group: %v", h.room.state.GroupNames())
	}

	h.sayAndWait(t, "group:crew", "@engineer carry on", "engineer: on it")
	resumes := strings.Fields(h.file("resumes"))
	if len(resumes) != 1 || resumes[0] != "sess-core" || !strings.Contains(h.turns()[0], "said before the rename") {
		t.Errorf("the turn after the rename resumed %v with:\n%s", resumes, h.turns()[0])
	}
}

func TestDeletingAGroupForgetsIt(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	h.sayAndWait(t, "group:core", "@engineer remember the cache", "engineer: on it")
	waitFor(t, "engineer's turn to end", func() bool { return h.room.working("group:core") == "" }) // the answer shows before the turn ends
	h.sayAndNotice(t, "proj", "/ungroup core", "Deleted the group core")
	if _, ok := h.room.state.Members("core"); ok || h.said("group:core") != "" ||
		h.room.state.Session("engineer", "group:core") != "" {
		t.Fatalf("core after /ungroup: groups %v, sessions %v, pane:\n%s", h.room.state.GroupNames(),
			h.room.state.Sessions, h.said("group:core"))
	}
	for _, e := range h.room.state.Transcript() {
		if strings.Contains(e.Text, "remember the cache") {
			t.Errorf("the transcript kept %+v", e)
		}
	}

	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	h.sayAndWait(t, "group:core", "@engineer fresh start", "engineer: on it")
	if turns := h.turns(); strings.Contains(turns[len(turns)-1], "remember the cache") {
		t.Errorf("the new core remembers the old one:\n%s", turns[len(turns)-1])
	}
}

func TestAGroupStaysWhileAnAgentWorksInIt(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	h.setMode("wait")
	h.ui.say("group:core", "@engineer a long job")
	waitFor(t, "the turn to start", func() bool { return h.file("cwd") != "" })
	h.sayAndNotice(t, "proj", "/ungroup core", "An agent is still working in core, try again when it's done")
	h.sayAndNotice(t, "proj", "/rename core crew", "An agent is still working in core")
	if strings.Contains(h.heard("proj"), "engineer") {
		t.Errorf("proj heard who works in core:\n%s", h.heard("proj"))
	}
	os.WriteFile(filepath.Join(h.bin, "go"), nil, 0o644)
	waitFor(t, "the reply", func() bool { return strings.Contains(h.said("group:core"), "engineer: on it") })
	if _, ok := h.room.state.Members("core"); !ok {
		t.Errorf("core is gone")
	}
}

func TestTUIADMReachesOnlyItsAgent(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.replyAs("engineer", "eng in the workspace")
	h.goTo(t, "dm:engineer")
	h.typeLine("@pm_bot are you there?")
	s := h.waitFor(t, "eng in the workspace")
	if !strings.HasPrefix(h.header(), "engineer · private chat · a message starts engineer · works in the workspace") {
		t.Errorf("the DM's header:\n%s", s)
	}
	if n := len(h.turns()); n != 1 || !strings.Contains(h.file("env"), "AGENTROOM_AGENT=engineer") {
		t.Errorf("%d turns, the last by:\n%s", n, h.file("env"))
	}
}

func TestTUIMakesAGroupAndInvitesToIt(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.replyAs("engineer", "engineer here")
	h.press(letter('n'))
	if s := h.screen(); h.m.input.Value() != "" || !strings.Contains(s, "new group › name, then @agents") {
		t.Fatalf("n opens with the line %q:\n%s", h.m.input.Value(), s)
	}
	h.write("core")
	h.press(enter)
	h.waitHeader(t, "core · group: nobody yet · works in the workspace")
	if s := h.screen(); !h.listed("core") || strings.Contains(s, "n: new group") || !strings.Contains(s, "↑↓ move • enter room") {
		t.Errorf("the new group in the list:\n%s", s)
	}
	h.press(enter, letter('i'))
	if s := h.screen(); !strings.Contains(s, "invite to core ›") || h.status() != "@engineer  @pm_bot" {
		t.Fatalf("i in core:\n%s", s)
	}
	h.write("eng")
	h.press(enter)
	if v := h.m.input.Value(); v != "@engineer " {
		t.Fatalf("Enter on eng made the line %q", v)
	}
	h.press(enter)
	h.waitFor(t, "group: engineer · works in the workspace")
	h.typeLine("@engineer hello team")
	h.waitFor(t, "engineer here")
}

// status is the line above the input's box.
func (h *tuiHarness) status() string {
	lines := strings.Split(h.screen(), "\n")
	return strings.TrimSpace(ansi.Cut(lines[len(lines)-5], sidebarWidth, h.m.w))
}

func TestTUINewGroupsLabelOutlivesBackspace(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	before := h.said("proj")
	h.press(letter('n'), arrow(tea.KeyBackspace), arrow(tea.KeyBackspace), arrow(tea.KeyBackspace))
	if s := h.screen(); !strings.Contains(s, "new group ›") || h.said("proj") != before || h.m.input.Value() != "" {
		t.Fatalf("Backspace on the empty line, which holds %q:\n%s", h.m.input.Value(), s)
	}
	h.write("crew @p")
	h.press(enter)
	if v := h.m.input.Value(); v != "crew @pm_bot " {
		t.Fatalf("Enter on @p made the line %q", v)
	}
	h.press(enter)
	waitFor(t, "crew's notice", func() bool { return strings.Contains(h.notice(), "crew: @pm_bot.") })
	if h.said("proj") != before || h.said("group:crew") != "" {
		t.Errorf("/group crew left a message; proj holds:\n%s\ncrew holds:\n%s", h.said("proj"), h.said("group:crew"))
	}
}

func TestTUIInviteInAGroupRoomPicksAgentsFromTheList(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.addAgent(&AgentConfig{Name: "qa"})
	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	h.goTo(t, "group:core")
	h.press(enter, letter('i'))
	if got := h.status(); got != "@pm_bot  @qa" {
		t.Fatalf("the list in core leaves out its member engineer: %q", got)
	}
	h.write("pm")
	if got := h.status(); got != "@pm_bot" {
		t.Fatalf("pm, with no @, lists %q", got)
	}
	h.press(enter)
	h.write("q")
	if got := h.status(); got != "@qa" {
		t.Fatalf("q after @pm_bot lists %q", got)
	}
	h.press(enter)
	if v := h.m.input.Value(); v != "@pm_bot @qa " {
		t.Fatalf("two picks made the line %q", v)
	}
	h.press(enter)
	waitFor(t, "the invite's notice", func() bool { return strings.Contains(h.notice(), "core: @engineer, @pm_bot, @qa.") })
	if members, _ := h.room.state.Members("core"); strings.Join(members, ",") != "engineer,product,qa" {
		t.Errorf("core's members: %v", members)
	}
	if s := h.screen(); !strings.Contains(s, "enter type • esc back") {
		t.Errorf("after the invite, the room should have the keys:\n%s", s)
	}
}

func TestTUIInviteOutsideAGroupRoomSaysWhereItWorks(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "dm:product")
	h.press(enter, letter('i'))
	if s := h.waitFor(t, "i invites agents in a group room."); h.m.input.Focused() {
		t.Errorf("i in a DM opened the input line:\n%s", s)
	}
}

func TestTUIEscCancelsAPromptWithoutSending(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	h.goTo(t, "group:core")
	before := h.said("group:core")
	for _, c := range []struct {
		keys       []tea.KeyMsg
		line, back string
	}{
		{[]tea.KeyMsg{letter('n')}, "crew", "↑↓ move • enter room"},
		{[]tea.KeyMsg{letter('e')}, "crew", "↑↓ move • enter room"},
		{[]tea.KeyMsg{enter, letter('i')}, "pm", "enter type • esc back"},
	} {
		h.press(c.keys...)
		h.write(c.line)
		h.press(escape)
		if s := h.screen(); !strings.Contains(s, c.back) || h.m.input.Value() != "" {
			t.Errorf("Esc after %q should go back to where the prompt opened, line emptied (%q):\n%s", c.line, h.m.input.Value(), s)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if members, _ := h.room.state.Members("core"); h.said("group:core") != before || strings.Join(members, ",") != "engineer" || len(h.room.state.GroupNames()) != 1 {
		t.Errorf("a cancelled prompt acted: groups %v, core's members %v, core holds:\n%s", h.room.state.GroupNames(), members, h.said("group:core"))
	}
}
func TestTUIDeletesAGroupOnlyWhenYouSayYes(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.typeLine("/group core engineer")
	h.waitHeader(t, "core · group: engineer") // each command runs on its own; the later one must open last
	h.typeLine("/group crew engineer")
	h.waitHeader(t, "crew · group: engineer")
	h.press(escape)
	h.goTo(t, "group:core")
	h.typeLine("@engineer an old word")
	h.waitFor(t, "on it") // its answer
	h.press(escape, escape, letter('d'))
	if s := h.screen(); !strings.Contains(s, "Delete group core? y/n") {
		t.Fatalf("d on core:\n%s", s)
	}
	h.press(letter('n'))
	if s := h.screen(); strings.Contains(s, "Delete group") || !h.listed("core") {
		t.Fatalf("after n:\n%s", s)
	}
	h.press(letter('d'), letter('y'))
	waitFor(t, "core to go", func() bool { _, ok := h.room.state.Members("core"); return !ok })
	s := h.waitFor(t, "Deleted the group core")
	if h.listed("core") || !strings.HasPrefix(h.header(), "crew · group: engineer") {
		t.Errorf("after y, the next group down should be open:\n%s", s)
	}
	h.typeLine("/group core engineer")
	if s := h.waitHeader(t, "core · group: engineer"); strings.Contains(s, "an old word") {
		t.Errorf("the new core shows the old one's messages:\n%s", s)
	}
	h.press(escape)
	h.goTo(t, "proj")
	h.press(letter('d'))
	if s := h.screen(); !strings.Contains(s, "d deletes a group") || strings.Contains(s, "Delete group") {
		t.Errorf("d on a project:\n%s", s)
	}
}

func TestTUIRenamesAGroupWithE(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.typeLine("/group core engineer")
	h.waitHeader(t, "core · group: engineer")
	h.typeLine("@engineer kept across the rename")
	h.waitFor(t, "on it")
	h.press(escape, escape, letter('e'))
	if s := h.screen(); h.m.input.Value() != "" || !strings.Contains(s, "rename core › new name") {
		t.Fatalf("e opens with the line %q:\n%s", h.m.input.Value(), s)
	}
	h.write("crew")
	h.press(enter)
	s := h.waitFor(t, "core is crew now")
	if !strings.HasPrefix(h.header(), "crew · group: engineer") || !strings.Contains(s, "kept across the rename") || h.listed("core") {
		t.Errorf("after the rename:\n%s", s)
	}
}
func TestTUIDotsShowWhileAnAgentWorks(t *testing.T) {
	h := newTUIHarness(t)
	h.typeLine("/group core product")
	h.waitHeader(t, "core · group: product")
	h.setMode("wait")
	h.typeLine("@pm_bot take your time")
	waitFor(t, "the turn to start", func() bool { return h.file("cwd") != "" })
	for _, name := range []string{"product", "core"} {
		if r := h.row(t, name); !working(r) {
			t.Errorf("%s's row doesn't show its agent working: %q", name, r.glyph)
		}
	}
	os.WriteFile(filepath.Join(h.bin, "go"), nil, 0o644)
	h.waitFor(t, "on it")
	waitFor(t, "the dots to go", func() bool { return !working(h.row(t, "product")) && !working(h.row(t, "core")) })
}

// working reports whether r's glyph is one a working room's dot pulses through.
func working(r listRow) bool { return slices.Contains(roomLooks[roomWorking].frames, r.glyph) }

func (h *tuiHarness) write(s string) { h.press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }

func TestTUIAtSuggestsAgentsAndEnterCompletes(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.goTo(t, "proj")
	h.press(enter, enter)
	h.write("ask @p")
	if s := h.status(); !strings.Contains(s, "@pm_bot") || strings.Contains(s, "@engineer") {
		t.Fatalf("@p should list pm_bot alone:\n%s", h.screen())
	}
	h.press(enter)
	if v := h.m.input.Value(); v != "ask @pm_bot " || strings.Contains(h.said("proj"), "ask") {
		t.Fatalf("Enter with the list open should complete, not send; the line is %q, proj holds:\n%s", v, h.said("proj"))
	}
	if s := h.screen(); strings.Contains(s, "esc close the list") {
		t.Errorf("the list is still open after the space:\n%s", s)
	}
	h.write("about the cache")
	h.press(enter)
	h.waitFor(t, "on it")
	if !strings.Contains(h.prompts(), "ask @pm_bot about the cache") || !strings.Contains(h.file("env"), "AGENTROOM_AGENT=product") {
		t.Errorf("the completed mention reached:\n%s\n%s", h.file("env"), h.prompts())
	}
}

func TestTUIAtListsAGroupsMembersFirstAndEscClosesIt(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.addAgent(&AgentConfig{Name: "qa"})
	h.typeLine("/group core qa")
	h.waitHeader(t, "core · group: qa")
	h.press(enter)
	h.write("@")
	s := h.status()
	if i, j, k := strings.Index(s, "@qa"), strings.Index(s, "@engineer"), strings.Index(s, "@pm_bot"); i < 0 || j < i || k < j {
		t.Fatalf("@ in core should list qa, then the others:\n%s", h.screen())
	}
	h.press(tab, tab, tea.KeyMsg{Type: tea.KeyShiftTab})
	if v := h.m.input.Value(); v != "@" {
		t.Fatalf("Tab and Shift+Tab should only move the highlight; the line is %q", v)
	}
	if s := h.screen(); !strings.Contains(s, "enter pick • tab/shift+tab choose • esc close the list") {
		t.Errorf("the list's keys:\n%s", s)
	}
	h.press(enter)
	if v := h.m.input.Value(); v != "@engineer " {
		t.Fatalf("Tab, Tab, Shift+Tab then Enter made the line %q", v)
	}
	// The highlight goes round: past the last agent to the first, before the first to the last.
	h.write("@")
	h.press(tab, tab, tab, enter)
	if v := h.m.input.Value(); v != "@engineer @qa " {
		t.Fatalf("Tab past the last agent should come back to the first; the line is %q", v)
	}
	h.write("@")
	h.press(tea.KeyMsg{Type: tea.KeyShiftTab}, enter)
	if v := h.m.input.Value(); v != "@engineer @qa @pm_bot " {
		t.Fatalf("Shift+Tab on the first agent should go to the last; the line is %q", v)
	}
	h.m.input.Reset()
	h.write("@q")
	h.press(escape)
	if s := h.screen(); strings.Contains(s, "esc close the list") || !h.m.input.Focused() {
		t.Fatalf("the first Esc should close the list and keep the line:\n%s", s)
	}
	h.press(escape)
	if s := h.screen(); h.m.input.Focused() || !strings.Contains(s, "enter type • esc back") {
		t.Errorf("the second Esc should go back to the room:\n%s", s)
	}
}

func TestTUIKeysTypedFastAllCount(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "dm:product")
	h.press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("jj")})
	if h.m.pane != "proj" {
		t.Errorf("jj from product's DM opened %q", h.m.pane)
	}
	h.press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ncore")})
	if s := h.screen(); h.m.input.Value() != "core" || !strings.Contains(s, "new group › core") {
		t.Errorf("n then core, typed fast, made the line %q:\n%s", h.m.input.Value(), s)
	}
}

func TestTUIARowCutsItsNameNeverItsCount(t *testing.T) {
	h := newTUIHarness(t)
	long := "a-project-with-a-very-long-name"
	os.Mkdir(filepath.Join(h.room.cfg.WorkspaceRoot, long), 0o755)
	h.goTo(t, "proj")
	for range 120 {
		h.ui.Post(context.Background(), Post{As: "qa", Project: long, Text: "note"})
	}
	stop := h.ui.Typing(context.Background(), "qa", h.ui.add(&tuiMsg{pane: long, from: "@me", text: "go"}))
	defer stop()
	var r listRow
	for name, row := range h.rows() {
		if strings.HasPrefix(name, "a-project") {
			r = row
		}
	}
	if r.col != "99+" || !strings.HasSuffix(r.name, "…") || !working(r) {
		t.Errorf("the long project's row: %+v\n%s", r, h.screen())
	}
}

func TestTUIAProjectNamedDMIsAProjectsRoom(t *testing.T) {
	h := newTUIHarness(t)
	os.Mkdir(filepath.Join(h.room.cfg.WorkspaceRoot, "dm"), 0o755)
	h.goTo(t, "dm")
	h.typeLine("@pm_bot hi")
	h.waitFor(t, "on it")
	if turns := h.turns(); len(turns) != 1 || !strings.HasPrefix(turns[0], "Project: dm\n") {
		t.Errorf("a message in the dm project's room made:\n%s", strings.Join(turns, "----\n"))
	}
}

func TestResetInADMResetsTheDM(t *testing.T) {
	h := newTUIHarness(t)
	h.room.state.SetSession("product", "dm:product", "sess-dm")
	h.room.state.SetSession("product", "proj", "sess-proj")
	h.sayAndNotice(t, "dm:product", "/reset", "🧹 Fresh session in this chat for product.")
	if got := h.room.state.Session("product", "dm:product"); got != "" {
		t.Errorf("the DM's session is still %q", got)
	}
	if got := h.room.state.Session("product", "proj"); got != "sess-proj" {
		t.Errorf("the project's session became %q, want sess-proj", got)
	}
}

// ask types text into pane and waits for the agent turn it starts to end.
func (h *tuiHarness) ask(t *testing.T, pane, text string) {
	t.Helper()
	n := len(h.turns())
	h.ui.say(pane, text)
	waitFor(t, "a turn for "+text, func() bool { return len(h.turns()) == n+1 && h.room.working(pane) == "" })
}

// lastResume is the session the latest turn resumed, "" for a fresh one.
func (h *tuiHarness) lastResume() string {
	resumes := strings.Split(h.file("resumes"), "\n")
	return resumes[len(resumes)-2]
}

func TestADMWorksInTheProjectUsePicks(t *testing.T) {
	h := newTUIHarness(t)
	root := h.room.cfg.WorkspaceRoot
	h.room.state.SetActive("other")
	h.ask(t, "dm:product", "first")
	if cwd := strings.TrimSpace(h.file("cwd")); cwd != root || h.file("env") != "AGENTROOM_AGENT=product\nAGENTROOM_PROJECT=\nAGENTROOM_WORKSPACE="+root+"\n" {
		t.Fatalf("before /use the DM's turn ran in %s, told:\n%s", cwd, h.file("env"))
	}

	h.sayAndNotice(t, "dm:product", "/use nope", "❌")
	h.sayAndNotice(t, "dm:product", "/use proj", "📌 This chat works in proj now.")
	h.ask(t, "dm:product", "second")
	env := h.file("env")
	if cwd := strings.TrimSpace(h.file("cwd")); cwd != filepath.Join(root, "proj") ||
		!strings.Contains(env, "AGENTROOM_PROJECT=proj\n") || !strings.Contains(env, "AGENTROOM_OUTBOX=") {
		t.Errorf("after /use proj the DM's turn ran in %s, told:\n%s", cwd, env)
	}
	if !strings.Contains(h.file("system.txt"), "(project name: proj)") || !strings.Contains(h.turns()[1], "second") {
		t.Errorf("after /use proj the turn's system prompt:\n%s\nprompt:\n%s", h.file("system.txt"), h.turns()[1])
	}
	if got := h.lastResume(); got != "" {
		t.Errorf("the turn in proj resumed %q, a session from the workspace", got)
	}
	h.ask(t, "dm:product", "third")
	if got := h.lastResume(); got != "fresh-1" {
		t.Errorf("the next turn in proj resumed %q, want its own session fresh-1", got)
	}
	h.sayAndNotice(t, "dm:product", "/noodle", "🍜 Noodle for proj: stopped · /noodle start|stop [project]")

	h.sayAndNotice(t, "dm:product", "/use", "📌 This chat works in the workspace now.")
	h.ask(t, "dm:product", "fourth")
	if cwd := strings.TrimSpace(h.file("cwd")); cwd != root || !strings.Contains(h.file("env"), "AGENTROOM_PROJECT=\n") {
		t.Errorf("after a bare /use the DM's turn ran in %s, told:\n%s", cwd, h.file("env"))
	}
	if got := h.lastResume(); got != "" {
		t.Errorf("back in the workspace the turn resumed %q, a session from proj", got)
	}
	if got := h.room.state.ActiveProject(); got != "other" {
		t.Errorf("/use in a DM moved the active project to %q", got)
	}
}

// fakeNoodle makes Noodle a loop that ends on Ctrl+C, and kills proj's loop if the test leaves
// it running.
func (h *tuiHarness) fakeNoodle(t *testing.T) {
	h.room.cfg.NoodleCmd = []string{"sh", "-c", "trap 'exit 0' INT; while :; do sleep 0.1; done"}
	t.Cleanup(func() {
		dir, outbox, _ := h.room.loops.paths("proj")
		if pid := loopPID(dir, outbox); pid != 0 {
			syscall.Kill(-pid, syscall.SIGKILL)
		}
	})
}

// Starting and stopping Noodle isn't conversation: typed, /noodle and its answers show only in
// the status line.
func TestTUINoodleAnswersWithANotice(t *testing.T) {
	h := newTUIHarness(t)
	h.fakeNoodle(t)
	h.sayAndNotice(t, "proj", "/noodle start", "🍜 Noodle started for proj on agentroom's default Claude account. Log: ")
	if !h.room.loops.Running("proj") {
		t.Fatal("/noodle start started no loop")
	}
	h.sayAndNotice(t, "proj", "/noodle", "🍜 Noodle for proj: running · /noodle start|stop [project]")
	h.sayAndNotice(t, "proj", "/noodle stop", "🛑 Stopping Noodle for proj.")
	waitFor(t, "the loop to stop", func() bool { return !h.room.loops.Running("proj") })
	h.sayAndNotice(t, "proj", "/noodle stop", "❌ noodle is not running for proj")
	if said := h.said("proj"); said != "" {
		t.Errorf("proj holds:\n%s", said)
	}
}

// b asks in the status line, as d does for a group: y starts Noodle for the room's project, or
// stops it while it runs, and any other key cancels. Its answer is a notice, as typed /noodle's.
func TestTUIBAsksBeforeItStartsOrStopsNoodle(t *testing.T) {
	h := newTUIHarness(t)
	h.fakeNoodle(t)
	h.goTo(t, "proj")
	h.press(enter, letter('b'))
	if got := h.status(); got != "Start Noodle for proj? y/n" || !strings.Contains(h.screen(), "y start • any other key cancels") {
		t.Fatalf("b in proj asks %q:\n%s", got, h.screen())
	}
	h.press(letter('n'))
	time.Sleep(200 * time.Millisecond)
	if s := h.screen(); h.room.loops.Running("proj") || strings.Contains(s, "Noodle for proj?") || !strings.Contains(s, "enter type • esc back") {
		t.Fatalf("n started Noodle, or still asks:\n%s", s)
	}
	h.press(letter('b'), letter('y'))
	waitFor(t, "the loop to start", func() bool { return h.room.loops.Running("proj") })
	waitFor(t, "its notice", func() bool { return strings.HasPrefix(h.notice(), "🍜 Noodle started for proj") })
	h.press(letter('b'))
	if got := h.status(); got != "Stop Noodle for proj? y/n" {
		t.Fatalf("b while Noodle runs asks %q", got)
	}
	h.press(letter('y'))
	waitFor(t, "the loop to stop", func() bool { return !h.room.loops.Running("proj") })
	if got := h.notice(); got != "🛑 Stopping Noodle for proj." {
		t.Errorf("the notice after stopping: %q", got)
	}
	if said := h.said("proj"); said != "" {
		t.Errorf("b left messages in proj:\n%s", said)
	}

	h.goTo(t, "dm:product")
	h.press(enter, letter('b'))
	waitFor(t, "the no-project notice", func() bool { return h.notice() == "No project here. /use <name> picks one." })
	h.sayAndNotice(t, "dm:product", "/use proj", "📌 This chat works in proj now.")
	h.press(letter('b'))
	if got := h.status(); got != "Start Noodle for proj? y/n" {
		t.Errorf("b in a DM that works in proj asks %q", got)
	}
	h.press(escape)
	if h.said("dm:product") != "" || h.m.mode != inRoom {
		t.Errorf("Esc should only cancel the question; the DM holds:\n%s", h.said("dm:product"))
	}
}

func TestADMWithNoProjectNeverFallsBackToTheActiveOne(t *testing.T) {
	h := newTUIHarness(t)
	h.room.state.SetActive("proj")
	h.sayAndNotice(t, "dm:product", "/noodle", "No project here. /use <name> picks one.")
	h.sayAndShow(t, "dm:product", "/where", "where · workspace", "This chat works in the workspace. /use <project> picks a project.")
}

func TestAProjectsRoomIsItsProject(t *testing.T) {
	h := newTUIHarness(t)
	h.room.state.SetActive("proj")
	h.goTo(t, "other")
	h.sayAndNotice(t, "other", "/noodle", "Noodle for other: stopped")
	h.sayAndNotice(t, "other", "/use proj", "This room is other already. /use picks the project of a DM or a group.")
	h.sayAndShow(t, "other", "/where", "where · other", "📂 This room is other.")
	h.ask(t, "other", "@pm_bot hi")
	if cwd := strings.TrimSpace(h.file("cwd")); cwd != filepath.Join(h.room.cfg.WorkspaceRoot, "other") {
		t.Errorf("a turn in other's room after /use proj ran in %s", cwd)
	}
	if got := h.room.state.ActiveProject(); got != "proj" {
		t.Errorf("/use in a project's room moved the active project to %q", got)
	}
}

func TestAGroupKeepsItsProjectWhenRenamedAndLosesItWhenDeleted(t *testing.T) {
	h := newTUIHarness(t)
	root := h.room.cfg.WorkspaceRoot
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.sayAndNotice(t, "proj", "/group core engineer", "core: @engineer.")
	h.sayAndNotice(t, "group:core", "/use other", "This chat works in other now.")
	h.sayAndNotice(t, "group:core", "/rename core crew", "core is crew now")
	h.ask(t, "group:crew", "@engineer after the rename")
	if cwd := strings.TrimSpace(h.file("cwd")); cwd != filepath.Join(root, "other") {
		t.Errorf("the renamed group's turn ran in %s, want other", cwd)
	}

	h.sayAndNotice(t, "proj", "/ungroup crew", "Deleted the group crew")
	h.sayAndNotice(t, "proj", "/group crew engineer", "crew: @engineer.")
	h.ask(t, "group:crew", "@engineer a new crew")
	if cwd := strings.TrimSpace(h.file("cwd")); cwd != root {
		t.Errorf("a new group by a deleted one's name ran in %s, want the workspace", cwd)
	}
}

func TestTUIHeaderSaysWhereTheRoomWorks(t *testing.T) {
	h := newTUIHarness(t)
	h.room.state.SetActive("other")
	h.goTo(t, "proj")
	if s := h.screen(); h.header() != "proj · project · works in proj" || strings.Contains(s, "active project") {
		t.Errorf("proj's header:\n%s", s)
	}
	h.press(escape)
	h.goTo(t, "dm:product")
	h.waitHeader(t, "product · private chat · a message starts product · works in the workspace")
	h.typeLine("/use proj")
	h.waitHeader(t, "product · private chat · a message starts product · works in proj")
	h.typeLine("/use")
	h.waitHeader(t, "product · private chat · a message starts product · works in the workspace")
}

// noodleLine is the open room's header line about Noodle, under where the room works.
func (h *tuiHarness) noodleLine() string {
	lines := strings.Split(h.screen(), "\n")
	return strings.TrimSpace(ansi.Cut(lines[3], sidebarWidth+1, h.m.w-1))
}

// The header says whether Noodle runs for the room's project, in a project's room and in a DM or
// a group that works in one, and stays as tall in a room that works in the workspace.
func TestTUIHeaderSaysWhetherNoodleRuns(t *testing.T) {
	inColour(t)
	h := newTUIHarness(t)
	h.fakeNoodle(t)
	h.goTo(t, "proj")
	if got := h.noodleLine(); got != "noodle: stopped   b start" {
		t.Errorf("proj's noodle line while stopped: %q", got)
	}
	rule := lineWith(strings.Split(h.screen(), "\n"), "├")
	h.press(enter, letter('b'), letter('y'))
	waitFor(t, "the loop to start", func() bool { return h.room.loops.Running("proj") })
	want := "noodle: running · since " + time.Now().Format("15:04") + "   b stop"
	if got := h.noodleLine(); got != want {
		t.Errorf("proj's noodle line while running: %q, want %q", got, want)
	}
	if v := h.m.View(); !strings.Contains(v, strings.TrimSuffix(fg("42").Render("noodle: running"), "\x1b[0m")) {
		t.Errorf("the running line isn't green:\n%q", v)
	}
	h.goTo(t, "dm:product")
	if got, at := h.noodleLine(), lineWith(strings.Split(h.screen(), "\n"), "├"); got != "" || at != rule {
		t.Errorf("a DM in the workspace: noodle line %q, its rule on line %d, proj's on %d", got, at, rule)
	}
	h.sayAndNotice(t, "dm:product", "/use proj", "📌 This chat works in proj now.")
	if got := h.noodleLine(); !strings.HasPrefix(got, "noodle: running · since ") {
		t.Errorf("a DM that works in proj: %q", got)
	}
}

func TestWhereInADMResetsOnlyThatAgent(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.goTo(t, "dm:product")
	h.typeLine("/use proj")
	h.waitFor(t, "This chat works in proj now")
	h.typeLine("/where")
	s := h.waitFor(t, "[🧹 Reset product]")
	if strings.Contains(s, "Reset engineer") {
		t.Errorf("/where offered Reset for an agent who does not speak here:\n%s", s)
	}
}

func TestNoodleHonorsAProjectTag(t *testing.T) {
	h := newTUIHarness(t)
	h.sayAndNotice(t, "proj", "/noodle #other", "🍜 Noodle for other: stopped")
	h.sayAndNotice(t, "proj", "/noodle #missing", "❌")
}

func TestNoodleStartReportsALoopThatExitsImmediately(t *testing.T) {
	h := newTUIHarness(t)
	h.room.cfg.NoodleCmd = []string{"sh", "-c", "echo gone >&2; exit 1"}
	h.sayAndNotice(t, "proj", "/noodle start", "❌ noodle for proj exited. Log: ")
	if h.room.loops.Running("proj") {
		t.Error("a loop that exited is still running")
	}
}

func TestTUIStopAsksThenStopsTheWorkingAgent(t *testing.T) {
	h := newTUIHarness(t)
	h.room.cfg.DefaultAgent = "product"
	h.setMode("wait")
	h.room.state.SetSession("product", "proj", stamped(t, h.room, "product", "proj", "old-sess"))
	h.goTo(t, "proj")
	h.press(enter, letter('s'))
	if got := h.notice(); !strings.Contains(got, "Nobody is working on a turn here.") {
		t.Errorf("s with nobody working: %q", got)
	}
	h.ui.say("proj", "hello")
	waitFor(t, "the turn to start", func() bool { return strings.Contains(h.file("resumes"), "old-sess") })
	h.press(letter('s'))
	if got := h.status(); got != "Stop product? y/n" {
		t.Fatalf("s asked %q", got)
	}
	h.press(letter('n'))
	if !h.room.busy("product", "proj") {
		t.Fatal("n stopped the turn")
	}
	h.press(letter('s'), letter('y'))
	if s := h.waitFor(t, "stopped product's turn"); !strings.Contains(s, "stopped product's turn") {
		t.Fatalf("the room showed:\n%s", s)
	}
	waitFor(t, "the turn to end", func() bool { return !h.room.busy("product", "proj") })
	if got := h.room.state.Session("product", "proj"); !strings.HasPrefix(got, "old-sess@") {
		t.Errorf("session after stop = %q, want it kept", got)
	}
}

func TestTUIPingsWhenAnAgentNeedsYou(t *testing.T) {
	h := newTUIHarness(t)
	var pings []string
	h.m.ping = func(text string) error {
		pings = append(pings, text)
		return nil
	}
	h.goTo(t, "proj")
	h.screen()
	ctx := context.Background()
	h.ui.Post(ctx, Post{As: "product", Project: "proj", Text: "watching this"})
	h.screen()
	if len(pings) != 0 {
		t.Errorf("a reply in the open room pinged %q", pings)
	}
	h.ui.Post(ctx, Post{As: "product", Project: "other", Text: "look at the log\nand the rest"})
	h.screen()
	if len(pings) != 1 || pings[0] != "product in other: look at the log" {
		t.Fatalf("another room: %q", pings)
	}
	h.ui.Post(ctx, Post{As: "product", Project: "other", Text: "again"})
	h.screen()
	if len(pings) != 1 {
		t.Fatalf("a burst pinged %q", pings)
	}
	h.m.pinged["other"] = time.Now().Add(-pingGap - time.Second)
	h.ui.Post(ctx, Post{As: "product", Project: "other", Text: "later"})
	h.screen()
	if len(pings) != 2 || pings[1] != "product in other: later" {
		t.Fatalf("after the quiet: %q", pings)
	}
	h.ui.Post(ctx, Post{As: "product", Project: "proj", Text: "approve this", Buttons: [][]Button{{{Label: "Approve", Data: "plan-ok:proj:1"}}}})
	h.screen()
	if len(pings) != 3 || pings[2] != "product in proj: approve this" {
		t.Fatalf("a card while the room is open: %q", pings)
	}
	h.m.pinged["proj"] = time.Now().Add(-pingGap - time.Second)
	h.m.Update(tea.BlurMsg{})
	h.ui.Post(ctx, Post{As: "product", Project: "proj", Text: "while you were away"})
	h.screen()
	if len(pings) != 4 || pings[3] != "product in proj: while you were away" {
		t.Fatalf("the open room in the background: %q", pings)
	}
	h.m.Update(tea.FocusMsg{})
	h.m.cfg.Notify = "off"
	h.ui.Post(ctx, Post{As: "product", Project: "other", Text: "quiet"})
	h.screen()
	if len(pings) != 4 {
		t.Errorf("notify off still pinged %q", pings)
	}
}

func TestAFollowUpAfterUseRunsInTheNewProject(t *testing.T) {
	h := newTUIHarness(t)
	h.room.state.SetSession("product", "dm:product", stamped(t, h.room, "product", "", "old-sess"))
	h.setMode("wait")
	h.goTo(t, "dm:product")
	h.ui.say("dm:product", "first")
	waitFor(t, "the first turn to start", func() bool { return strings.Contains(h.file("resumes"), "old-sess") })
	h.sayAndNotice(t, "dm:product", "/use proj", "📌 This chat works in proj now.")
	h.ui.say("dm:product", "second")
	h.waitIn(t, "dm:product", "pick this up next")
	if err := os.WriteFile(filepath.Join(h.bin, "go"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both turns", func() bool { return len(h.turns()) >= 2 })
	want := filepath.Join(h.room.cfg.WorkspaceRoot, "proj")
	if cwd := strings.TrimSpace(h.file("cwd")); cwd != want {
		t.Errorf("the follow-up ran in %s, want %s", cwd, want)
	}
	if got := h.lastResume(); got != "" {
		t.Errorf("the follow-up resumed %q, a session from before /use", got)
	}
}

func TestTUIAResetButtonInADMResetsTheDM(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "dm:product")
	h.typeLine("/use proj")
	h.waitFor(t, "This chat works in proj now")
	h.room.state.SetSession("product", "dm:product", "sess-dm")
	h.room.state.SetSession("product", "proj", "sess-proj")
	h.typeLine("/where")
	h.waitFor(t, "[🧹 Reset product]")
	h.press(tab, enter)
	if got := h.status(); got != "Give product a fresh session? It forgets this project's conversation. y/n" {
		t.Fatalf("Reset asks %q", got)
	}
	h.press(letter('y'))
	h.waitFor(t, "Fresh session in this chat for product.")
	if dm, proj := h.room.state.Session("product", "dm:product"), h.room.state.Session("product", "proj"); dm != "" || proj != "sess-proj" {
		t.Errorf("after the tap the DM's session is %q and proj's %q, want \"\" and sess-proj", dm, proj)
	}
}

func TestTUINewOpensTheNewProjectsRoom(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "dm:product")
	h.typeLine("/new fresh")
	s := h.waitHeader(t, "fresh · project · works in fresh")
	if h.status() != "🆕 Created fresh (git init). Its backlog is the workspace's." {
		t.Errorf("the status line after /new:\n%s", s)
	}
	if h.said("dm:product") != "" || h.said("fresh") != "" {
		t.Errorf("/new left messages; the DM holds:\n%s\nfresh holds:\n%s", h.said("dm:product"), h.said("fresh"))
	}
}

// inColour draws in 256 colours for the rest of the test, as a terminal would.
func inColour(t *testing.T) {
	was := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(was) })
}

func TestTUIARowsGlyphSaysWhatTheRoomIsDoing(t *testing.T) {
	inColour(t)
	h := newTUIHarness(t)
	ctx := context.Background()
	looks := func(name, glyph, colour string) {
		t.Helper()
		if r := h.row(t, name); r.glyph != glyph || !strings.Contains(r.raw, "\x1b[38;5;"+colour+"m"+glyph) {
			t.Errorf("%s's row has %q, want %s in colour %s: %q", name, r.glyph, glyph, colour, r.raw)
		}
	}
	h.goTo(t, "proj")
	looks("other", "○", "244")

	h.ui.Post(ctx, Post{As: "qa", Project: "other", Text: "PASS"})
	looks("other", "●", "39")
	if r := h.row(t, "other"); !strings.Contains(r.raw, "\x1b[1mother") || r.col != "1" {
		t.Errorf("an unread room's name should be bold, with its count: %q", r.raw)
	}

	h.ui.Post(ctx, Post{As: "qa", Project: "other", Text: "merge it?", Buttons: [][]Button{{{Label: "Later", Data: "later:other:7"}}}})
	looks("other", "?", "208")
	h.goTo(t, "other")
	h.press(enter, tab, enter)
	h.goTo(t, "proj")
	looks("other", "○", "244")

	stop := h.ui.Typing(ctx, "product", h.ui.add(&tuiMsg{pane: "other", from: "@me", text: "go"}))
	for _, name := range []string{"other", "product"} {
		if r := h.row(t, name); !working(r) || !strings.Contains(r.raw, "\x1b[38;5;42m"+r.glyph) {
			t.Errorf("%s's row while product works there: %q", name, r.raw)
		}
	}
	stop()
	looks("product", "○", "244")
}

func TestTUITheBoxThatHasTheKeysIsPink(t *testing.T) {
	inColour(t)
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	pink, reversed, underlined := focus.Render("╭"), highlight.Render(" ○ proj"), lipgloss.NewStyle().Underline(true).Render("proj")
	look := func(when string, roomPink, inputPink, rowReversed bool) {
		t.Helper()
		h.m.refresh()
		lines := strings.Split(h.m.View(), "\n")
		room, input, row := lines[1], lines[len(lines)-4], h.row(t, "proj").raw // the room's box and the input's box start there
		if got := strings.Contains(room, pink); got != roomPink {
			t.Errorf("%s: the room's box is pink %v, want %v: %q", when, got, roomPink, room)
		}
		if got := strings.Contains(input, pink); got != inputPink {
			t.Errorf("%s: the input's box is pink %v, want %v: %q", when, got, inputPink, input)
		}
		if got := strings.Contains(row, strings.TrimSuffix(reversed, "\x1b[0m")); got != rowReversed || strings.Contains(row, underlined) == rowReversed {
			t.Errorf("%s: proj's row should be reversed %v, else its name underlined: %q", when, rowReversed, row)
		}
	}
	look("in the room list", false, false, true)
	h.press(enter)
	look("in the room", true, false, false)
	h.press(tab) // no buttons: it stays in the room
	look("after a Tab with no buttons", true, false, false)
	h.press(enter)
	look("on the input line", false, true, false)
}

func TestTUIARowsRightColumnHoldsItsCountElseItsAge(t *testing.T) {
	h := newTUIHarness(t)
	for room, ago := range map[string]time.Duration{"dm:product": 3 * time.Hour, "other": 6 * time.Minute, "proj": 50 * time.Hour} {
		h.ui.add(&tuiMsg{pane: room, from: "qa", text: "old news", at: time.Now().Add(-ago)})
	}
	h.screen()        // product's DM is open, so its message was on screen
	h.goTo(t, "proj") // and past other
	for name, want := range map[string]string{"product": "3h", "other": "6m", "proj": "2d"} {
		if r := h.row(t, name); r.col != want {
			t.Errorf("%s's column is %q, want %q", name, r.col, want)
		}
	}
	h.ui.Post(context.Background(), Post{As: "qa", Project: "other", Text: "news"})
	if r := h.row(t, "other"); r.col != "1" {
		t.Errorf("a new message in other: its column is %q, want the count 1", r.col)
	}
}

func TestTUIFitsTheTerminal(t *testing.T) {
	for _, size := range [][2]int{{100, 30}, {160, 50}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			inColour(t)
			h := newTUIHarness(t)
			ctx := context.Background()
			for _, name := range []string{"engineer", "qa", "a-bot-whose-name-runs-past-the-column"} {
				h.addAgent(&AgentConfig{Name: name})
			}
			os.Mkdir(filepath.Join(h.room.cfg.WorkspaceRoot, "a-project-whose-name-runs-past-the-column"), 0o755)
			h.typeLine("/group core engineer qa a-bot-whose-name-runs-past-the-column")
			h.waitFor(t, "core: @a-bot-whose-name-runs-past-the-column, @engineer") // the notice, cut at the screen's edge
			h.ui.Post(ctx, Post{As: "engineer", Project: "group:core", Markdown: true,
				Text: "A plan:\n\n| step | what |\n|---|---|\n| 1 | " + strings.Repeat("a long cell ", 20) + "|\n\n`" + strings.Repeat("x", 300) + "`"})
			h.ui.Post(ctx, Post{As: "qa", Project: "group:core", Text: "Merge?", Buttons: [][]Button{{{Label: "✅ Approve", Data: "x:proj:1"}, {Label: "❌ Reject", Data: "x:proj:2"}}}})
			h.ui.File(ctx, Post{As: "product", Project: "group:core", Text: "📄 the plan"}, "0001-"+strings.Repeat("long-", 30)+".html", nil)
			h.ui.Post(ctx, Post{As: "engineer", Project: "group:core", Markdown: true,
				Text: "```go\nfunc main() {\n\tfmt.Println(\"" + strings.Repeat("wide ", 40) + "\")\n}\n```\n\n" +
					"```mermaid\nflowchart LR\n  A --> B --> C --> D --> E --> F --> G --> H --> I --> J --> K --> L\n```"})
			stop := h.ui.Typing(ctx, "engineer", h.ui.add(&tuiMsg{pane: "group:core", from: "@me", text: strings.Repeat("go on ", 30)}))
			defer stop()
			h.m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			if s := h.screen(); !strings.Contains(s, "▎ }") || !strings.Contains(s, "┌─┐") || !strings.Contains(s, "go on go on") {
				t.Fatalf("the code, the diagram and your message should be on screen:\n%s", s)
			}
			fits := func(when string) {
				t.Helper()
				h.m.refresh()
				lines := strings.Split(h.m.View(), "\n")
				if len(lines) != size[1] {
					t.Errorf("%s: %d lines on a %d-line terminal", when, len(lines), size[1])
				}
				for i, l := range lines {
					w := lipgloss.Width(ansi.Strip(l))
					if w > size[0] || (i > 0 && i < len(lines)-1 && w != size[0]) {
						t.Errorf("%s: line %d is %d wide on a %d-wide terminal: %q", when, i, w, size[0], ansi.Strip(l))
					}
				}
			}
			fits("a group with a turn running")
			h.press(enter)
			h.write("ask @")
			fits("the @ list open")
			h.press(escape, escape)
			h.goTo(t, "a-project-whose-name-runs-past-the-column")
			fits("a project's room")
			h.goTo(t, "dm:a-bot-whose-name-runs-past-the-column")
			fits("a DM")
			h.goTo(t, "group:core")
			h.press(enter, letter('m'))
			h.waitPanel(t, "members · core", "@a-bot-whose-name-runs-past-the-column")
			fits("the members panel open")
			h.press(tab, arrow(tea.KeyRight))
			fits("choosing in the panel")
			h.press(escape, letter('x'))
			fits("the panel closed")
			h.goTo(t, "a-project-whose-name-runs-past-the-column")
			h.press(enter, letter('a'))
			h.waitPanel(t, "projects", "a-project-whose-name-runs-past-the-column")
			fits("the projects panel open in a project's room")
		})
	}
}

func TestTUIKeyBarDropsTheLeastUsefulKeysWhenNarrow(t *testing.T) {
	h := newTUIHarness(t)
	ctx := context.Background()
	h.goTo(t, "proj")
	for _, text := range []string{"older", "newer"} {
		h.ui.Post(ctx, Post{Project: "proj", Text: text, Buttons: [][]Button{{{Label: "Go", Data: "x:proj:1"}}}})
	}
	h.ui.File(ctx, Post{Project: "proj", Text: "📄 a page"}, "page.html", nil)
	bar := func(w int) string {
		h.m.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		lines := strings.Split(h.screen(), "\n")
		bar := lines[len(lines)-1]
		if lipgloss.Width(bar) > w || strings.HasSuffix(bar, "…") {
			t.Errorf("the key bar doesn't fit %d columns whole: %q", w, bar)
		}
		return bar
	}
	shown := func(all []string, dropped ...string) string {
		return strings.Join(slices.DeleteFunc(slices.Clone(all), func(k string) bool { return slices.Contains(dropped, k) }), " • ")
	}
	list := []string{"↑↓ move", "enter room", "n new group", "r refresh", "pgup/pgdn scroll", "? help", "q close", "f find"}
	for _, w := range []int{160, 100} {
		if got := bar(w); got != shown(list) {
			t.Errorf("the room list's key bar at %d columns:\n got %q\nwant %q", w, got, shown(list))
		}
	}
	h.press(enter)
	room := []string{"enter type", "esc back", "tab buttons", "o open file", "t todos", "p plans", "b noodle",
		"a projects", "w where", "c PRDs", "r routines", "s stop", "↑↓ scroll", "pgup/pgdn scroll", "? help", "q close"}
	if got, want := bar(160), shown(room, "pgup/pgdn scroll", "q close"); got != want {
		t.Errorf("a room's key bar at 160 columns:\n got %q\nwant %q", got, want)
	}
	if got, want := bar(100), shown(room, "pgup/pgdn scroll", "↑↓ scroll", "q close", "? help", "o open file", "s stop", "r routines"); got != want {
		t.Errorf("a room's key bar at 100 columns:\n got %q\nwant %q", got, want)
	}
}

func TestTUIATinyTerminalStillDraws(t *testing.T) {
	h := newTUIHarness(t)
	for _, size := range [][2]int{{1, 1}, {10, 3}, {20, 5}, {33, 8}, {40, 12}} {
		h.m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		if n := len(strings.Split(h.screen(), "\n")); n != size[1] {
			t.Errorf("%dx%d: %d lines", size[0], size[1], n)
		}
	}
}

// A symbol with U+FE0F ("▶️") is one cell in some terminals and two in others, so its row's
// border lands in a different column. The screen draws it without the selector: one cell
// everywhere. The room's own buttons keep it, for Telegram.
func TestTUIDrawsEmojiSymbolsInOneCell(t *testing.T) {
	h := newTUIHarness(t)
	kb := [][]Button{{{Label: "▶️ Start", Data: "run:proj:start"}}}
	h.ui.Post(context.Background(), Post{Project: "proj", Text: "⚠️ Not a git repo yet", Buttons: kb})
	h.goTo(t, "proj")
	h.answerStatus("✏️ core is crew now.")
	s := h.screen()
	if strings.Contains(s, "\uFE0F") {
		t.Errorf("the screen still has U+FE0F:\n%s", s)
	}
	for _, want := range []string{"⚠ Not a git repo yet", "▶ Start", "✏ core is crew now."} {
		if !strings.Contains(s, want) {
			t.Errorf("the screen doesn't show %q:\n%s", want, s)
		}
	}
	if kb[0][0].Label != "▶️ Start" {
		t.Errorf("the room's button became %q", kb[0][0].Label)
	}
}

func (h *tuiHarness) answerStatus(text string) { h.ui.answer(text) }

// column is the cell s starts in on line, -1 when line doesn't hold s.
func column(line, s string) int {
	i := strings.Index(line, s)
	if i < 0 {
		return -1
	}
	return lipgloss.Width(line[:i])
}

// lineWith is the index of the first of lines that holds s, -1 for none.
func lineWith(lines []string, s string) int {
	return slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, s) })
}

func TestTUIYourMessagesSitOnTheRightAndAgentsOnTheLeft(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.ui.add(&tuiMsg{pane: "proj", from: h.ui.user, text: "mine, short"})
	h.ui.Post(context.Background(), Post{As: "product", Project: "proj", Text: "theirs, short", Markdown: true})
	h.ui.add(&tuiMsg{pane: "proj", from: h.ui.user, text: "mine, and long: " + strings.Repeat("words go on ", 12)})
	lines := strings.Split(h.screen(), "\n")
	middle := sidebarWidth + (h.m.w-sidebarWidth)/2
	mine, theirs := lines[lineWith(lines, "mine, short")], lines[lineWith(lines, "theirs, short")]
	if column(mine, "mine, short") <= middle || column(theirs, "theirs, short")+len("theirs, short") >= middle {
		t.Errorf("yours should sit right of the middle (column %d), theirs left of it:\n%s", middle, strings.Join(lines, "\n"))
	}
	right := func(l string) int {
		return lipgloss.Width(strings.TrimRight(ansi.Cut(l, sidebarWidth+1, h.m.w-1), " "))
	}
	for _, text := range []string{"mine, short", "words go on"} {
		for _, l := range lines {
			if strings.Contains(l, text) && right(l) != 1+h.m.view.Width {
				t.Errorf("your message should end at the room's right edge, %d: %q", 1+h.m.view.Width, l)
			}
		}
	}
}

// A review's message as QA posted it: its diffstat is plain lines, the first one's indent
// trimmed.
const diffstatReview = "🔎 Order 3: the execute stage is done and waiting for your review.\nPlan: docs/features/3-todos-command.md\n\n" +
	"Branch 3-0-execute:\n6de197c feat(room): add /todos command showing the backlog grouped by stage\n" +
	"agentroom_test.go |  65 +++++++++++++++++++++++++++++\n" +
	" commands.go       |   1 +\n" +
	" plans.go          |   9 +++-\n" +
	" room.go           |   3 ++\n" +
	" todos.go          | 121 ++++++++++++++++++++++++++++++++++++++++++++++++++++++\n" +
	" 5 files changed, 197 insertions(+), 2 deletions(-)\n\n" +
	"⚠️ The main checkout has uncommitted changes, so Noodle will refuse to merge. Commit or stash them first.\n\n" +
	"Approve merges it into the main checkout. Reject drops it."

func TestTUIADiffstatKeepsOneFilePerLineInColumns(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.ui.Post(context.Background(), Post{As: "qa", Project: "proj", Text: diffstatReview, Markdown: true})
	s := h.screen()
	lines := strings.Split(s, "\n")
	files := map[string]string{"agentroom_test.go": "65", "commands.go": "1", "plans.go": "9", "room.go": "3", "todos.go": "121"}
	bar := -1
	for file, count := range files {
		i := lineWith(lines, file+" ")
		if i < 0 || lineWith(lines[i+1:], file+" ") >= 0 || !regexp.MustCompile(`\| +`+count+`\b`).MatchString(lines[i]) {
			t.Fatalf("%s should be on one line with its count:\n%s", file, s)
		}
		// A bar wider than the row breaks at the space before it and continues after ↪.
		if !strings.Contains(lines[i], "+") && (i+1 >= len(lines) || !strings.Contains(lines[i+1], "↪") || !strings.Contains(lines[i+1], "+")) {
			t.Fatalf("%s's bar should continue on the next row:\n%s", file, s)
		}
		for other := range files {
			if other != file && strings.Contains(lines[i], other+" ") {
				t.Errorf("%s shares a line with %s:\n%s", file, other, s)
			}
		}
		if bar >= 0 && column(lines[i], "|") != bar {
			t.Errorf("%s's | isn't in the column of the others':\n%s", file, s)
		}
		bar = column(lines[i], "|")
	}
	if i := lineWith(lines, "5 files changed, 197 insertions(+), 2 deletions(-)"); i < 0 || strings.Contains(lines[i], "todos.go") {
		t.Errorf("the diffstat's total should be a line of its own:\n%s", s)
	}
	if !strings.Contains(s, "Branch 3-0-execute:") || lineWith(lines, "Branch 3-0-execute:") == lineWith(lines, "6de197c") {
		t.Errorf("a single newline should break the line, as in a chat:\n%s", s)
	}
}

// Two spaces after a full stop, or a line's leading space, don't make prose a table: it wraps,
// and every word shows. Lines whose gaps line up are still drawn as columns.
func TestTUIProseWithGapsWrapsWhole(t *testing.T) {
	prose := "I checked the config file and found the problem.  The retry loop never resets its counter after a success.\n" +
		"That means after three failures over the whole day, every later call fails at once.  Fix it in relay.go today.\n\n" +
		" First the room loads the session from disk and then replays every turn it missed while it was away.\n" +
		" Then it posts the summary to the pane, which is where the end of the line went missing."
	table := "NAME      STATUS    AGE\nrelay     Running   3d\noutbox    Stopped   12m"
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.ui.Post(context.Background(), Post{As: "qa", Project: "proj", Markdown: true, Text: prose + "\n\n" + table})
	s := h.screen()
	if strings.Contains(s, "…") {
		t.Errorf("prose should wrap, not be cut:\n%s", s)
	}
	for _, word := range strings.Fields(prose) {
		if !strings.Contains(s, word) {
			t.Errorf("%q is missing from the bubble:\n%s", word, s)
		}
	}
	lines := strings.Split(s, "\n")
	for _, row := range []string{"NAME      STATUS    AGE", "relay     Running   3d", "outbox    Stopped   12m"} {
		if i := lineWith(lines, row); i < 0 || !strings.Contains(lines[i], "▎ "+row) {
			t.Errorf("%q should be a row of the table, after the code bar:\n%s", row, s)
		}
	}
}

func TestTUIDrawsACodeBlockColouredAndWhole(t *testing.T) {
	inColour(t)
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	long := "\tfmt.Println(\"" + strings.Repeat("a string that runs past the bubble ", 3) + "the end\")"
	h.ui.Post(context.Background(), Post{As: "product", Project: "proj", Markdown: true,
		Text: "Here:\n\n```go\nfunc main() {\n" + long + "\n}\n```\n\nThen run it."})
	h.m.refresh()
	raw := strings.Split(h.m.View(), "\n")
	lines := strings.Split(ansi.Strip(h.m.View()), "\n")
	fn := lineWith(lines, "func main() {")
	if fn < 1 || !strings.Contains(lines[fn-1], "▎ go") {
		t.Fatalf("the code with its language over it:\n%s", strings.Join(lines, "\n"))
	}
	if !regexp.MustCompile(`\x1b\[[0-9;]*38;5;\d+[0-9;]*mfunc`).MatchString(raw[fn]) {
		t.Errorf("func isn't coloured: %q", raw[fn])
	}
	end := lineWith(lines, "the end\")")
	if !strings.Contains(lines[fn+1], "    fmt.Println(\"a string") || strings.Contains(lines[fn+1], "…") ||
		end <= fn+1 || !strings.Contains(lines[end+1], "▎ }") {
		t.Fatalf("a long line of code should go on in the rows under it:\n%s", strings.Join(lines, "\n"))
	}
	var call string
	for i := fn + 1; i <= end; i++ {
		_, row, ok := strings.Cut(lines[i], "▎ ")
		row, _, _ = strings.Cut(row, "│")
		if row = strings.TrimSpace(row); !ok || (i > fn+1) != strings.HasPrefix(row, "↪ ") {
			t.Errorf("row %d of the long line should be after the bar, and after ↪ past the first:\n%s", i-fn, strings.Join(lines, "\n"))
		} else {
			call += strings.TrimPrefix(row, "↪ ")
		}
	}
	if want := strings.ReplaceAll(long, "\t", "    "); strings.ReplaceAll(call, " ", "") != strings.ReplaceAll(want, " ", "") {
		t.Errorf("the long line's rows should join back into it:\n got %q\nwant %q", call, want)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "Then run it.") {
		t.Errorf("the prose after the code is missing:\n%s", strings.Join(lines, "\n"))
	}
}

// A code line wider than the bubble breaks at a space, so a word stays on one row. Joining
// those rows with the dropped space rebuilds the line. A token with no space still continues
// on the next row after ↪, and its pieces join with nothing between them.
func TestTUICodeWrapsOnASpace(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	wide := strings.Repeat("W", 400)
	line := "return cart.Sum(" + strings.Repeat("value, ", 30) + "done)"
	h.ui.Post(context.Background(), Post{As: "product", Project: "proj", Markdown: true,
		Text: "```\n" + line + "\n" + wide + "\n```"})
	s := h.screen()
	var sumRows, wRows []string
	continued := false
	for _, l := range strings.Split(s, "\n") {
		_, row, ok := strings.Cut(l, "▎ ")
		if !ok {
			continue
		}
		row, _, _ = strings.Cut(row, "│")
		if strings.Contains(row, "↪") && strings.Contains(row, "W") {
			continued = true
		}
		row = strings.TrimPrefix(strings.TrimSpace(row), "↪")
		row = strings.TrimPrefix(row, " ")
		switch {
		case strings.Contains(row, "cart.Sum") || strings.Contains(row, "value") || strings.Contains(row, "done)"):
			sumRows = append(sumRows, row)
		case strings.Trim(row, "W") == "" && row != "":
			wRows = append(wRows, row)
		}
	}
	if got := strings.Join(sumRows, " "); got != line || !continued {
		t.Fatalf("rows should join back on the spaces they broke at (continued %v):\n got %q\nwant %q\n%s", continued, got, line, s)
	}
	for _, row := range sumRows {
		left := strings.ReplaceAll(row, "value", "")
		if strings.Contains(left, "val") || strings.Contains(left, "lue") || strings.Contains(left, "alu") {
			t.Fatalf("value was cut across rows: %q\n%s", row, s)
		}
	}
	if got := strings.Join(wRows, ""); got != wide {
		t.Fatalf("the wide token should continue whole across its rows:\n got %d W\nwant %d\n%s", strings.Count(got, "W"), len(wide), s)
	}
}

// Glamour drops the backticks around inline code. The bubble still shows them, and the
// stored message keeps the ones find searches.
func TestTUIInlineCodeKeepsItsBackticks(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.ui.Post(context.Background(), Post{As: "product", Project: "proj", Markdown: true, Text: "apply `SAVE10` at checkout"})
	if s := h.screen(); !strings.Contains(s, "`SAVE10`") {
		t.Fatalf("the bubble dropped the backticks:\n%s", s)
	}
	if !strings.Contains(h.said("proj"), "`SAVE10`") {
		t.Fatalf("the stored message lost its backticks:\n%s", h.said("proj"))
	}
}

func TestTUIDrawsAMermaidFlowchart(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.ui.Post(context.Background(), Post{As: "product", Project: "proj", Markdown: true,
		Text: "The flow:\n\n```mermaid\nflowchart LR\n  A[Ask] --> B[Answer]\n```"})
	s := h.screen()
	lines := strings.Split(s, "\n")
	i := lineWith(lines, "Ask")
	if i < 1 || !strings.Contains(lines[i], "Answer") || !strings.Contains(lines[i], "►") || !strings.Contains(lines[i-1], "┌") ||
		strings.Contains(s, "-->") || strings.Contains(s, "mermaid") {
		t.Errorf("the flowchart should be drawn, boxes and arrow:\n%s", s)
	}
}

func TestTUIShowsAMermaidDiagramItCantDrawAsItsSource(t *testing.T) {
	for name, src := range map[string]string{
		"a pie chart":            "pie title Pets\n  \"Dogs\" : 3",
		"a broken sequence":      "sequenceDiagram\n  Alice->>",
		"a flowchart's bad turn": "graph XY\n  A-->B",
	} {
		t.Run(name, func(t *testing.T) {
			h := newTUIHarness(t)
			h.goTo(t, "proj")
			h.ui.Post(context.Background(), Post{As: "product", Project: "proj", Markdown: true, Text: "```mermaid\n" + src + "\n```"})
			s := h.screen()
			lines := strings.Split(s, "\n")
			note := lineWith(lines, "mermaid: shown as source")
			first, second, _ := strings.Cut(src, "\n")
			if note < 0 || !strings.Contains(lines[note+1], "▎ "+first) || !strings.Contains(lines[note+2], strings.TrimSpace(second)) {
				t.Errorf("the source with a note over it:\n%s", s)
			}
		})
	}
}
