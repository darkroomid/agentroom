package main

import (
	"context"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestPlansCommandRepostsWaitingPlansWithButtons(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	dir, _ := h.room.cfg.ProjectDir(h.project)
	ctx := context.Background()
	say := func(text string) (string, string) {
		h.room.onMessage(ctx, &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		msgs := h.tg.messages()
		return msgs[len(msgs)-1], h.tg.markups[len(h.tg.markups)-1]
	}

	if got, _ := say("/plans"); got != "📋 No plans in proj are waiting for approval." {
		t.Errorf("no backlog: %q", got)
	}

	// Plan 3 was announced long ago; /plans posts it again anyway. Plan 2 is approved already.
	writeFiles(t, dir, map[string]string{
		".agentroom/backlog/todos.md": "# Todos\n\n<!-- next-id: 4 -->\n\n## Features\n" +
			"2. [ ] [Approved one](features/2-a.md) #feature ~small\n" +
			"3. [ ] [Return IDs](features/3-ids.md) #feature ~small #awaiting-approval\n",
		".agentroom/backlog/features/3-ids.md": "# Return IDs\n\n## Plan\n1. Add id to both responses.\n",
		".agentroom/plans-announced":           "3\n",
	})
	text, markup := say("/plans #proj")
	want := "[proj] 📋 Plan for #3 Return IDs (.agentroom/backlog/features/3-ids.md)\n1. Add id to both responses.\n\nApprove to let Noodle build it."
	if text != want {
		t.Errorf("card:\n%s\nwant\n%s", text, want)
	}
	if !strings.Contains(markup, `"callback_data":"plan-ok:proj:3"`) || !strings.Contains(markup, `"callback_data":"plan-no:proj:3"`) {
		t.Errorf("card has no Approve/Change buttons: %s", markup)
	}
	if n := strings.Count(strings.Join(h.tg.messages(), "\n"), "Plan for #2"); n != 0 {
		t.Errorf("an approved plan was posted")
	}

	h.room.onButton(ctx, h.room.bots["product"], &models.CallbackQuery{ID: "cb", From: models.User{ID: 7, Username: "me"}, Data: "plan-ok:proj:3"})
	if got, _ := say("/plans"); got != "📋 No plans in proj are waiting for approval." {
		t.Errorf("after approving: %q", got)
	}
	if h.prompts() != "" {
		t.Errorf("/plans called Claude:\n%s", h.prompts())
	}
}
