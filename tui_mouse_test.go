package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// A click on a room in the room list opens it and goes into it.
func TestTUIClickingARoomOpensIt(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.clickOn(t, "○ other")
	if s := h.screen(); h.m.pane != "other" || h.m.mode != inRoom {
		t.Fatalf("after the click the open room is %q in mode %d:\n%s", h.m.pane, h.m.mode, s)
	}
	h.press(enter, typed("@engineer"))
	h.clickOn(t, "○ proj")
	if h.m.pane != "proj" || h.m.mode != inRoom {
		t.Errorf("a click while writing left %q open in mode %d", h.m.pane, h.m.mode)
	}
}

// A click on a message's button taps it as Tab and Enter would: a tap that can't be undone asks
// first.
func TestTUIClickingAButtonTapsIt(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	reset, _ := tap("🧹 Reset product", "proj", "reset.product")
	h.ui.Post(context.Background(), Post{As: "product", Project: "proj", Text: "Want a fresh start?", Buttons: [][]Button{{reset}}})
	h.waitFor(t, "[🧹 Reset product]")
	h.clickOn(t, "Reset product")
	if got := h.status(); !strings.HasPrefix(got, "Give product a fresh session?") || h.m.reply != 0 {
		t.Fatalf("the click asks %q and replies to %d", got, h.m.reply)
	}
	h.press(letter('y'))
	h.waitFor(t, "Fresh session")
}

// In the panel, beside the room's box or in its place, a click taps its buttons, and one on
// "x close" closes it.
func TestTUIClickingInThePanel(t *testing.T) {
	for _, w := range []int{120, 160} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			h := newTUIHarness(t)
			h.m.Update(tea.WindowSizeMsg{Width: w, Height: 40})
			h.goTo(t, "proj")
			h.sayAndShow(t, "proj", "/where", "where · proj", "This room is proj.")
			h.clickOn(t, "Reset product")
			if got := h.status(); !strings.HasPrefix(got, "Give product a fresh session?") {
				t.Fatalf("a click on the panel's button asks %q", got)
			}
			h.press(letter('n'))
			h.clickOn(t, "x close")
			if title, _ := h.panel(); title != "" {
				t.Errorf("after a click on x close the panel is %q", title)
			}
		})
	}
}

// ? shows the keys in the panel, not in the room.
func TestTUIHelpShowsInThePanel(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(letter('?'))
	h.waitPanel(t, "keys", "Keys in the room list")
	if h.said("proj") != "" {
		t.Errorf("the help left messages in proj:\n%s", h.said("proj"))
	}
}

// Back from the editor, the mouse works again: the screen asks the terminal for it, since
// handing the terminal to the editor turned it off.
func TestTUIMouseWorksAfterTheEditor(t *testing.T) {
	h := newTUIHarness(t)
	_, cmd := h.m.Update(tuiEdited{path: "plan.md"})
	if cmd == nil || cmd() != tea.EnableMouseCellMotion() {
		t.Fatal("back from the editor, the screen doesn't turn the mouse back on")
	}
}
