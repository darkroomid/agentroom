package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// copy under a message copies the text it was sent with, Markdown marks and all, and doesn't
// reply to it.
func TestTUICopyUnderAMessageCopiesIt(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.act(t, "Ship it", "copy")
	if !slices.Equal(*sent, []string{shipIt}) || h.status() != "📋 Copied engineer's message" {
		t.Errorf("copy sent %q and said %q", *sent, h.status())
	}
	if h.m.reply != 0 {
		t.Error("copy replied to the message")
	}
}

// delete under a message asks first. y takes it out of the room and the transcript: a restart
// doesn't bring it back, and no agent is told it. n keeps it.
func TestTUIDeleteUnderAMessageAsksThenDeletesIt(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.goTo(t, "proj")
	h.press(enter)
	h.room.Post(context.Background(), "engineer", "proj", "Keep this one.", nil, 0)
	h.room.Post(context.Background(), "engineer", "proj", "Drop this one.", nil, 0)
	h.waitFor(t, "Drop this one.")

	h.act(t, "Drop this one.", "delete")
	if got := h.status(); got != "Delete engineer's message? y/n" {
		t.Fatalf("delete asks %q", got)
	}
	h.press(letter('n'))
	h.act(t, "Drop this one.", "delete")
	h.press(letter('y'))
	waitFor(t, "the message to go", func() bool { return !strings.Contains(h.screen(), "Drop this one.") })
	if s := h.screen(); !strings.Contains(s, "Keep this one.") {
		t.Errorf("the other message went too:\n%s", s)
	}
	for _, e := range h.room.state.Transcript() {
		if e.Text == "Drop this one." {
			t.Error("the transcript still holds the deleted message")
		}
	}
	if pending, _ := h.room.state.Pending("product", "proj"); strings.Contains(pending, "Drop") || !strings.Contains(pending, "Keep") {
		t.Errorf("an agent is told:\n%s", pending)
	}

	again := newTUIModel(newTUI(h.room.cfg, h.room.state, func() {}, nil), h.room.cfg)
	again.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	for _, msg := range again.core.snapshot().msgs {
		if msg.text == "Drop this one." {
			t.Error("a restart brought the deleted message back")
		}
	}
}

// Selecting a whole bubble copies its text without the ↩, 📋 and ✕ under it.
func TestTUISelectingABubbleLeavesItsActionsOut(t *testing.T) {
	h := newTUIHarness(t)
	sent := h.copies()
	h.postShipIt(t)
	h.dragOver(t, "Ship", "✕")
	h.press(letter('y'))
	if len(*sent) != 1 || strings.Contains((*sent)[0], "✕") || !strings.Contains((*sent)[0], "Ship it") {
		t.Errorf("y copied %q", *sent)
	}
}

// ✕ clicked while writing: the question takes y, so the message goes, and what was being
// written stays on the line, without the y.
func TestTUIDeleteWhileWritingTakesTheAnswer(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.goTo(t, "proj")
	h.room.Post(context.Background(), "engineer", "proj", "Drop this one.", nil, 0)
	h.waitFor(t, "Drop this one.")
	h.press(enter, enter, typed("a draft"))
	if h.m.mode != typing {
		t.Fatalf("not writing: mode %v", h.m.mode)
	}
	h.act(t, "Drop this one.", "delete")
	h.press(letter('y'))
	waitFor(t, "the message to go", func() bool { return !strings.Contains(h.screen(), "Drop this one.") })
	if got := h.m.input.Value(); got != "a draft" || h.m.mode != typing {
		t.Errorf("the line holds %q, mode %v", got, h.m.mode)
	}
}

func TestDeletingTheOlderOfTwoIdenticalMessagesKeepsTheNewer(t *testing.T) {
	h := newTUIHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.goTo(t, "proj")
	h.press(enter)
	h.room.Post(context.Background(), "engineer", "proj", "ok", nil, 0)
	h.room.Post(context.Background(), "engineer", "proj", "ok", nil, 0)
	h.waitFor(t, "ok")
	h.act(t, "ok", "delete")
	h.press(letter('y'))
	waitFor(t, "one copy to remain", func() bool { return strings.Count(h.screen(), "ok") == 1 })
	var kept, dropped int
	for _, e := range h.room.state.Log {
		if e.Author != "engineer" || e.Text != "ok" {
			continue
		}
		if e.Deleted {
			dropped++
		} else {
			kept++
		}
	}
	if dropped != 1 || kept != 1 {
		t.Fatalf("transcript deleted %d copies and kept %d, want 1 and 1", dropped, kept)
	}
	for i, e := range h.room.state.Log {
		if e.Author == "engineer" && e.Text == "ok" && e.Deleted {
			for _, later := range h.room.state.Log[i+1:] {
				if later.Author == "engineer" && later.Text == "ok" && later.Deleted {
					t.Error("the newer copy was deleted too")
				}
				if later.Author == "engineer" && later.Text == "ok" && !later.Deleted {
					return
				}
			}
			t.Error("the deleted copy was the newest")
		}
	}
}
