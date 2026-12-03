package main

import (
	"context"
	"slices"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestDecidedPlanCardLosesItsButtons(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	dir, _ := h.room.cfg.ProjectDir(h.project)
	writeFiles(t, dir, map[string]string{".agentroom/backlog/todos.md": "# Todos\n\n## Features\n" +
		"3. [ ] [Return IDs](features/3-ids.md) #feature #awaiting-approval\n"})
	tap := func(id, data string, msg int) {
		h.room.onButton(context.Background(), h.room.bots["product"],
			&models.CallbackQuery{ID: id, From: models.User{ID: 7, Username: "me"}, Data: data,
				Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: msg, Chat: models.Chat{ID: 1}}}})
	}

	tap("cb1", "plan-ok:proj:3", 61) // approves it
	tap("cb2", "plan-ok:proj:3", 62) // an older card of the same plan: no longer waiting
	tap("cb3", "plan-no:proj:3", 63) // Change: the revised plan gets a card of its own
	if want := []string{"61", "62", "63"}; !slices.Equal(h.tg.cleared, want) {
		t.Errorf("cards cleared = %v, want %v", h.tg.cleared, want)
	}
}

func TestOutboxPostsTextOnlyEvenWhenAskedForButtons(t *testing.T) {
	h := newHarness(t)
	writeOutbox(t, h, "1-qa.json", `{"agent":"product","text":"PASS · Return IDs (order 3)",`+
		`"buttons":[{"text":"✅ Approve","data":"approve:3"},{"text":"❌ Reject","data":"reject:3"}]}`)
	h.room.flushOutbox(context.Background(), h.project)
	msgs := h.tg.messages()
	if len(msgs) != 1 || msgs[0] != "[proj] PASS · Return IDs (order 3)" {
		t.Fatalf("posted %q", msgs)
	}
	if h.tg.markups[0] != "" {
		t.Errorf("an agent's post got buttons: %s", h.tg.markups[0])
	}
}
