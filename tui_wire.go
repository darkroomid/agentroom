package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"time"
)

// A screen attached to agentroom in the background and the agentroom it attaches to talk in
// JSON, one value a line, over a unix socket. agentroom sends a tuiFrame: first its build, then
// a snapshot each time something changes. The screen sends a tuiOp for each thing the person does.

// tuiFrame is what agentroom sends a screen.
type tuiFrame struct {
	Build string    `json:"build,omitempty"` // the first frame: which agentroom this is
	Snap  *wireSnap `json:"snap,omitempty"`
}

// tuiOp is what the person did, as a tuiCore call. Seq numbers a screen's ops from 1; a
// snapshot's Ack is the last one it took in.
type tuiOp struct {
	Seq  int    `json:"seq"`
	Op   string `json:"op"` // say, tap, answer, hush, show, look, close, remove, menu, notice or stop
	Pane string `json:"pane,omitempty"`
	Text string `json:"text,omitempty"`
	Data string `json:"data,omitempty"`
	To   int    `json:"to,omitempty"` // say: the message it replies to
	ID   int    `json:"id,omitempty"` // tap, remove: the message
	N    int    `json:"n,omitempty"`  // look: how many messages from others pane holds
}

// apply makes op's call on core. stop isn't a tuiCore call: it stops agentroom.
func (op tuiOp) apply(core tuiCore, stop func()) {
	switch op.Op {
	case "say":
		core.sayTo(op.Pane, op.Text, op.To)
	case "tap":
		core.tap(op.ID, op.Data)
	case "answer":
		core.answer(op.Text)
	case "hush":
		core.hush()
	case "show":
		core.show(op.Pane)
	case "look":
		core.look(op.Pane, op.N)
	case "close":
		core.closePanel()
	case "remove":
		core.remove(op.ID)
	case "menu":
		core.menu()
	case "notice":
		core.notice(op.Text)
	case "stop":
		stop()
	}
}

// local applies op to a snapshot the way agentroom will, so the screen shows it before agentroom
// says it did. It reports whether op changes what the screen shows at all.
func (op tuiOp) local(s *tuiSnapshot) bool {
	switch op.Op {
	case "show":
		s.open = op.Pane
	case "look":
		s.seen[op.Pane] = op.N
	case "hush":
		s.status = ""
	case "close":
		s.panel, s.title, s.cmd = tuiMsg{}, "", ""
	default:
		return false
	}
	return true
}

// wireMsg is a tuiMsg in JSON.
type wireMsg struct {
	ID      int         `json:"id"`
	Pane    string      `json:"pane"`
	From    string      `json:"from"`
	Tag     string      `json:"tag,omitempty"`
	Text    string      `json:"text"`
	List    []Button    `json:"list,omitempty"`
	MD      bool        `json:"md,omitempty"`
	Buttons [][]Button  `json:"buttons,omitempty"`
	Parts   []PanelPart `json:"parts,omitempty"`
	Tapped  bool        `json:"tapped,omitempty"`
	File    string      `json:"file,omitempty"`
	Quote   string      `json:"quote,omitempty"`
	At      time.Time   `json:"at"`
}

func toWireMsg(m tuiMsg) wireMsg {
	return wireMsg{m.id, m.pane, m.from, m.tag, m.text, m.list, m.md, m.buttons, m.parts, m.tapped, m.file, m.quote, m.at}
}

func (w wireMsg) msg() tuiMsg {
	return tuiMsg{w.ID, w.Pane, w.From, w.Tag, w.Text, w.List, w.MD, w.Buttons, w.Parts, w.Tapped, w.File, w.Quote, w.At}
}

// wireSnap is a tuiSnapshot in JSON, with the last op it took in from the screen it goes to.
type wireSnap struct {
	Ack         int                  `json:"ack"`
	Msgs        []wireMsg            `json:"msgs"`
	Working     map[string]time.Time `json:"working"`
	Busy        map[string]bool      `json:"busy"`
	Typing      map[string]string    `json:"typing"`
	Counts      map[string]int       `json:"counts"`
	Seen        map[string]int       `json:"seen"`
	Last        map[string]int       `json:"last"`
	Open        string               `json:"open"`
	Status      string               `json:"status,omitempty"`
	Until       time.Time            `json:"until"`
	Panel       wireMsg              `json:"panel"`
	Title       string               `json:"title,omitempty"`
	Cmd         string               `json:"cmd,omitempty"`
	User        string               `json:"user"`
	Rooms       [3][]string          `json:"rooms"`
	Members     map[string][]string  `json:"members"`
	RoomProject map[string]string    `json:"room_project"`
	Active      string               `json:"active"`
}

func toWireSnap(s tuiSnapshot, ack int) *wireSnap {
	w := &wireSnap{ack, make([]wireMsg, len(s.msgs)), s.working, s.busy, s.typing, s.counts, s.seen, s.last, s.open,
		s.status, s.until, toWireMsg(s.panel), s.title, s.cmd, s.user, s.rooms, s.members, s.roomProject, s.active}
	for i, m := range s.msgs {
		w.Msgs[i] = toWireMsg(m)
	}
	return w
}

func (w *wireSnap) snapshot() tuiSnapshot {
	s := tuiSnapshot{make([]tuiMsg, len(w.Msgs)), w.Working, w.Busy, w.Typing, w.Counts, w.Seen, w.Last, w.Open, w.Status,
		w.Panel.msg(), w.Title, w.Cmd, w.Until, w.User, w.Rooms, w.Members, w.RoomProject, w.Active}
	for i, m := range w.Msgs {
		s.msgs[i] = m.msg()
	}
	return s
}

// buildID names this agentroom's build: a screen and the agentroom it attaches to should be the
// same one. "" when the binary can't be read.
func buildID() string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	f, err := os.Open(self)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}
