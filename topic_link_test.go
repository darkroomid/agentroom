package main

import (
	"context"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestAHandMadeTopicIsLinkedByNameOrByUse(t *testing.T) {
	h := forumHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive("proj")
	ask := func(id, thread int, topicName, text string) string {
		t.Helper()
		before := len(h.tg.messages())
		m := &models.Message{ID: id, Chat: models.Chat{ID: 1}, From: &models.User{ID: 7, Username: "me"}, Text: text}
		if thread != 0 {
			m.MessageThreadID, m.IsTopicMessage = thread, true
			m.ReplyToMessage = &models.Message{ID: thread, ForumTopicCreated: &models.ForumTopicCreated{Name: topicName}}
		}
		h.room.onMessage(context.Background(), m)
		got := h.tg.messages()[before:]
		if len(got) != 1 {
			t.Fatalf("%s: sent %q", text, got)
		}
		return got[0]
	}

	// Named after a project, however it is written: linked on its first message.
	if got := ask(1, 70, "OTHER", "/where"); got != "📂 This topic is other. Active project elsewhere: proj" {
		t.Errorf("/where in a topic named OTHER: %q", got)
	}
	if got := h.room.state.Topic("other"); got != 70 {
		t.Errorf("topic OTHER linked to thread %d, want 70", got)
	}

	// A name that matches no project: /where says so, and /use there links it.
	if got := ask(2, 71, "prj", "/where"); got != "📂 This topic isn't linked to a project, so the active project applies: proj\n/use <project> here links it." {
		t.Errorf("/where in an unlinked topic: %q", got)
	}
	if got := ask(3, 71, "prj", "/use proj"); got != "📌 This topic is now proj. Its posts come here, and messages here are about it." {
		t.Errorf("/use in a topic: %q", got)
	}
	if got := ask(4, 71, "prj", "/where"); got != "📂 This topic is proj." {
		t.Errorf("/where after /use: %q", got)
	}
	h.room.Post(context.Background(), "product", "proj", "card", nil, 0)
	if n := len(h.tg.threads); h.tg.threads[n-1] != 71 || len(h.tg.topics) != 0 {
		t.Errorf("proj's post went to thread %d (created %v), want the linked topic 71", h.tg.threads[n-1], h.tg.topics)
	}

	// Linking a topic to another project takes it from the first.
	ask(5, 71, "prj", "/use other")
	if a, b := h.room.state.Topic("proj"), h.room.state.Topic("other"); a != 0 || b != 71 {
		t.Errorf("after /use other in topic 71: proj=%d other=%d, want 0 and 71", a, b)
	}

	// Outside a topic, /use still switches the active project.
	ask(6, 0, "", "/use other")
	if got := h.room.state.ActiveProject(); got != "other" {
		t.Errorf("/use in General left the active project at %s", got)
	}
}
