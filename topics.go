package main

import (
	"context"
	"log"
	"strings"
	"time"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// In a group with Topics on, each project gets a forum topic of its own, created the first
// time agentroom posts for it. Posts that answer nothing (outbox, plan and review cards,
// Noodle's results) go there; a reply stays in the topic of the message it answers. A message
// written in a project's topic is about that project.

// Topic is project's forum topic, 0 if it has none yet.
func (s *State) Topic(project string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Topics[project]
}

// SetTopic records project's topic; 0 forgets it. A topic belongs to one project, so any
// other project linked to it loses it.
func (s *State) SetTopic(project string, thread int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p, t := range s.Topics {
		if t == thread {
			delete(s.Topics, p)
		}
	}
	delete(s.Topics, project)
	if thread != 0 {
		s.Topics[project] = thread
	}
	s.save()
}

// TopicProject is the project whose topic thread is, "" if none.
func (s *State) TopicProject(thread int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p, t := range s.Topics {
		if t == thread && thread != 0 {
			return p
		}
	}
	return ""
}

// detectForum asks Telegram whether the group has Topics on. Topic messages arriving later
// also turn it on, so a failed check only delays it.
func (t *telegram) detectForum(ctx context.Context) {
	info, err := t.bots[t.cfg.Listener].GetChat(ctx, &bot.GetChatParams{ChatID: t.cfg.ChatID})
	if err != nil {
		log.Printf("topics: can't read the group: %v", err)
		return
	}
	if info.IsForum {
		t.forum.Store(true)
	}
}

// topicRetry is how long agentroom waits before trying again to create a topic it couldn't.
const topicRetry = 10 * time.Minute

// projectTopic is project's topic, created on first use. It is 0 (General) when the group has
// no Topics, or the topic can't be created; then agentroom says why once and retries later.
func (t *telegram) projectTopic(ctx context.Context, project string) int {
	if !t.forum.Load() {
		return 0
	}
	t.topicMu.Lock()
	defer t.topicMu.Unlock()
	if t := t.state.Topic(project); t != 0 {
		return t
	}
	if time.Now().Before(t.topicFailedUntil) {
		return 0
	}
	topic, err := t.bots[t.cfg.Listener].CreateForumTopic(ctx, &bot.CreateForumTopicParams{ChatID: t.cfg.ChatID, Name: project})
	if err != nil {
		log.Printf("topics: create %s: %v", project, err)
		t.topicFailedUntil = time.Now().Add(topicRetry)
		if !t.topicWarned {
			t.topicWarned = true
			_, _ = t.sendIn(ctx, t.cfg.Listener, 0, outgoing{text: "⚠️ Couldn't create a topic for " + project + ": " + tail(err.Error(), 200) +
				"\nGive the " + t.cfg.Listener + " bot the admin right \"Manage topics\". Until then project posts go to General."}, nil, 0)
		}
		return 0
	}
	t.state.SetTopic(project, topic.MessageThreadID)
	return topic.MessageThreadID
}

// learnTopic links a topic someone made by hand to the project it is named after. Telegram
// sends every message in a topic as a reply to the message that created it, which carries
// the topic's name. A topic already linked, or named after no project, is left alone.
func (t *telegram) learnTopic(m *models.Message) {
	created := m.ReplyToMessage
	if t.state.TopicProject(m.MessageThreadID) != "" || created == nil ||
		created.ID != m.MessageThreadID || created.ForumTopicCreated == nil {
		return
	}
	if p := t.projectNamed(created.ForumTopicCreated.Name); p != "" {
		t.state.SetTopic(p, m.MessageThreadID)
	}
}

// projectNamed is the project a topic name means, ignoring case, spaces, dashes and
// underscores ("Document Generator Service" is Document-Generator-Service), "" if none.
func (t *telegram) projectNamed(name string) string {
	norm := func(s string) string {
		return strings.Map(func(c rune) rune {
			if c == ' ' || c == '-' || c == '_' {
				return -1
			}
			return unicode.ToLower(c)
		}, s)
	}
	for _, p := range t.cfg.Projects() {
		if norm(p) == norm(name) {
			return p
		}
	}
	return ""
}
