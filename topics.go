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
func (r *Room) detectForum(ctx context.Context) {
	info, err := r.bots[r.cfg.Listener].GetChat(ctx, &bot.GetChatParams{ChatID: r.cfg.ChatID})
	if err != nil {
		log.Printf("topics: can't read the group: %v", err)
		return
	}
	if info.IsForum {
		r.forum.Store(true)
	}
}

// topicRetry is how long agentroom waits before trying again to create a topic it couldn't.
const topicRetry = 10 * time.Minute

// projectTopic is project's topic, created on first use. It is 0 (General) when the group has
// no Topics, or the topic can't be created; then agentroom says why once and retries later.
func (r *Room) projectTopic(ctx context.Context, project string) int {
	if !r.forum.Load() {
		return 0
	}
	r.topicMu.Lock()
	defer r.topicMu.Unlock()
	if t := r.state.Topic(project); t != 0 {
		return t
	}
	if time.Now().Before(r.topicFailedUntil) {
		return 0
	}
	t, err := r.bots[r.cfg.Listener].CreateForumTopic(ctx, &bot.CreateForumTopicParams{ChatID: r.cfg.ChatID, Name: project})
	if err != nil {
		log.Printf("topics: create %s: %v", project, err)
		r.topicFailedUntil = time.Now().Add(topicRetry)
		if !r.topicWarned {
			r.topicWarned = true
			r.say(ctx, "⚠️ Couldn't create a topic for "+project+": "+tail(err.Error(), 200)+
				"\nGive the "+r.cfg.Listener+" bot the admin right \"Manage topics\". Until then project posts go to General.", 0)
		}
		return 0
	}
	r.state.SetTopic(project, t.MessageThreadID)
	return t.MessageThreadID
}

// learnTopic links a topic someone made by hand to the project it is named after. Telegram
// sends every message in a topic as a reply to the message that created it, which carries
// the topic's name. A topic already linked, or named after no project, is left alone.
func (r *Room) learnTopic(m *models.Message) {
	created := m.ReplyToMessage
	if r.state.TopicProject(m.MessageThreadID) != "" || created == nil ||
		created.ID != m.MessageThreadID || created.ForumTopicCreated == nil {
		return
	}
	if p := r.projectNamed(created.ForumTopicCreated.Name); p != "" {
		r.state.SetTopic(p, m.MessageThreadID)
	}
}

// projectNamed is the project a topic name means, ignoring case, spaces, dashes and
// underscores ("Document Generator Service" is Document-Generator-Service), "" if none.
func (r *Room) projectNamed(name string) string {
	norm := func(s string) string {
		return strings.Map(func(c rune) rune {
			if c == ' ' || c == '-' || c == '_' {
				return -1
			}
			return unicode.ToLower(c)
		}, s)
	}
	for _, p := range r.cfg.Projects() {
		if norm(p) == norm(name) {
			return p
		}
	}
	return ""
}

// projectHere is the project a message is about by where it was written: the project whose
// topic it is in, else the active project.
func (r *Room) projectHere(msg int) string {
	if p := r.state.TopicProject(r.threadOf(msg)); p != "" {
		if _, err := r.cfg.ProjectDir(p); err == nil {
			return p
		}
	}
	return r.state.ActiveProject()
}

// postIn sends a project's post: a reply in the topic of the message it answers, anything
// else in the project's topic. The "[project]" tag is dropped inside the project's own topic.
// A deleted topic is recreated once; a closed one sends the post to General instead.
func (r *Room) postIn(ctx context.Context, agent, project, text string, buttons [][]models.InlineKeyboardButton, replyTo int) (int, error) {
	thread := r.threadOf(replyTo)
	if replyTo == 0 {
		thread = r.projectTopic(ctx, project)
	}
	tagged := func(thread int) outgoing {
		o := outgoing{tag: "[" + project + "] ", text: text, markdown: true}
		if thread != 0 && thread == r.state.Topic(project) {
			o.tag = ""
		}
		return o
	}
	id, err := r.sendIn(ctx, agent, thread, tagged(thread), buttons, replyTo)
	if err == nil || replyTo != 0 || thread == 0 {
		return id, err
	}
	switch msg := err.Error(); {
	case strings.Contains(msg, "message thread not found"):
		r.state.SetTopic(project, 0)
		thread = r.projectTopic(ctx, project)
	case strings.Contains(msg, "TOPIC_CLOSED"):
		thread = 0
	default:
		return id, err
	}
	return r.sendIn(ctx, agent, thread, tagged(thread), buttons, 0)
}

// threadOf is the forum topic message msg is in, 0 for General or an unknown message.
func (r *Room) threadOf(msg int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.topic[msg]
}
