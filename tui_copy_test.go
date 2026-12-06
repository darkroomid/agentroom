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
)

// shipIt is a message in Markdown, which its bubble draws without the marks.
const shipIt = "Ship **it**, then `make test`."

var ctrlY = tea.KeyMsg{Type: tea.KeyCtrlY}

// copies makes the clipboard a list: the text of each copy, in order.
func (h *tuiHarness) copies() *[]string {
	var sent []string
	h.ui.copy = func(text string) error { sent = append(sent, text); return nil }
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

// While writing a reply, Ctrl+Y copies the message it replies to and leaves the line as it was.
// The key bar says so.
func TestTUICtrlYCopiesTheMessageRepliedTo(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.clickOn(t, "Ship it")
	if s := h.screen(); !strings.Contains(s, "ctrl+y copy it") {
		t.Errorf("the key bar while replying doesn't name ctrl+y:\n%s", s)
	}
	h.press(typed("done?"), ctrlY)
	if !slices.Equal(*sent, []string{shipIt}) {
		t.Errorf("Ctrl+Y copied %q, want %q", *sent, shipIt)
	}
	if got := h.status(); got != "📋 Copied engineer's message" {
		t.Errorf("the status line after Ctrl+Y: %q", got)
	}
	if s := h.screen(); h.m.mode != typing || !strings.Contains(s, "↩ engineer") || !strings.Contains(s, "› done?") {
		t.Errorf("Ctrl+Y changed the reply being written:\n%s", s)
	}
}

// Ctrl+Y without a reply, in the room or on the input line, copies nothing and says how to.
func TestTUICtrlYWithoutAReplySaysHowToCopy(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	for _, where := range []string{"in the room", "on the input line"} {
		h.press(ctrlY)
		if got := h.status(); !strings.HasPrefix(got, "Right-click a message to copy it") {
			t.Errorf("Ctrl+Y %s said %q", where, got)
		}
		h.ui.hush()
		h.press(enter)
	}
	if len(*sent) != 0 {
		t.Errorf("Ctrl+Y with no reply copied %q", *sent)
	}
}

// A copy the terminal can't take shows as an error in the status line.
func TestTUIACopyThatFailsShowsTheError(t *testing.T) {
	h := newTUIHarness(t)
	h.postShipIt(t)
	h.ui.copy = func(string) error { return errors.New("write /dev/stdout: broken pipe") }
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
