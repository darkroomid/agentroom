package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A chat session past session_max_tokens is dropped after its turn, the group is told, and
// the next turn starts fresh from the messages already answered.
func TestABigSessionStartsFreshWithTheRecentMessages(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.SessionMaxTokens = 150_000
	ctx := context.Background()
	turn := func(msg string) {
		h.room.state.Append(h.project, "@me", msg)
		h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	}

	turn("plan the refund flow")
	if !strings.HasPrefix(h.room.state.Session("product", h.project), "fresh-1@") {
		t.Fatal("a small session wasn't kept")
	}
	turn("and the excess rules?") // resumes: no recap
	if strings.Contains(h.prompts(), "fresh session") {
		t.Errorf("a resumed turn got the recap:\n%s", h.prompts())
	}

	os.WriteFile(filepath.Join(h.bin, "context"), []byte("212000"), 0o644)
	turn("one more thing")
	if s := h.room.state.Session("product", h.project); s != "" {
		t.Errorf("a 212k session was kept: %q", s)
	}
	msgs := h.tg.messages()
	if last := msgs[len(msgs)-1]; !strings.HasPrefix(last, "🧹 [proj] My session reached 212k tokens") {
		t.Errorf("the group wasn't told: %q", last)
	}

	os.WriteFile(filepath.Join(h.bin, "context"), []byte("40000"), 0o644)
	os.Remove(filepath.Join(h.bin, "prompts.log"))
	turn("so, is the plan ready?")
	got := h.prompts()
	if !strings.Contains(got, "This is a fresh session.") || !strings.Contains(got, "@me: plan the refund flow") ||
		!strings.Contains(got, "@me: one more thing") || !strings.Contains(got, "since your last turn:\n\n") ||
		strings.Index(got, "one more thing") > strings.Index(got, "so, is the plan ready?") {
		t.Errorf("the fresh turn's prompt:\n%s", got)
	}
	if !strings.HasPrefix(h.room.state.Session("product", h.project), "fresh-1@") {
		t.Error("the fresh session wasn't kept")
	}

	// -1 never drops one.
	h.room.cfg.SessionMaxTokens = -1
	os.WriteFile(filepath.Join(h.bin, "context"), []byte("900000"), 0o644)
	turn("again")
	if h.room.state.Session("product", h.project) == "" {
		t.Error("session_max_tokens -1 dropped a session")
	}
}
