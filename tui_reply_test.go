package main

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// clickOn clicks the screen where it shows text.
func (h *tuiHarness) clickOn(t *testing.T, text string) {
	t.Helper()
	h.pressOn(t, text, tea.MouseButtonLeft)
}

// pressOn presses the mouse's button on the screen where it shows text.
func (h *tuiHarness) pressOn(t *testing.T, text string, button tea.MouseButton) {
	t.Helper()
	for y, l := range strings.Split(h.screen(), "\n") {
		if x := strings.Index(l, text); x >= 0 {
			h.m.Update(tea.MouseMsg{X: lipgloss.Width(l[:x]), Y: y, Action: tea.MouseActionPress, Button: button})
			return
		}
	}
	t.Fatalf("the screen doesn't show %q:\n%s", text, h.screen())
}

func typed(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// A click on an agent's message replies to it: the input line says whose message it answers,
// that agent answers, its turn reads what was replied to, and the sent bubble quotes it.
func TestTUIClickingAMessageRepliesToIt(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.replyAs("engineer", "eng here")
	h.goTo(t, "proj")
	h.ui.Post(context.Background(), Post{As: "engineer", Project: "proj", Text: "The schema needs a migration."})
	h.waitFor(t, "The schema needs a migration.")

	h.clickOn(t, "The schema needs")
	if s := h.screen(); h.m.mode != typing || !strings.Contains(s, "↩ engineer: The schema needs a migration.") {
		t.Fatalf("after the click the input line doesn't say it replies:\n%s", s)
	}
	h.press(typed("why?"), enter)
	h.waitIn(t, "proj", "engineer: eng here")
	turns := h.turns()
	if last := turns[len(turns)-1]; !strings.Contains(last, `(replying to engineer: "The schema needs a migration.") why?`) {
		t.Errorf("the engineer's turn:\n%s", last)
	}
	s := h.screen()
	if !strings.Contains(s, "↩ engineer: The schema") {
		t.Errorf("the sent bubble doesn't quote the message:\n%s", s)
	}
	if strings.Count(s, "↩ engineer") != 1 {
		t.Errorf("the input line still says it replies after sending:\n%s", s)
	}
}

// Esc drops the reply and keeps the line; a click outside the room's messages replies to
// nothing.
func TestTUIEscDropsTheReply(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.goTo(t, "proj")
	h.ui.Post(context.Background(), Post{As: "engineer", Project: "proj", Text: "The schema needs a migration."})
	h.waitFor(t, "The schema needs a migration.")

	h.clickOn(t, "PROJECTS")
	if h.m.mode == typing || h.m.reply != 0 {
		t.Fatalf("a click on the room list started a reply to %d", h.m.reply)
	}
	h.clickOn(t, "The schema needs")
	h.press(escape)
	if s := h.screen(); h.m.mode != typing || strings.Contains(s, "↩ engineer") {
		t.Fatalf("after Esc the line still replies, or closed:\n%s", s)
	}
	h.press(typed("@pm_bot hello"), enter)
	h.waitIn(t, "proj", "product: on it")
	turns := h.turns()
	if last := turns[len(turns)-1]; strings.Contains(last, "replying to") {
		t.Errorf("a message after Esc still replied:\n%s", last)
	}
}
