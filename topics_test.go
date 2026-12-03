package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// forumHarness is a harness whose group has Topics on, with a second project "other".
func forumHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.tg.forum = true
	if err := os.Mkdir(filepath.Join(h.room.cfg.WorkspaceRoot, "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.room.detectForum(context.Background())
	return h
}

func TestWithoutTopicsEverythingStaysInGeneral(t *testing.T) {
	h := newHarness(t)
	h.room.detectForum(context.Background())
	h.room.Post(context.Background(), "product", "proj", "hello", nil, 0)
	if got := h.tg.messages(); len(got) != 1 || got[0] != "[proj] hello" || h.tg.threads[0] != 0 {
		t.Errorf("posted %q in threads %v, want [proj] hello in General", got, h.tg.threads)
	}
	if len(h.tg.topics) != 0 {
		t.Errorf("created topics %v in a group without Topics", h.tg.topics)
	}
}

func TestEachProjectPostsInItsOwnTopic(t *testing.T) {
	h := forumHarness(t)
	ctx := context.Background()
	h.room.Post(ctx, "product", "proj", "plan card", nil, 0)
	h.room.Post(ctx, "product", "proj", "QA report", nil, 0)
	h.room.Post(ctx, "product", "other", "other's card", nil, 0)
	h.room.Post(ctx, "product", "proj", "answer in General", nil, 77) // a reply to a General message

	if want := []string{"proj", "other"}; !slices.Equal(h.tg.topics, want) {
		t.Errorf("created topics %v, want %v (one per project, once)", h.tg.topics, want)
	}
	wantSent := []string{"plan card", "QA report", "other's card", "[proj] answer in General"}
	if got := h.tg.messages(); !slices.Equal(got, wantSent) {
		t.Errorf("sent %q, want %q (no [project] tag inside the project's own topic)", got, wantSent)
	}
	if want := []int{901, 901, 902, 0}; !slices.Equal(h.tg.threads, want) {
		t.Errorf("threads %v, want %v", h.tg.threads, want)
	}
	if got := LoadState(filepath.Join(h.bin, "state.json")).Topic("proj"); got != 901 {
		t.Errorf("topic for proj after a restart = %d, want 901", got)
	}
}

func TestAMessageInAProjectsTopicIsAboutThatProject(t *testing.T) {
	h := forumHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive("other")
	h.room.state.SetTopic("proj", 901)
	say := func(id int, text string) {
		h.room.onMessage(context.Background(), &models.Message{ID: id, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text, MessageThreadID: 901, IsTopicMessage: true,
			ReplyToMessage: &models.Message{ID: 901}})
	}

	say(1, "/where")
	if got := h.tg.messages(); len(got) != 1 || got[0] != "📂 This topic is proj. Active project elsewhere: other" {
		t.Errorf("/where in proj's topic: %q", got)
	}
	say(2, "/todos")
	if got := h.tg.messages(); len(got) != 2 || !strings.Contains(got[1], "proj") || strings.Contains(got[1], "other") {
		t.Errorf("/todos in proj's topic answered for: %q", got[1:])
	}

	say(3, "@pm_bot what's left?")
	waitFor(t, "the answer", func() bool { return len(h.tg.messages()) == 3 })
	if turns := h.turns(); len(turns) != 1 || !strings.HasPrefix(turns[0], "Project: proj\n") {
		t.Errorf("the agent ran for the wrong project:\n%s", turns)
	}
	if got, thread := h.tg.messages()[2], h.tg.threads[2]; got != "on it" || thread != 901 {
		t.Errorf("answer %q in thread %d, want \"on it\" in proj's topic 901", got, thread)
	}

	// An explicit #tag still wins over the topic.
	say(4, "note for #other: ship it")
	if log := h.room.state.Log; log[len(log)-1].Project != "other" {
		t.Errorf("#other in proj's topic was filed under %s", log[len(log)-1].Project)
	}
}

func TestATopicThatCantBeCreatedFallsBackToGeneral(t *testing.T) {
	h := forumHarness(t)
	h.tg.noTopics = true
	ctx := context.Background()
	h.room.Post(ctx, "product", "proj", "card 1", nil, 0)
	h.room.Post(ctx, "product", "proj", "card 2", nil, 0)

	got := h.tg.messages()
	if len(got) != 3 || !strings.Contains(got[0], `"Manage topics"`) || got[1] != "[proj] card 1" || got[2] != "[proj] card 2" {
		t.Errorf("sent %q, want one warning then both cards in General", got)
	}
	if !slices.Equal(h.tg.threads, []int{0, 0, 0}) {
		t.Errorf("threads %v, want all General", h.tg.threads)
	}
}

func TestADeletedTopicIsRecreatedAndAClosedOneFallsBackToGeneral(t *testing.T) {
	h := forumHarness(t)
	ctx := context.Background()
	h.room.state.SetTopic("proj", 555)
	h.tg.gone = map[int]string{555: "message thread not found"}
	if _, err := h.room.Post(ctx, "product", "proj", "after delete", nil, 0); err != nil {
		t.Fatal(err)
	}
	if got := h.room.state.Topic("proj"); got != 901 || !slices.Equal(h.tg.topics, []string{"proj"}) {
		t.Errorf("topic now %d (created %v), want a new topic 901", got, h.tg.topics)
	}
	if got := h.tg.messages(); len(got) != 1 || got[0] != "after delete" || h.tg.threads[0] != 901 {
		t.Errorf("sent %q in %v, want it in the new topic", got, h.tg.threads)
	}

	h.tg.gone[901] = "TOPIC_CLOSED"
	if _, err := h.room.Post(ctx, "product", "proj", "after close", nil, 0); err != nil {
		t.Fatal(err)
	}
	if got := h.tg.messages(); got[1] != "[proj] after close" || h.tg.threads[1] != 0 {
		t.Errorf("sent %q in %v, want it in General", got[1], h.tg.threads)
	}
	if got := h.room.state.Topic("proj"); got != 901 {
		t.Errorf("a closed topic was forgotten: %d", got)
	}
}
