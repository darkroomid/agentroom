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

// inputLines are the input box's lines as on screen, without its borders and prompt.
func (h *tuiHarness) inputLines() []string {
	ls := strings.Split(h.screen(), "\n")
	var out []string
	for i := len(ls) - 3; i > 0 && !strings.Contains(ls[i], "╭"); i-- { // up from its bottom border
		_, l, _ := strings.Cut(ls[i], "││")
		l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(strings.TrimSuffix(l, "│")), "›"))
		out = append([]string{l}, out...)
	}
	return out
}

// Each new line keeps the lines above it in sight until the box is six rows tall; past that the
// box shows the six around the cursor, and once lines go it shows the message from its top.
// Text typed on an earlier line lands there.
func TestTUIANewLineKeepsTheLinesAboveInSight(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter, enter, typed("l1"))
	newline := tea.KeyMsg{Type: tea.KeyEnter, Alt: true}
	want := []string{"l1"}
	for i := 2; i <= 6; i++ {
		h.press(newline)
		if got := h.inputLines(); strings.Join(got, "|") != strings.Join(append(want, ""), "|") {
			t.Fatalf("after new line %d the box shows %q", i, got)
		}
		line := "l" + string(rune('0'+i))
		h.press(typed(line))
		want = append(want, line)
	}
	h.press(newline, typed("l7"), newline, typed("l8"))
	if got := h.inputLines(); strings.Join(got, "|") != "l3|l4|l5|l6|l7|l8" {
		t.Fatalf("past six rows the box shows %q", got)
	}
	for range 6 { // "l8", its line, "l7" and its line
		h.press(tea.KeyMsg{Type: tea.KeyBackspace})
		h.screen()
	}
	if got := h.inputLines(); strings.Join(got, "|") != "l1|l2|l3|l4|l5|l6" {
		t.Fatalf("back to six lines the box shows %q", got)
	}
	h.press(tea.KeyMsg{Type: tea.KeyUp}, tea.KeyMsg{Type: tea.KeyUp}, tea.KeyMsg{Type: tea.KeyEnd})
	h.screen()
	h.press(typed("x"))
	h.screen()
	h.press(typed("y"))
	if v := h.m.input.Value(); v != "l1\nl2\nl3\nl4xy\nl5\nl6" {
		t.Errorf("typed on line 4, the message is %q", v)
	}
}
