package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// served is agentroom serving h's room at a socket, as `agentroom serve` does, until the test
// ends or something stops it. Screens attach to it with attach.
type served struct {
	*tuiHarness
	done chan struct{} // closed once Run has returned
}

func serveTUI(t *testing.T) *served {
	t.Helper()
	h := newTUIHarness(t)
	dir, err := os.MkdirTemp("", "ar") // short: a socket's path has a limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h.room.cfg.StateFile = filepath.Join(dir, "state.json")
	ln, lock, err := listenTUI(h.room.cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.ui.ln, h.ui.stop = ln, cancel
	s := &served{tuiHarness: h, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		h.ui.Run(ctx, h.room.onInbound)
		lock.Close() // as the process exits
	}()
	t.Cleanup(func() {
		cancel()
		<-s.done
	})
	return s
}

// screen is a screen attached to agentroom in the background.
type screen struct {
	c *tuiClient
	m *tuiModel
}

func (s *served) attach(t *testing.T) *screen {
	t.Helper()
	c, err := dialTUI(s.room.cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.leave)
	m := newTUIModel(c, s.room.cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return &screen{c, m}
}

// press presses keys, each after the snapshots that came were drawn.
func (sc *screen) press(keys ...tea.KeyMsg) {
	for _, k := range keys {
		sc.drawn()
		sc.m.Update(k)
	}
}

func (sc *screen) drawn() {
	select {
	case <-sc.c.dirty:
		sc.m.Update(tuiDirty{})
	default:
	}
}

func (sc *screen) typeLine(s string) {
	sc.press(enter, enter, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}, enter)
}

// waitScreen waits until the screen shows want.
func (sc *screen) waitScreen(t *testing.T, want string) {
	t.Helper()
	waitFor(t, "the screen to show "+want, func() bool {
		sc.drawn()
		return strings.Contains(ansi.Strip(sc.m.View()), want)
	})
}

// A screen attached at the socket works the room as one in agentroom's own process does: what
// it types runs, and the answer shows on it.
func TestTUIAScreenAttachedAtTheSocketWorksTheRoom(t *testing.T) {
	s := serveTUI(t)
	sc := s.attach(t)
	for sc.m.pane != "proj" {
		sc.press(letter('j'))
	}
	sc.typeLine("/where")
	sc.waitScreen(t, "This room is proj.")
	if title, _ := s.panel(); title != "where · proj" {
		t.Errorf("agentroom's panel: %q", title)
	}
	sc.press(escape, letter('x'))
	if sc.m.snap.panel.id != 0 {
		t.Error("x left the panel on the screen")
	}
	waitFor(t, "agentroom to close the panel", func() bool { title, _ := s.panel(); return title == "" })
}

// Quitting a screen leaves agentroom and the turn it started running. The next screen shows
// the reply that came meanwhile.
func TestTUIAReplyThatCameWhileNoScreenWasAttachedShowsOnTheNext(t *testing.T) {
	s := serveTUI(t)
	sc := s.attach(t)
	for sc.m.pane != "proj" {
		sc.press(letter('j'))
	}
	s.setMode("wait")
	sc.typeLine("@pm_bot take your time")
	waitFor(t, "the turn to start", func() bool { return s.file("cwd") != "" })
	sc.press(escape, letter('q'))
	<-sc.c.gone
	os.WriteFile(filepath.Join(s.bin, "go"), nil, 0o644)
	waitFor(t, "the reply", func() bool { return strings.Contains(s.said("proj"), "product: on it") })
	select {
	case <-s.done:
		t.Fatal("quitting the screen stopped agentroom")
	default:
	}
	next := s.attach(t)
	for next.m.pane != "proj" {
		next.press(letter('j'))
	}
	next.waitScreen(t, "product")
	next.waitScreen(t, "on it")
}

// agentroom stop stops agentroom once its turns end. A second agentroom for the same state
// can't serve while the first runs.
func TestTUIStopStopsAgentroomAndOnlyOneServes(t *testing.T) {
	s := serveTUI(t)
	runtime.GC() // a lock only the GC would let go of is let go of here
	if _, _, err := listenTUI(s.room.cfg); !errors.Is(err, errAlreadyServing) {
		t.Errorf("a second agentroom listens: %v", err)
	}
	sc := s.attach(t)
	if err := stopTUI(s.room.cfg); err != nil {
		t.Fatal(err)
	}
	<-s.done
	<-sc.c.gone
	if _, err := os.Stat(tuiSocket(s.room.cfg)); !os.IsNotExist(err) {
		t.Errorf("the socket is still there: %v", err)
	}
}

// What a screen did shows on it at once, and a snapshot agentroom took before it took that in
// doesn't undo it.
func TestTUIAScreenKeepsWhatItDidUntilAgentroomTookItIn(t *testing.T) {
	c := &tuiClient{dirty: make(chan struct{}, 1), out: json.NewEncoder(io.Discard)}
	frame := func(open string, ack int) []byte {
		raw, _ := json.Marshal(tuiFrame{Snap: toWireSnap(tuiSnapshot{open: open, seen: map[string]int{}}, ack)})
		return raw
	}
	c.take(frame("proj", 0))
	c.show("other")
	if got := c.snapshot().open; got != "other" {
		t.Fatalf("after show: %q", got)
	}
	c.take(frame("proj", 0)) // taken before agentroom read the show
	if got := c.snapshot().open; got != "other" {
		t.Errorf("an older snapshot undid show: %q", got)
	}
	c.take(frame("proj", 1)) // agentroom took it in, then something else opened proj
	if got := c.snapshot().open; got != "proj" {
		t.Errorf("after the ack: %q", got)
	}
}
