package main

import (
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestRoomFilterKeepsNamesThatContainTheQuery(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "other")
	h.press(letter('f'))
	h.write("PRO")
	if !h.listed("proj") || !h.listed("product") || h.listed("other") {
		t.Fatalf("PRO keeps proj and product, and drops other:\n%s", h.screen())
	}
	if h.m.filter.mark != "dm:product" {
		t.Fatalf("the mark moved to %q, the first visible room, because other does not match", h.m.filter.mark)
	}
	h.press(letter('j'))
	if h.m.filter.mark != "proj" || h.m.pane != "other" {
		t.Fatalf("j marks %q and the open room is %q", h.m.filter.mark, h.m.pane)
	}
	for range 3 {
		h.press(arrow(tea.KeyBackspace))
	}
	if h.m.filter.query != "" || h.m.filter.mark != "" || !h.listed("other") || !h.listed("proj") {
		t.Fatalf("an empty query restores the list, mark %q query %q:\n%s", h.m.filter.mark, h.m.filter.query, h.screen())
	}
}

func TestTUIFindFiltersTheRoomList(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(letter('f'))
	if s := h.screen(); !strings.Contains(s, "find room ›") {
		t.Fatalf("f on the room list:\n%s", s)
	}
	h.write("pro")
	if !h.listed("proj") || h.listed("other") {
		t.Fatalf("pro:\n%s", h.screen())
	}
	if h.m.pane != "proj" {
		t.Fatalf("the open room changed to %s while typing", h.m.pane)
	}
	h.press(enter)
	if h.m.pane != "proj" || h.m.mode != inRoom || h.m.finding != findNone {
		t.Fatalf("enter opened %s in mode %v, find %v", h.m.pane, h.m.mode, h.m.finding)
	}
	h.press(escape, letter('f'))
	h.write("zzz")
	if h.status() != "No room matches." || h.listed("proj") || h.listed("other") {
		t.Fatalf("zzz, status %q:\n%s", h.status(), h.screen())
	}
	h.press(escape)
	if h.m.mode != navigating || !h.listed("proj") || !h.listed("other") || h.m.filter.query != "" {
		t.Fatalf("esc restores the list, mode %v:\n%s", h.m.mode, h.screen())
	}
}

func TestRoomFilterStaysCheap(t *testing.T) {
	h := newTUIHarness(t)
	const n = 20000
	h.m.rows()
	base := elapsed(n, func() { h.m.rows() })
	h.m.filter.query = "pro"
	filtered := elapsed(n, func() { h.m.rows() })
	if base < time.Millisecond {
		base = time.Millisecond
	}
	if filtered > base*10 {
		t.Fatalf("filtered rows took %s, baseline %s", filtered, base)
	}
}

func TestTextSearchHitsTheOlderMessageOnce(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	old := h.ui.add(&tuiMsg{pane: "proj", from: "qa", text: "the Zephyr stone"})
	h.ui.add(&tuiMsg{pane: "proj", from: "product", text: "newest lighthouse"})
	twice := h.ui.add(&tuiMsg{pane: "proj", from: "qa", text: "zephyr and zephyr again"})
	h.m.refresh()
	hits := h.m.textHits("ZEPHYR")
	if len(hits) != 2 || hits[0].id != twice || hits[1].id != old {
		t.Fatalf("hits %+v, want id %d then %d", hits, twice, old)
	}
	if strings.Contains(hits[0].label, "lighthouse") || !strings.Contains(hits[1].label, "Zephyr") {
		t.Fatalf("labels %+v", hits)
	}
}

func TestTextSearchSkipsMessagesTheRoomDoesNotDraw(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.ui.add(&tuiMsg{pane: "proj", from: "qa", text: "ancient-token"})
	firstKept := h.ui.add(&tuiMsg{pane: "proj", from: "qa", text: "note 0"})
	for i := 1; i < paneKeep; i++ {
		h.ui.add(&tuiMsg{pane: "proj", from: "qa", text: "note " + strconv.Itoa(i)})
	}
	h.m.refresh()
	if hits := h.m.textHits("ancient-token"); len(hits) != 0 {
		t.Fatalf("a message outside the newest %d was a hit: %+v", paneKeep, hits)
	}
	hits := h.m.textHits("note 0")
	if len(hits) != 1 || hits[0].id != firstKept {
		t.Fatalf("note 0 hits %+v, want id %d", hits, firstKept)
	}
}

func TestTUIFindScrollsToTheMatchingMessage(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	h.press(enter)
	h.ui.add(&tuiMsg{pane: "proj", from: "qa", text: "the zephyr stone sits here"})
	for i := 0; i < 40; i++ {
		h.ui.add(&tuiMsg{pane: "proj", from: "qa", text: "filler line " + strconv.Itoa(i)})
	}
	h.ui.add(&tuiMsg{pane: "proj", from: "product", text: "newest only lighthouse"})
	h.m.refresh()
	h.m.view.GotoBottom()
	if strings.Contains(h.screen(), "zephyr") {
		t.Fatalf("zephyr is already on screen:\n%s", h.screen())
	}
	h.press(letter('f'))
	if s := h.screen(); !strings.Contains(s, "find ›") {
		t.Fatalf("f in the room:\n%s", s)
	}
	h.write("zephyr")
	h.press(enter)
	s := h.screen()
	if h.status() == "No message matches." || !strings.Contains(s, "matches") || !strings.Contains(s, "zephyr") {
		t.Fatalf("the hit list:\n%s", s)
	}
	if len(h.m.hits) != 1 || strings.Contains(h.m.hits[0].label, "lighthouse") {
		t.Fatalf("hits %+v", h.m.hits)
	}
	h.press(escape)
	s = h.screen()
	if h.m.finding != findNone || strings.Contains(s, "zephyr") || !strings.Contains(s, "lighthouse") || strings.Contains(s, "matches ─ x close") {
		t.Fatalf("esc closed the list and left the room where it was, find %v:\n%s", h.m.finding, s)
	}
	h.press(letter('f'))
	h.write("zephyr")
	h.press(enter, enter)
	s = h.screen()
	if !strings.Contains(s, "zephyr") || strings.Contains(s, "matches ─ x close") {
		t.Fatalf("enter on the hit:\n%s", s)
	}
	h.press(letter('f'))
	h.write("notaword")
	h.press(enter)
	if h.status() != "No message matches." || strings.Contains(h.screen(), "matches ─ x close") {
		t.Fatalf("a missing word, status %q:\n%s", h.status(), h.screen())
	}
}

func TestTextSearchStaysCheap(t *testing.T) {
	h := newTUIHarness(t)
	h.goTo(t, "proj")
	for i := 0; i < paneKeep; i++ {
		h.ui.add(&tuiMsg{pane: "proj", from: "qa", text: "note " + strconv.Itoa(i) + " alpha"})
	}
	h.m.refresh()
	start := time.Now()
	_ = h.m.content()
	base := time.Since(start)
	start = time.Now()
	_ = h.m.textHits("alpha")
	search := time.Since(start)
	if base < time.Millisecond {
		base = time.Millisecond
	}
	if search > base*10 {
		t.Fatalf("search took %s, one content build %s", search, base)
	}
}

func elapsed(n int, fn func()) time.Duration {
	start := time.Now()
	for range n {
		fn()
	}
	return time.Since(start)
}
