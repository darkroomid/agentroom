package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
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
	h.ui = newTUI(h.harness.room.cfg, h.harness.room.state, func() { h.stopped.Store(true) })
	h.room = NewRoom(h.harness.room.cfg, h.harness.room.state, h.ui)
	h.ui.in, h.ui.ctx = h.room.onInbound, context.Background()
	h.m = newTUIModel(h.ui)
	h.m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	t.Cleanup(h.room.runs.Wait)
	return h
}

func (h *tuiHarness) press(keys ...tea.KeyMsg) {
	for _, k := range keys {
		h.m.Update(k)
	}
}

func (h *tuiHarness) typeLine(s string) {
	h.press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}, tea.KeyMsg{Type: tea.KeyEnter})
}

func alt(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: true} }

func (h *tuiHarness) screen() string {
	h.m.refresh()
	return ansi.Strip(h.m.View())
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
	h.typeLine("/projects")
	s := h.waitFor(t, "Projects in")
	if !strings.Contains(s, "@") || !strings.Contains(s, "/projects") {
		t.Errorf("the typed line isn't on screen:\n%s", s)
	}
	if !strings.Contains(s, "[1 ▶️ other]") || !strings.Contains(s, "[2 ▶️ proj]") {
		t.Errorf("the answer's buttons aren't numbered for Alt:\n%s", s)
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

func TestTUIAltDigitTapsTheNewestButtons(t *testing.T) {
	h := newTUIHarness(t)
	h.typeLine("/projects")
	h.waitFor(t, "[1 ▶️ other]")
	h.press(alt('1'))
	h.waitFor(t, "Now working on other")
	if got := h.room.state.ActiveProject(); got != "other" {
		t.Errorf("active project = %q after Alt+1 on ▶️ other", got)
	}
}

func TestTUITabMovesWhichMessagesButtonsAltTaps(t *testing.T) {
	h := newTUIHarness(t)
	ctx := context.Background()
	h.ui.Post(ctx, Post{Text: "older", Buttons: [][]Button{{{Label: "Old", Data: "run:other:use"}}}})
	h.ui.Post(ctx, Post{Text: "newer", Buttons: [][]Button{{{Label: "New", Data: "run:proj:use"}}}})
	s := h.screen()
	if !strings.Contains(s, "[1 New]") || !strings.Contains(s, "[Old]") {
		t.Fatalf("the newest message should hold the numbers:\n%s", s)
	}
	h.press(tea.KeyMsg{Type: tea.KeyTab})
	if s := h.screen(); !strings.Contains(s, "[1 Old]") || !strings.Contains(s, "[New]") {
		t.Fatalf("Tab didn't move the numbers to the older message:\n%s", s)
	}
	h.press(alt('1'))
	h.waitFor(t, "Now working on other")
}

func TestTUIAnAgentAnswersInThePaneItWasAskedIn(t *testing.T) {
	h := newTUIHarness(t)
	h.replyAs("product", "on it, **bold** plan")
	h.press(tea.KeyMsg{Type: tea.KeyCtrlN}, tea.KeyMsg{Type: tea.KeyCtrlN}) // workspace -> other -> proj
	h.typeLine("@pm_bot add a health endpoint")
	s := h.waitFor(t, "on it, bold plan")
	if strings.Contains(s, "**bold**") || strings.Contains(s, "[proj]") {
		t.Errorf("the answer in proj's own pane:\n%s", s)
	}
	if !strings.Contains(h.prompts(), "Project: proj") || !strings.Contains(h.prompts(), "add a health endpoint") {
		t.Errorf("the turn wasn't about proj:\n%s", h.prompts())
	}
}

func TestTUIMarksPanesWithNewMessages(t *testing.T) {
	h := newTUIHarness(t)
	h.ui.Post(context.Background(), Post{As: "qa", Project: "other", Text: "PASS", Markdown: true})
	if s := h.screen(); !strings.Contains(s, "other ●") || strings.Contains(s, "PASS") {
		t.Fatalf("a post in other, seen from the workspace pane:\n%s", s)
	}
	h.press(tea.KeyMsg{Type: tea.KeyCtrlN})
	if s := h.screen(); strings.Contains(s, "other ●") || !strings.Contains(s, "PASS") {
		t.Errorf("after switching to other:\n%s", s)
	}
}

func TestTUIRepliesStayNextToWhatTheyAnswer(t *testing.T) {
	h := newTUIHarness(t)
	ctx := context.Background()
	asked := h.ui.add(&tuiMsg{pane: "", from: "@me", text: "question"})
	h.ui.Post(ctx, Post{As: "product", Project: "proj", Text: "answer", Markdown: true, ReplyTo: asked})
	h.ui.Post(ctx, Post{As: "qa", Project: "proj", Text: "card", Markdown: true})
	if s := h.screen(); !strings.Contains(s, "[proj] answer") || strings.Contains(s, "card") {
		t.Errorf("workspace pane:\n%s", s)
	}
	if p, linkable := h.ui.Place(asked); p != "" || linkable {
		t.Errorf("Place of a workspace message = %q, %v", p, linkable)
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

func TestTUIFKeysRunTheMenuCommandsAndCtrlCStops(t *testing.T) {
	h := newTUIHarness(t)
	h.press(tea.KeyMsg{Type: tea.KeyF4})
	h.waitFor(t, "Projects in")
	_, cmd := h.m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !h.stopped.Load() || cmd == nil {
		t.Errorf("Ctrl+C: stopped %v, quit command %v", h.stopped.Load(), cmd != nil)
	}
}

func TestTUIStartsWithTheTranscript(t *testing.T) {
	h := newTUIHarness(t)
	h.room.state.Append("proj", "@me", "earlier ask")
	h.room.state.Append("proj", "product", "earlier _answer_")
	ui := newTUI(h.room.cfg, h.room.state, func() {})
	m := newTUIModel(ui)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.pane = "proj"
	m.refresh()
	if s := ansi.Strip(m.View()); !strings.Contains(s, "earlier ask") || !strings.Contains(s, "earlier answer") {
		t.Errorf("proj's pane after a restart:\n%s", s)
	}
}

// BenchmarkTUIRedraw is the redraw after a new message, in a pane holding 2000 or more
// messages already rendered once.
func BenchmarkTUIRedraw(b *testing.B) {
	cfg := &Config{WorkspaceRoot: b.TempDir()}
	ui := newTUI(cfg, LoadState(filepath.Join(b.TempDir(), "s.json")), func() {})
	for i := 0; i < 2000; i++ {
		ui.add(&tuiMsg{from: "product", text: "Step **" + strings.Repeat("x", i%40) + "** done, see `plan.md`.", md: i%2 == 0,
			buttons: [][]Button{{{Label: "Plan", Data: "run:-:plans"}}}})
	}
	m := newTUIModel(ui)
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
		h.ui.add(&tuiMsg{from: "qa", text: "note " + strconv.Itoa(i)})
	}
	h.screen()
	lines := map[string]bool{}
	for _, l := range strings.Split(ansi.Strip(h.m.shown), "\n") {
		lines[strings.TrimSpace(l)] = true
	}
	if !lines["… 3 older messages aren't shown"] || lines["note 2"] || !lines["note 3"] || !lines["note "+strconv.Itoa(paneKeep+2)] {
		t.Errorf("the pane's top:\n%s", ansi.Strip(h.m.shown[:300]))
	}
}
