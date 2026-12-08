package main

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// pink is how a border drawn in focus's colour starts.
var pink = strings.TrimSuffix(focus.Render("╭"), "╭\x1b[0m")

// The title bar counts only what needs a look; with nothing it names the open room alone.
func TestTUITitleBarLeavesOutZeros(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	if top := strings.Split(h.screen(), "\n")[0]; top != "agentroom  │  proj" {
		t.Errorf("with nothing to look at the title bar is %q", top)
	}
	h.ui.Post(context.Background(), Post{As: "qa", Project: "other", Text: "PASS"})
	if top := strings.Split(h.screen(), "\n")[0]; top != "agentroom  1 unread  │  proj" {
		t.Errorf("with a message in other the title bar is %q", top)
	}
	if col := h.row(t, "other").col; col != "1" {
		t.Errorf("other's column: %q", col)
	}
	h.goTo(t, "other")
	if col := h.row(t, "other").col; col != "now" {
		t.Errorf("a message just come is %q old", col)
	}
}

// Opening a room draws a "new" rule over the first message that came while it was away, and
// the rule stays while the room is open.
func TestTUIANewRuleMarksWhereUnreadStarts(t *testing.T) {
	h := newTUIHarness(t)
	ctx := context.Background()
	h.goTo(t, "other")
	h.ui.Post(ctx, Post{As: "qa", Project: "other", Text: "read before"})
	h.goTo(t, "proj")
	h.ui.Post(ctx, Post{As: "qa", Project: "other", Text: "first new"})
	h.ui.Post(ctx, Post{As: "qa", Project: "other", Text: "second new"})
	h.clickOn(t, "other") // goTo would pass over it and read it
	h.ui.Post(ctx, Post{As: "qa", Project: "other", Text: "while here"})
	s := h.waitFor(t, "while here")
	rule, before, first := strings.Index(s, "─ new ─"), strings.Index(s, "read before"), strings.Index(s, "first new")
	if strings.Count(s, "─ new ─") != 1 || !(before < rule && rule < first) {
		t.Errorf("the new rule isn't once between the read message and the first new one:\n%s", s)
	}
	h.goTo(t, "proj")
	h.goTo(t, "other")
	if s := h.screen(); strings.Contains(s, "─ new ─") {
		t.Errorf("with nothing unread the room still draws the rule:\n%s", s)
	}
}

// An agent's error has a red border; the message the input line replies to, a pink one.
func TestTUIBorderColours(t *testing.T) {
	inColour(t)
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.ui.Post(context.Background(), Post{As: "engineer", Project: "proj", Text: "⚠️ [proj] I hit an error: boom"})
	h.waitFor(t, "I hit an error")
	red := strings.TrimSuffix(failed.Render("╭"), "╭\x1b[0m")
	if top := lineWith(strings.Split(h.m.View(), "\n"), "engineer"); !strings.Contains(strings.Split(h.m.View(), "\n")[top], red) {
		t.Errorf("the error's border isn't red: %q", strings.Split(h.m.View(), "\n")[top])
	}
	h.act(t, "I hit an error", "reply")
	if top := lineWith(strings.Split(h.m.View(), "\n"), "engineer"); !strings.Contains(strings.Split(h.m.View(), "\n")[top], pink) {
		t.Errorf("the message replied to isn't pink: %q", strings.Split(h.m.View(), "\n")[top])
	}
}

// After a restart, a reply loaded from the transcript still starts with what it replied to.
func TestTUIARepliesQuoteSurvivesARestart(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.replyAs("engineer", "eng here")
	h.goTo(t, "proj")
	h.ui.Post(context.Background(), Post{As: "engineer", Project: "proj", Text: "The schema needs a migration."})
	h.waitFor(t, "The schema needs a migration.")
	h.act(t, "The schema needs", "reply")
	h.press(typed("why?"), enter)
	h.waitIn(t, "proj", "engineer: eng here")

	again := &tuiHarness{harness: h.harness}
	again.ui = newTUI(h.room.cfg, h.room.state, func() {}, nil)
	again.m = newTUIModel(again.ui, again.ui.cfg)
	again.m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	again.goTo(t, "proj")
	s := again.screen()
	if !strings.Contains(s, "↩ engineer: The schema needs a migration.") || strings.Contains(s, "replying to") {
		t.Errorf("after a restart the reply reads:\n%s", s)
	}
}

// A pasted text keeps its lines in the input.
func TestTUIAPasteKeepsItsLines(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, enter, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("one\ntwo\nthree"), Paste: true})
	if v := h.m.input.Value(); v != "one\ntwo\nthree" {
		t.Errorf("after the paste the line holds %q", v)
	}
}

// Below wideFrom columns the room list narrows, and a click still finds its rooms.
func TestTUITheRoomListNarrowsOnANarrowScreen(t *testing.T) {
	h := newTUIHarness(t)
	h.m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	h.goTo(t, "proj")
	top := strings.Split(h.screen(), "\n")[1]
	if room := column(top, "╭ proj "); room != narrowList {
		t.Errorf("at 90 columns the room's box starts at %d, want %d:\n%s", room, narrowList, h.screen())
	}
	h.clickOn(t, "other")
	if h.m.pane != "other" {
		t.Errorf("a click on other in the narrow list opened %q", h.m.pane)
	}
}
