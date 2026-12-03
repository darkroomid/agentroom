package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestPlansCommandShowsOnePlanByID(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	dir, _ := h.room.cfg.ProjectDir(h.project)
	os.Mkdir(filepath.Join(h.room.cfg.WorkspaceRoot, "other"), 0o755)
	ctx := context.Background()
	sent := func() int { return len(h.tg.messages()) }
	say := func(text string) (string, string) {
		h.room.onMessage(ctx, &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		msgs := h.tg.messages()
		return msgs[len(msgs)-1], h.tg.markups[len(h.tg.markups)-1]
	}
	buttons := func(markup, id string) bool {
		return strings.Contains(markup, `"callback_data":"plan-ok:proj:`+id+`"`) &&
			strings.Contains(markup, `"callback_data":"plan-no:proj:`+id+`"`)
	}

	// 1 is built (its doc moved to docs/), 2 is approved, 3 and 4 wait. 3 was announced long ago.
	writeFiles(t, dir, map[string]string{
		"docs/todos.md":            "# Todos\n\n## Features\n1. [x] [Built one](features/1-built.md) #feature ~small\n",
		"docs/features/1-built.md": "# Built one\n\n## Plan\n1. Build it.\n",
		".agentroom/backlog/todos.md": "# Todos\n\n<!-- next-id: 5 -->\n\n## Features\n" +
			"2. [ ] [Approved one](features/2-a.md) #feature ~small\n" +
			"3. [ ] [Return IDs](features/3-ids.md) #feature ~small #awaiting-approval\n" +
			"4. [ ] [Other plan](features/4-other.md) #feature ~small #awaiting-approval\n",
		".agentroom/backlog/features/2-a.md":   "# Approved one\n\n## Plan\n1. Do a.\n",
		".agentroom/backlog/features/3-ids.md": "# Return IDs\n\n## Plan\n1. Add id to both responses.\n",
		".agentroom/plans-announced":           "3\n4\n",
	})

	if got, _ := say("/plans please"); got != "Usage: /plans <id> [#project], e.g. /plans 3. Whole doc: /plans detail <id>" {
		t.Errorf("/plans please: %q", got)
	}
	// Without an item: the plans waiting for approval, each with its Plan and Docs buttons.
	for _, text := range []string{"/plans", "/plans proj", "/plans #proj"} {
		got, markup := say(text)
		if got != "🗂 Waiting for approval in proj:\n#3 Return IDs\n#4 Other plan\n\nTap Plan for its steps and Approve, Docs for the plan, TRD and TSD." {
			t.Errorf("%s: %q", text, got)
		}
		for _, want := range []string{`"text":"📋 #3 Plan","callback_data":"run:proj:plan.3"`, `"text":"📄 Docs","callback_data":"run:proj:detail.3"`,
			`"callback_data":"run:proj:plan.4"`} {
			if !strings.Contains(markup, want) {
				t.Errorf("%s: buttons lack %s: %s", text, want, markup)
			}
		}
	}

	// A plan waiting for approval comes with its buttons, and only that one card is posted.
	waiting := "[proj] 📋 Plan for #3 Return IDs (.agentroom/backlog/features/3-ids.md)\n\n1. Add id to both responses.\n\nApprove to let Noodle build it."
	for _, text := range []string{"/plans 3", "/plans #3", "/plans 3 proj", "/plans 3 #proj", "/plans@pm_bot 3"} {
		before := sent()
		got, markup := say(text)
		if got != waiting {
			t.Errorf("%s:\n%s\nwant\n%s", text, got, waiting)
		}
		if n := sent() - before; n != 1 {
			t.Errorf("%s posted %d messages, want only plan 3's card", text, n)
		}
		if !buttons(markup, "3") {
			t.Errorf("%s: card has no Approve/Change buttons: %s", text, markup)
		}
	}

	// Approved and built plans are shown as they stand, with only their Docs button.
	for id, want := range map[string]string{
		"2": "[proj] 📋 Plan for #2 Approved one (.agentroom/backlog/features/2-a.md)\n\n1. Do a.\n\n✅ Approved: Noodle builds it on its next cycle.",
		"1": "[proj] 📋 Plan for #1 Built one (docs/features/1-built.md)\n\n1. Build it.\n\n✔️ Done: built and committed.",
	} {
		got, markup := say("/plans " + id)
		if got != want {
			t.Errorf("plan %s:\n%s\nwant\n%s", id, got, want)
		}
		if markup != `{"inline_keyboard":[[{"text":"📄 Docs","callback_data":"run:proj:detail.`+id+`"}]]}` {
			t.Errorf("plan %s has buttons: %s", id, markup)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, ".agentroom", "plans-announced")); string(raw) != "3\n4\n" {
		t.Errorf("showing approved or done plans changed plans-announced: %q", raw)
	}

	if got, _ := say("/plans 9"); got != "📋 No item #9 in proj's backlog. /todos lists it." {
		t.Errorf("missing item: %q", got)
	}
	if got, _ := say("/plans 3 #other"); got != "📋 No item #3 in other's backlog. /todos lists it." {
		t.Errorf("other project: %q", got)
	}
	if got, _ := say("/plans 3 nope"); !strings.Contains(got, `project "nope" not found`) {
		t.Errorf("unknown project: %q", got)
	}

	// Once approved, plan 3 is still shown, now without buttons.
	h.room.onButton(ctx, h.room.bots["product"], &models.CallbackQuery{ID: "cb", From: models.User{ID: 7, Username: "me"}, Data: "plan-ok:proj:3"})
	got, markup := say("/plans 3")
	if !strings.HasSuffix(got, "\n\n✅ Approved: Noodle builds it on its next cycle.") || strings.Contains(markup, "plan-ok") {
		t.Errorf("after approving:\n%s\nmarkup %q", got, markup)
	}
	if h.prompts() != "" {
		t.Errorf("/plans called Claude:\n%s", h.prompts())
	}
}
