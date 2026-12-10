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

// act clicks action (reply, copy or delete) under the message that shows text: the icon on
// the first bottom border below it that offers it.
func (h *tuiHarness) act(t *testing.T, text, action string) {
	t.Helper()
	icon := map[string]string{"reply": replyIcon, "copy": copyIcon, "delete": deleteIcon}[action]
	_, y := h.find(t, text)
	lines := strings.Split(h.screen(), "\n")
	for ; y < len(lines); y++ {
		if l := lines[y]; strings.Contains(l, "╰") && strings.Contains(l, icon) {
			x := lipgloss.Width(l[:strings.LastIndex(l, icon)+1])
			h.mouse(x, y, tea.MouseActionPress, tea.MouseButtonLeft)
			h.mouse(x, y, tea.MouseActionRelease, tea.MouseButtonLeft)
			return
		}
	}
	t.Fatalf("no %s under %q:\n%s", action, text, h.screen())
}

// pressOn presses the mouse's button on the screen where it shows text, and lets go there.
func (h *tuiHarness) pressOn(t *testing.T, text string, button tea.MouseButton) {
	t.Helper()
	x, y := h.find(t, text)
	h.mouse(x, y, tea.MouseActionPress, button)
	h.mouse(x, y, tea.MouseActionRelease, button)
}

// find is the screen's column and row where it shows text.
func (h *tuiHarness) find(t *testing.T, text string) (x, y int) {
	t.Helper()
	for y, l := range strings.Split(h.screen(), "\n") {
		if i := strings.Index(l, text); i >= 0 {
			return lipgloss.Width(l[:i]), y
		}
	}
	t.Fatalf("the screen doesn't show %q:\n%s", text, h.screen())
	return 0, 0
}

// mouse sends the mouse's button doing action at column x and row y.
func (h *tuiHarness) mouse(x, y int, action tea.MouseAction, button tea.MouseButton) {
	h.m.Update(tea.MouseMsg{X: x, Y: y, Action: action, Button: button})
}

func typed(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// reply under an agent's message replies to it: the input line says whose message it answers,
// that agent answers, its turn reads what was replied to, and the sent bubble quotes it.
func TestTUIReplyUnderAMessageRepliesToIt(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.replyAs("engineer", "eng here")
	h.goTo(t, "proj")
	h.ui.Post(context.Background(), Post{As: "engineer", Project: "proj", Text: "The schema needs a migration."})
	h.waitFor(t, "The schema needs a migration.")

	h.act(t, "The schema needs", "reply")
	if s := h.screen(); h.m.mode != typing || !strings.Contains(s, "↩ engineer: The schema needs a migration.") {
		t.Fatalf("after reply the input line doesn't say it replies:\n%s", s)
	}
	h.dragOver(t, "schema", "migration")
	h.press(enter)
	if h.m.mode != typing || h.m.reply == 0 || !strings.Contains(h.screen(), "↩ engineer: The schema needs a migration.") {
		t.Fatalf("a drag then Enter dropped the reply:\n%s", h.screen())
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
	h.act(t, "The schema needs", "reply")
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
