package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// ctrl+j and alt+enter start a new line in the message, and the input's box grows with it;
// Enter sends the lines as one message, and the box shrinks back.
func TestTUIAMessageCanHaveSeveralLines(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, enter, typed("first line"), tea.KeyMsg{Type: tea.KeyCtrlJ}, typed("second line"),
		tea.KeyMsg{Type: tea.KeyEnter, Alt: true}, typed("third @pm"))
	if v := h.m.input.Value(); v != "first line\nsecond line\nthird @pm" {
		t.Fatalf("the line holds %q", v)
	}
	before := h.screen()
	for _, l := range []string{"│ › first line", "│   second line", "│   third @pm"} {
		if !strings.Contains(before, l) {
			t.Errorf("the input's box doesn't show %q:\n%s", l, before)
		}
	}
	h.press(tea.KeyMsg{Type: tea.KeyTab}, typed("hi"), enter)
	want := "first line\nsecond line\nthird @pm_bot hi"
	waitFor(t, "the message in proj", func() bool { return strings.Contains(h.said("proj"), want) })
	after := h.screen()
	if v := h.m.input.Value(); v != "" || h.m.input.Height() != 1 {
		t.Errorf("after sending the line holds %q in %d rows", v, h.m.input.Height())
	}
	for _, l := range []string{"│ first line ", "│ second line ", "│ third @pm_bot hi "} {
		if !strings.Contains(after, l) {
			t.Errorf("the sent bubble doesn't show %q:\n%s", l, after)
		}
	}
}
