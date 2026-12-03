package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestPlansDetailPostsTheWholeDoc(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	dir, _ := h.room.cfg.ProjectDir(h.project)
	ctx := context.Background()
	say := func(text string) []string {
		before := len(h.tg.messages())
		h.room.onMessage(ctx, &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		return h.tg.messages()[before:]
	}
	lastMarkup := func() string { return h.tg.markups[len(h.tg.markups)-1] }

	doc := "# Return IDs\n\nGoal: callers get our row IDs.\n\n## Acceptance criteria\n1. `id` in user_certificate response.\n\n## Plan\n1. Add id to both responses.\n"
	huge := "# Huge\n\n" + strings.Repeat("A line of a very long PRD-derived feature doc.\n", 600)
	writeFiles(t, dir, map[string]string{
		"docs/todos.md":            "# Todos\n\n## Features\n1. [x] [Built one](features/1-built.md) #feature\n",
		"docs/features/1-built.md": "# Built one\n\nShipped.\n",
		".agentroom/backlog/todos.md": "# Todos\n\n## Features\n" +
			"2. [ ] [Approved one](features/2-a.md) #feature\n" +
			"3. [ ] [Return IDs](features/3-ids.md) #feature #awaiting-approval\n" +
			"4. [ ] [Huge](features/4-huge.md) #feature #awaiting-approval\n" +
			"5. [ ] No doc linked #feature\n" +
			"6. [ ] [Lost doc](features/6-lost.md) #feature\n",
		".agentroom/backlog/features/2-a.md":    "# Approved one\n\nQueued.\n",
		".agentroom/backlog/features/3-ids.md":  doc,
		".agentroom/backlog/features/4-huge.md": huge,
		".agentroom/plans-announced":            "3\n4\n",
	})

	// Waiting: the whole doc, formatted, with the buttons.
	for _, text := range []string{"/plans detail 3", "/plans detail #3", "/plans detail 3 #proj", "/plans  detail  3  proj"} {
		got := say(text)
		want := "[proj] 📄 #3 Return IDs · waiting for approval\n.agentroom/backlog/features/3-ids.md\n\n" +
			"<b>Return IDs</b>\n\nGoal: callers get our row IDs.\n\n<b>Acceptance criteria</b>\n\n" +
			"1. <code>id</code> in user_certificate response.\n\n<b>Plan</b>\n\n1. Add id to both responses."
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s:\n%q\nwant\n%q", text, got, want)
		}
		if m := lastMarkup(); !strings.Contains(m, `"callback_data":"plan-ok:proj:3"`) || !strings.Contains(m, `"callback_data":"plan-no:proj:3"`) {
			t.Errorf("%s: no Approve/Change buttons: %s", text, m)
		}
	}

	// Approved and done: the doc, without buttons. A done item's doc is read from docs/.
	for id, want := range map[string]string{
		"2": "[proj] 📄 #2 Approved one · approved\n.agentroom/backlog/features/2-a.md\n\n<b>Approved one</b>\n\nQueued.",
		"1": "[proj] 📄 #1 Built one · done\ndocs/features/1-built.md\n\n<b>Built one</b>\n\nShipped.",
	} {
		if got := say("/plans detail " + id); len(got) != 1 || got[0] != want || lastMarkup() != "" {
			t.Errorf("plan %s: %q markup %q, want %q without buttons", id, got, lastMarkup(), want)
		}
	}

	// A long doc stops after 3 messages, says where the rest is, and keeps the buttons on the last.
	got := say("/plans detail 4")
	if len(got) != 3 {
		t.Fatalf("huge doc posted %d messages, want 3", len(got))
	}
	for i, m := range got {
		if len(m) > 4096 {
			t.Errorf("message %d is %d bytes, over Telegram's limit", i, len(m))
		}
	}
	if !strings.HasSuffix(got[2], "\n\n… truncated, full doc: .agentroom/backlog/features/4-huge.md") {
		t.Errorf("last message doesn't say it was truncated: ...%q", got[2][len(got[2])-80:])
	}
	if n := len(h.tg.markups); h.tg.markups[n-3] != "" || h.tg.markups[n-2] != "" || !strings.Contains(h.tg.markups[n-1], "plan-ok:proj:4") {
		t.Errorf("buttons should be on the last message only: %q", h.tg.markups[n-3:])
	}

	for text, want := range map[string]string{
		"/plans detail":        "Usage: /plans detail <id> [#project], e.g. /plans detail 3",
		"/plans detail please": "Usage: /plans detail <id> [#project], e.g. /plans detail 3",
		"/plans detail 9":      "📋 No item #9 in proj's backlog. /todos lists it.",
		"/plans detail 5":      "Item #5 has no feature doc (its line has no link to a .md file).",
		"/plans detail 6":      "Item #6's feature doc .agentroom/backlog/features/6-lost.md is missing.",
	} {
		if got := say(text); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, ".agentroom", "plans-announced")); string(raw) != "3\n4\n" {
		t.Errorf("/plans detail changed plans-announced: %q", raw)
	}
	if h.prompts() != "" {
		t.Errorf("/plans detail called Claude:\n%s", h.prompts())
	}
}
