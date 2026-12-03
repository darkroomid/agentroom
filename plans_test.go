package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestPlansCommandRepostsOnePlanByID(t *testing.T) {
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

	// Plan 3 was announced long ago; /plans 3 posts it again anyway. Plan 4 also waits, plan 2
	// is approved already.
	writeFiles(t, dir, map[string]string{
		".agentroom/backlog/todos.md": "# Todos\n\n<!-- next-id: 5 -->\n\n## Features\n" +
			"2. [ ] [Approved one](features/2-a.md) #feature ~small\n" +
			"3. [ ] [Return IDs](features/3-ids.md) #feature ~small #awaiting-approval\n" +
			"4. [ ] [Other plan](features/4-other.md) #feature ~small #awaiting-approval\n",
		".agentroom/backlog/features/3-ids.md": "# Return IDs\n\n## Plan\n1. Add id to both responses.\n",
		".agentroom/plans-announced":           "3\n4\n",
	})

	for _, text := range []string{"/plans", "/plans please", "/plans proj"} {
		if got, _ := say(text); got != "Usage: /plans <id> [#project], e.g. /plans 3" {
			t.Errorf("%s: %q", text, got)
		}
	}

	want := "[proj] 📋 Plan for #3 Return IDs (.agentroom/backlog/features/3-ids.md)\n1. Add id to both responses.\n\nApprove to let Noodle build it."
	for _, text := range []string{"/plans 3", "/plans #3", "/plans 3 proj", "/plans 3 #proj", "/plans@pm_bot 3"} {
		before := sent()
		text, markup := say(text)
		if text != want {
			t.Errorf("card:\n%s\nwant\n%s", text, want)
		}
		if n := sent() - before; n != 1 {
			t.Errorf("posted %d messages, want only plan 3's card", n)
		}
		if !strings.Contains(markup, `"callback_data":"plan-ok:proj:3"`) || !strings.Contains(markup, `"callback_data":"plan-no:proj:3"`) {
			t.Errorf("card has no Approve/Change buttons: %s", markup)
		}
	}

	notWaiting := func(id, project string) string {
		return "📋 Plan #" + id + " in " + project + " isn't waiting for approval (approved, done, or not in .agentroom/backlog/todos.md). /todos shows the backlog."
	}
	if got, _ := say("/plans 2"); got != notWaiting("2", "proj") {
		t.Errorf("approved plan: %q", got)
	}
	if got, _ := say("/plans 3 #other"); got != notWaiting("3", "other") {
		t.Errorf("other project: %q", got)
	}
	if got, _ := say("/plans 3 nope"); !strings.Contains(got, `project "nope" not found`) {
		t.Errorf("unknown project: %q", got)
	}

	h.room.onButton(ctx, h.room.bots["product"], &models.CallbackQuery{ID: "cb", From: models.User{ID: 7, Username: "me"}, Data: "plan-ok:proj:3"})
	if got, _ := say("/plans 3"); got != notWaiting("3", "proj") {
		t.Errorf("after approving: %q", got)
	}
	if h.prompts() != "" {
		t.Errorf("/plans called Claude:\n%s", h.prompts())
	}
}
