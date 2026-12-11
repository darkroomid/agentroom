package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// shipIt is a message in Markdown, which its bubble draws without the marks.
const shipIt = "Ship **it**, then `make test`."

var ctrlY = tea.KeyMsg{Type: tea.KeyCtrlY}

// copies makes the clipboard a list: the text of each copy, in order.
func (h *tuiHarness) copies() *[]string {
	var sent []string
	h.m.copy = func(text string) error { sent = append(sent, text); return nil }
	return &sent
}

// postShipIt goes into proj and has the engineer post shipIt there.
func (h *tuiHarness) postShipIt(t *testing.T) {
	t.Helper()
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.goTo(t, "proj")
	h.press(enter)
	h.ui.Post(context.Background(), Post{As: "engineer", Project: "proj", Text: shipIt, Markdown: true})
	h.waitFor(t, "Ship it, then")
}

// A right-click on a message copies the text it was sent with, Markdown marks and all, and the
// status line says whose it was. It doesn't reply to it.
func TestTUIRightClickCopiesAMessage(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.pressOn(t, "Ship it", tea.MouseButtonRight)
	if !slices.Equal(*sent, []string{shipIt}) {
		t.Errorf("the right-click copied %q, want %q", *sent, shipIt)
	}
	if got := h.status(); got != "📋 Copied engineer's message" {
		t.Errorf("the status line after the copy: %q", got)
	}
	if h.m.mode == typing || h.m.reply != 0 {
		t.Errorf("the right-click started a reply to %d", h.m.reply)
	}
}

// A right-click on the room list or the room's header copies nothing and says nothing.
func TestTUIRightClickOnNoMessageCopiesNothing(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.pressOn(t, "PROJECTS", tea.MouseButtonRight)
	h.pressOn(t, "works in", tea.MouseButtonRight)
	if len(*sent) != 0 || h.status() != "" {
		t.Errorf("right-clicks on no message copied %q and said %q", *sent, h.status())
	}
}

// dragOver presses the left button where the screen shows first, moves to the last column of
// last, and lets go there.
func (h *tuiHarness) dragOver(t *testing.T, first, last string) {
	t.Helper()
	x, y := h.find(t, first)
	toX, toY := h.find(t, last)
	toX += lipgloss.Width(last) - 1
	h.mouse(x, y, tea.MouseActionPress, tea.MouseButtonLeft)
	h.mouse(toX, toY, tea.MouseActionMotion, tea.MouseButtonLeft)
	h.mouse(toX, toY, tea.MouseActionRelease, tea.MouseButtonLeft)
}

// howToCopy is what y says with nothing selected.
const howToCopy = "Drag over text to select it, then y. Right-click copies a whole message."

// A drag over part of a message selects the text drawn there, and y copies just that: the
// drawn text, not the Markdown. The key bar names y while there's a selection. The drag starts
// no reply, and y lets the selection go.
func TestTUIDraggingOverAMessageSelectsWhatYCopies(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.dragOver(t, "it, then", "then")
	if h.m.mode != inRoom || h.m.reply != 0 {
		t.Errorf("the drag left mode %d, replying to %d", h.m.mode, h.m.reply)
	}
	if s := h.screen(); !strings.Contains(s, "y copy") {
		t.Errorf("the key bar with a selection doesn't name y:\n%s", s)
	}
	h.press(letter('y'))
	if !slices.Equal(*sent, []string{"it, then"}) {
		t.Errorf("y copied %q, want %q", *sent, "it, then")
	}
	if got := h.status(); got != "📋 Copied 1 line" {
		t.Errorf("the status line after y: %q", got)
	}
	h.press(letter('y'))
	if len(*sent) != 1 || h.status() != howToCopy {
		t.Errorf("a second y copied %q and said %q", *sent, h.status())
	}
}

// A drag from one bubble into the next copies the lines between as the screen shows them,
// without the bubbles' borders or the spaces beside them: the second bubble's sender and time,
// the blank line between the bubbles, and the blank line inside one stay.
func TestTUIADragAcrossBubblesCopiesTheirTextWithoutBorders(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.goTo(t, "proj")
	h.press(enter)
	h.ui.Post(context.Background(), Post{As: "engineer", Project: "proj", Text: "Ship it on Friday."})
	mine := &tuiMsg{pane: "proj", from: "@me", text: "Not yet.\n\nTests first."}
	h.ui.add(mine)
	h.waitFor(t, "Tests first.")
	h.dragOver(t, "on Friday", "Tests first.")
	h.press(letter('y'))
	want := "on Friday.\n\n@me " + mine.at.Format("15:04") + "\nNot yet.\n\nTests first."
	if !slices.Equal(*sent, []string{want}) {
		t.Errorf("y copied %q, want %q", *sent, want)
	}
	if got := h.status(); got != "📋 Copied 6 lines" {
		t.Errorf("the status line after y: %q", got)
	}
}

// The selected cells are drawn reversed, in the room's messages only. A wide character the drag
// starts in the middle of is selected whole, and its line keeps the screen's width.
func TestTUIASelectionIsDrawnReversed(t *testing.T) {
	inColour(t)
	h := newTUIHarness(t)
	sent := h.copies()
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.goTo(t, "proj")
	h.press(enter)
	h.ui.Post(context.Background(), Post{As: "engineer", Project: "proj", Text: "Open 📂 docs now"})
	h.waitFor(t, "docs now")
	x, y := h.find(t, "📂")
	toX, _ := h.find(t, "docs")
	h.mouse(x+1, y, tea.MouseActionPress, tea.MouseButtonLeft) // the folder's second cell
	h.mouse(toX+3, y, tea.MouseActionMotion, tea.MouseButtonLeft)
	h.mouse(toX+3, y, tea.MouseActionRelease, tea.MouseButtonLeft)
	h.m.refresh()
	screen := h.m.View()
	lines := strings.Split(screen, "\n")
	if want := selected.Render("📂 docs"); !strings.Contains(lines[y], want) || strings.Count(screen, "\x1b[7m") != 1 {
		t.Errorf("the selection should be drawn as %q, and only it reversed: %q", want, lines[y])
	}
	if w := lipgloss.Width(lines[y]); w != h.m.w {
		t.Errorf("the selection's line is %d wide, want %d: %q", w, h.m.w, lines[y])
	}
	h.press(letter('y'))
	if !slices.Equal(*sent, []string{"📂 docs"}) {
		t.Errorf("y copied %q, want %q", *sent, "📂 docs")
	}
}

// A click on a message, the left button let go where it went down, neither replies to it nor
// selects anything.
func TestTUIAClickOnAMessageSelectsNothing(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.clickOn(t, "Ship it")
	if s := h.screen(); h.m.mode == typing || h.m.reply != 0 || strings.Contains(s, "↩ engineer: Ship") {
		t.Fatalf("the click replied to the message:\n%s", s)
	}
	h.press(letter('y'))
	if len(*sent) != 0 || h.status() != howToCopy {
		t.Errorf("y after a click copied %q and said %q", *sent, h.status())
	}
}

// A drag that starts while writing leaves the input line as Esc does, keeping what was
// written, so y copies rather than being typed. Enter goes back to the line.
func TestTUIADragWhileWritingLeavesTheLine(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.press(enter, typed("draft"))
	h.dragOver(t, "Ship", "then")
	h.press(letter('y'))
	if !slices.Equal(*sent, []string{"Ship it, then"}) {
		t.Errorf("y after a drag from the input line copied %q", *sent)
	}
	h.press(enter)
	if s := h.screen(); h.m.mode != typing || !strings.Contains(s, "› draft") {
		t.Errorf("the line lost what was written:\n%s", s)
	}
}

// y with nothing selected copies nothing and says how to select. In the room list it says to go
// into the room, as the room's other keys do.
func TestTUIYWithoutASelectionSaysHowToCopy(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.press(letter('y'))
	if got := h.status(); got != howToCopy {
		t.Errorf("y in the room said %q", got)
	}
	h.press(escape, letter('y'))
	if got := h.status(); got != "Press Enter to go into the room first." {
		t.Errorf("y in the room list said %q", got)
	}
	if len(*sent) != 0 {
		t.Errorf("y with nothing selected copied %q", *sent)
	}
}

// Esc lets the selection go and stays in the room; a second Esc goes back to the room list.
func TestTUIEscDropsTheSelection(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.dragOver(t, "Ship", "then")
	h.press(escape)
	if s := h.screen(); h.m.mode != inRoom || strings.Contains(s, "y copy") {
		t.Fatalf("after Esc, mode %d:\n%s", h.m.mode, s)
	}
	h.press(letter('y'))
	if len(*sent) != 0 || h.status() != howToCopy {
		t.Errorf("y after Esc copied %q and said %q", *sent, h.status())
	}
	h.press(escape)
	if h.m.mode != navigating {
		t.Errorf("a second Esc left mode %d", h.m.mode)
	}
}

// A selection lasts while the text it took in stays where it was: a new message below it keeps
// it, and another room on screen lets it go.
func TestTUIASelectionLastsWhileItsTextStays(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.dragOver(t, "Ship", "Ship")
	h.ui.Post(context.Background(), Post{As: "product", Project: "proj", Text: "Agreed."})
	h.waitFor(t, "Agreed.")
	h.press(letter('y'))
	h.dragOver(t, "Ship", "Ship")
	h.ui.Open("other")
	h.waitHeader(t, "other")
	h.press(letter('y'))
	if !slices.Equal(*sent, []string{"Ship"}) || h.status() != howToCopy {
		t.Errorf("y copied %q and then said %q", *sent, h.status())
	}
}

// Ctrl+Y copies nothing, in the room or while replying.
func TestTUICtrlYCopiesNothing(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.dragOver(t, "Ship", "Ship")
	h.press(ctrlY)
	h.act(t, "Ship it", "reply")
	h.press(ctrlY)
	if s := h.screen(); len(*sent) != 0 || strings.Contains(s, "ctrl+y") {
		t.Errorf("Ctrl+Y copied %q; the screen:\n%s", *sent, s)
	}
}

// A copy the terminal can't take shows as an error in the status line.
func TestTUIACopyThatFailsShowsTheError(t *testing.T) {
	h := newTUIHarness(t)
	h.postShipIt(t)
	h.m.copy = func(string) error { return errors.New("write /dev/stdout: broken pipe") }
	h.pressOn(t, "Ship it", tea.MouseButtonRight)
	if got := h.status(); !strings.HasPrefix(got, "❌") || !strings.Contains(got, "broken pipe") {
		t.Errorf("the status line after a failed copy: %q", got)
	}
}

// The terminal's copy is OSC 52: ESC ] 52 ; c ; the text in base64, then BEL. A terminal that
// honours it puts the text on the system clipboard. A write that fails is the copy's error.
func TestOSC52SendsTheTextInBase64(t *testing.T) {
	var b bytes.Buffer
	if err := osc52(&b, shipIt); err != nil {
		t.Fatal(err)
	}
	if got, want := b.String(), "\x1b]52;c;U2hpcCAqKml0KiosIHRoZW4gYG1ha2UgdGVzdGAu\a"; got != want {
		t.Errorf("the sequence is %q, want %q", got, want)
	}
	f, err := os.CreateTemp(t.TempDir(), "closed")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := osc52(f, shipIt); err == nil {
		t.Error("a write to a closed file copied without an error")
	}
}

func TestOSC9SendsTheText(t *testing.T) {
	var b bytes.Buffer
	if err := osc9(&b, "product in proj: on it\nnext"); err != nil {
		t.Fatal(err)
	}
	if got, want := b.String(), "\x1b]9;product in proj: on itnext\a"; got != want {
		t.Errorf("the sequence is %q, want %q", got, want)
	}
}

// A drag over code copies its lines as written: without the bar before each row, and a line
// too wide for the bubble back in one piece, without the ↪ its rows go on after, whether it
// broke at a space or inside a word.
func TestTUICopyingWrappedCodeGivesBackItsLines(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.goTo(t, "proj")
	sum := "return cart.Sum(" + strings.Repeat("value, ", 30) + "done)"
	wide := "Z" + strings.Repeat("W", 300) + "Q"
	h.ui.Post(context.Background(), Post{As: "product", Project: "proj", Markdown: true,
		Text: "```\n" + sum + "\n" + wide + "\n```"})
	h.waitFor(t, "return cart")
	h.dragOver(t, "return cart", "WQ")
	h.press(letter('y'))
	if want := sum + "\n" + wide; len(*sent) != 1 || (*sent)[0] != want {
		t.Errorf("y copied\n%q\nwant\n%q", *sent, want)
	}
}
