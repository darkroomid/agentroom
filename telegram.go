package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// telegram is the room in a Telegram group: one bot per agent. The listener bot (Group Privacy
// Mode OFF) reads the group; every bot receives taps on the buttons it sent.
type telegram struct {
	cfg   *Config
	state *State
	bots  map[string]*bot.Bot // agent -> its bot (used to send as that agent)
	in    func(context.Context, Inbound)

	mu               sync.Mutex
	topic            map[int]int // message ID -> the forum topic (thread ID) it is in
	forum            atomic.Bool // the group has Topics on: each project posts in its own topic
	topicMu          sync.Mutex  // one topic creation at a time, so a project never gets two
	topicFailedUntil time.Time   // creating a topic failed; don't retry before this
	topicWarned      bool        // the group was told once why topics can't be created
}

func newTelegram(cfg *Config, state *State) (*telegram, error) {
	t := &telegram{cfg: cfg, state: state, bots: map[string]*bot.Bot{}}
	for name, a := range cfg.Agents {
		isListener := name == cfg.Listener
		// Every bot polls: Telegram delivers a button tap only to the bot that SENT the
		// message, so QA's Approve buttons arrive at the QA bot. Only the listener bot
		// handles chat messages; the others handle button taps only.
		handler := func(ctx context.Context, b *bot.Bot, u *models.Update) {
			switch {
			case u.CallbackQuery != nil:
				t.onButton(ctx, b, u.CallbackQuery)
			case isListener && u.Message != nil && messageToRead(u.Message):
				t.onMessage(ctx, u.Message)
			}
		}
		b, err := bot.New(a.Token, bot.WithDefaultHandler(handler))
		if err != nil {
			return nil, fmt.Errorf("bot %s: %w", name, err)
		}
		t.bots[name] = b
	}
	return t, nil
}

// Run sets the group's "/" menu, checks for Topics, and long-polls every bot.
func (t *telegram) Run(ctx context.Context, in func(context.Context, Inbound)) {
	t.in = in
	t.registerCommands(ctx)
	t.detectForum(ctx)
	log.Printf("agentroom running for chat %d", t.cfg.ChatID)
	for name, b := range t.bots {
		if name != t.cfg.Listener {
			go b.Start(ctx)
		}
	}
	t.bots[t.cfg.Listener].Start(ctx)
}

// bot is agent's bot, else the listener's.
func (t *telegram) bot(agent string) (*bot.Bot, string) {
	if b := t.bots[agent]; b != nil {
		return b, agent
	}
	return t.bots[t.cfg.Listener], t.cfg.Listener
}

// messageToRead is a chat message the room takes. A photo or a document counts with or
// without a caption. Voice and video stay ignored.
func messageToRead(m *models.Message) bool {
	return m.Text != "" || len(m.Photo) > 0 || m.Document != nil
}

func (t *telegram) onMessage(ctx context.Context, m *models.Message) {
	if m.Chat.ID != t.cfg.ChatID || m.From == nil || m.From.IsBot || !t.cfg.Allowed(m.From.ID) {
		return
	}
	if m.IsTopicMessage {
		t.forum.Store(true)
		t.noteTopic(m.ID, m.MessageThreadID)
		t.learnTopic(m)
	}
	text := strings.TrimSpace(m.Text)
	if text == "" {
		text = strings.TrimSpace(m.Caption) // a photo or a document carries its text here
	}
	if c, ok := menuCommand(text); ok { // a key of the bottom keyboard
		text = c
	}
	// In a forum group every topic message replies to the topic's first message. That's no reply.
	reply := m.ReplyToMessage
	if m.IsTopicMessage && reply != nil && reply.ID == m.MessageThreadID {
		reply = nil
	}
	t.in(ctx, Inbound{Msg: m.ID, From: t.sender(m.From), Text: text, Files: t.takeFile(ctx, m), Quote: t.quote(reply)})
}

// telegramFile is the file on m: a document, or the largest photo (the last entry).
// The size is 0 when Telegram didn't say.
func telegramFile(m *models.Message) (id, name string, size int64, ok bool) {
	if m.Document != nil {
		name = m.Document.FileName
		if name == "" {
			name = "file"
		}
		return m.Document.FileID, name, m.Document.FileSize, true
	}
	if len(m.Photo) > 0 {
		p := m.Photo[len(m.Photo)-1]
		return p.FileID, "photo.jpg", int64(p.FileSize), true
	}
	return "", "", 0, false
}

// inboxRoom is the chat key a file is saved under: the project of the message's topic
// when that topic is linked, else the active project. The topic was noted before this.
func (t *telegram) inboxRoom(msg int) string {
	if p, _ := t.Place(msg); p != "" {
		if _, err := t.cfg.ProjectDir(p); err == nil {
			return p
		}
	}
	if p := t.state.ActiveProject(); p != "" {
		if _, err := t.cfg.ProjectDir(p); err == nil {
			return p
		}
	}
	return ""
}

// takeFile saves m's photo or document into the inbox and returns its path.
// A declared size over the cap is refused before the download. A body that crosses
// the cap is deleted. The room gets one line either way, and the path is not returned.
func (t *telegram) takeFile(ctx context.Context, m *models.Message) []string {
	id, name, size, ok := telegramFile(m)
	if !ok {
		return nil
	}
	name = safeFileName(name)
	room := t.inboxRoom(m.ID)
	if size > maxAttach {
		t.Post(ctx, Post{Project: room, Text: overSizeLine(name), ReplyTo: m.ID})
		return nil
	}
	body, err := t.downloadFile(ctx, id, size)
	if err != nil {
		if errors.Is(err, errTooBig) {
			t.Post(ctx, Post{Project: room, Text: overSizeLine(name), ReplyTo: m.ID})
		} else {
			log.Printf("attachment: %v", err)
		}
		return nil
	}
	defer body.Close()
	path, err := saveInbox(t.cfg.WorkspaceRoot, room, m.ID, name, 0, body)
	if err != nil {
		if errors.Is(err, errTooBig) {
			t.Post(ctx, Post{Project: room, Text: overSizeLine(name), ReplyTo: m.ID})
		} else {
			log.Printf("attachment: %v", err)
		}
		return nil
	}
	return []string{path}
}

// downloadFile fetches id. declared over the cap, or a size GetFile reports over the
// cap, returns errTooBig before the bytes are requested.
func (t *telegram) downloadFile(ctx context.Context, id string, declared int64) (io.ReadCloser, error) {
	if declared > maxAttach {
		return nil, errTooBig
	}
	b := t.bots[t.cfg.Listener]
	if b == nil {
		return nil, errors.New("no listener bot")
	}
	f, err := b.GetFile(ctx, &bot.GetFileParams{FileID: id})
	if err != nil {
		return nil, err
	}
	if f.FileSize > maxAttach {
		return nil, errTooBig
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.FileDownloadLink(f), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("download %s: %s", f.FilePath, resp.Status)
	}
	return resp.Body, nil
}

// quote is the message m replies to, nil for none or one with no author.
func (t *telegram) quote(m *models.Message) *Quote {
	if m == nil || m.From == nil {
		return nil
	}
	return &Quote{From: t.sender(m.From), Agent: t.agentByID(m.From.ID), Text: m.Text}
}

// onButton passes on a tap from an allowed person. receiver is the bot the tap was delivered
// to; only it may answer the tap.
func (t *telegram) onButton(ctx context.Context, receiver *bot.Bot, q *models.CallbackQuery) {
	answer := func(text string) {
		_, _ = receiver.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: text})
	}
	if !t.cfg.Allowed(q.From.ID) {
		answer("You're not allowed to do that.")
		return
	}
	in := Inbound{From: "@" + q.From.Username, Tap: q.Data, Answer: answer,
		Clear: func() { t.clearButtons(ctx, receiver, q) }}
	if q.Message.Message != nil {
		in.Msg = q.Message.Message.ID
	}
	t.in(ctx, in)
}

// clearButtons removes the buttons from the message q was tapped on, once its decision is made.
// The message itself stays. Failing only leaves stale buttons, which explain themselves.
func (t *telegram) clearButtons(ctx context.Context, receiver *bot.Bot, q *models.CallbackQuery) {
	if q.Message.Message == nil {
		return
	}
	if _, err := receiver.EditMessageReplyMarkup(ctx, &bot.EditMessageReplyMarkupParams{
		ChatID: q.Message.Message.Chat.ID, MessageID: q.Message.Message.ID}); err != nil {
		log.Printf("clear buttons on message %d: %v", q.Message.Message.ID, err)
	}
}

func (t *telegram) agentByID(id int64) string {
	for name, a := range t.cfg.Agents {
		if a.ID == id {
			return name
		}
	}
	return ""
}

// sender is how the transcript names a message's author: an agent's name for its bot,
// else @username, else the first name.
func (t *telegram) sender(u *models.User) string {
	if agent := t.agentByID(u.ID); agent != "" {
		return agent
	}
	if u.Username == "" {
		return u.FirstName
	}
	return "@" + u.Username
}

// Post sends p. A post with no project goes to the topic of the message it replies to. A
// project's post goes there too when it replies; anything else goes to the project's topic,
// and the "[project]" tag is dropped inside the project's own topic. A deleted topic is
// recreated once; a closed one sends the post to General instead.
func (t *telegram) Post(ctx context.Context, p Post) (int, error) {
	thread := t.threadOf(p.ReplyTo)
	if p.Project == "" {
		return t.sendIn(ctx, p.As, thread, outgoing{text: p.Text, markdown: p.Markdown}, p.Buttons, p.ReplyTo)
	}
	if p.ReplyTo == 0 {
		thread = t.projectTopic(ctx, p.Project)
	}
	id, err := t.sendIn(ctx, p.As, thread, t.tagged(p, thread), p.Buttons, p.ReplyTo)
	if err == nil || p.ReplyTo != 0 || thread == 0 {
		return id, err
	}
	switch msg := err.Error(); {
	case strings.Contains(msg, "message thread not found"):
		t.state.SetTopic(p.Project, 0)
		thread = t.projectTopic(ctx, p.Project)
	case strings.Contains(msg, "TOPIC_CLOSED"):
		thread = 0
	default:
		return id, err
	}
	return t.sendIn(ctx, p.As, thread, t.tagged(p, thread), p.Buttons, 0)
}

// Notice replies from the listener bot, as to any command.
func (t *telegram) Notice(ctx context.Context, p Post) { t.Post(ctx, p) }

// tagged is p's text as it goes out in thread: with "[project] " in front, except in the
// project's own topic.
func (t *telegram) tagged(p Post, thread int) outgoing {
	o := outgoing{tag: "[" + p.Project + "] ", text: p.Text, markdown: p.Markdown}
	if thread != 0 && thread == t.state.Topic(p.Project) {
		o.tag = ""
	}
	return o
}

// File sends page as a document, with p's text as its caption, where Post would send p.
func (t *telegram) File(ctx context.Context, p Post, name string, page []byte) (int, error) {
	thread := t.threadOf(p.ReplyTo)
	if p.ReplyTo == 0 {
		thread = t.projectTopic(ctx, p.Project)
	}
	caption := t.tagged(p, thread).pieces()[0]
	params := &bot.SendDocumentParams{ChatID: t.cfg.ChatID, MessageThreadID: thread,
		Document: &models.InputFileUpload{Filename: name, Data: bytes.NewReader(page)}, Caption: caption.text}
	if caption.html {
		params.ParseMode = models.ParseModeHTML
	}
	if len(p.Buttons) > 0 {
		params.ReplyMarkup = inlineKeyboard(p.Buttons)
	}
	if p.ReplyTo != 0 {
		params.ReplyParameters = &models.ReplyParameters{MessageID: p.ReplyTo, AllowSendingWithoutReply: true}
	}
	b, _ := t.bot(p.As)
	msg, err := b.SendDocument(ctx, params)
	if err != nil {
		return 0, err
	}
	if thread != 0 {
		t.noteTopic(msg.ID, thread)
	}
	return msg.ID, nil
}

// outgoing is a message to send: plain text, or Markdown that goes out as Telegram HTML.
type outgoing struct {
	tag      string // plain text before the first piece, such as "[project] "
	text     string
	markdown bool
}

// piece is one Telegram message of an outgoing one. A piece in HTML keeps its plain text, which
// is sent instead if Telegram can't parse the HTML.
type piece struct {
	text, plain string
	html        bool
}

func (o outgoing) pieces() []piece {
	if !o.markdown {
		var out []piece
		for _, c := range split(o.tag+o.text, 3900) {
			out = append(out, piece{text: c, plain: c})
		}
		return out
	}
	var out []piece
	for i, md := range splitMarkdown(o.text, 3500) { // HTML only grows what Telegram counts by a little
		tag := ""
		if i == 0 {
			tag = o.tag
		}
		h := toTelegramHTML(md)
		out = append(out, piece{text: esc(tag) + h, plain: tag + md, html: h != ""})
		if h == "" {
			out[len(out)-1].text = tag + md
		}
	}
	return out
}

// sendIn sends o into forum topic topic (0 for General). It splits long text (Telegram's limit
// is 4096 chars) and attaches buttons to the last chunk. It stops at the first chunk Telegram
// rejects and returns that error. On success it returns the first chunk's message ID, which is
// what a reply to this post points at.
func (t *telegram) sendIn(ctx context.Context, agent string, topic int, o outgoing, buttons [][]Button, replyTo int) (int, error) {
	b, agent := t.bot(agent)
	chunks := o.pieces()
	first := 0
	for i, c := range chunks {
		p := &bot.SendMessageParams{ChatID: t.cfg.ChatID, Text: c.text, MessageThreadID: topic}
		if c.html {
			p.ParseMode = models.ParseModeHTML
		}
		if i == 0 && replyTo != 0 {
			p.ReplyParameters = &models.ReplyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
		}
		if i == len(chunks)-1 && len(buttons) > 0 {
			p.ReplyMarkup = inlineKeyboard(buttons)
		}
		msg, err := b.SendMessage(ctx, p)
		if err != nil && c.html && strings.Contains(err.Error(), "can't parse entities") {
			log.Printf("send as %s: Telegram refused the HTML (%v); sending it as plain text", agent, err)
			p.Text, p.ParseMode = c.plain, ""
			msg, err = b.SendMessage(ctx, p)
		}
		if err != nil {
			log.Printf("send as %s: %v", agent, err)
			return 0, err
		}
		if i == 0 {
			first = msg.ID
		}
		if topic != 0 {
			t.noteTopic(msg.ID, topic)
		}
	}
	return first, nil
}

// inlineKeyboard is buttons as Telegram takes them.
func inlineKeyboard(kb [][]Button) *models.InlineKeyboardMarkup {
	rows := make([][]models.InlineKeyboardButton, len(kb))
	for i, row := range kb {
		for _, b := range row {
			rows[i] = append(rows[i], models.InlineKeyboardButton{Text: b.Label, CallbackData: b.Data})
		}
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (t *telegram) Typing(ctx context.Context, agent string, near int) func() {
	b, _ := t.bot(agent)
	thread := t.threadOf(near)
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			_, _ = b.SendChatAction(ctx, &bot.SendChatActionParams{
				ChatID: t.cfg.ChatID, MessageThreadID: thread, Action: models.ChatActionTyping})
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return cancel
}

// Place is the project whose topic msg is in. Only a message in a topic can be linked.
func (t *telegram) Place(msg int) (string, bool) {
	thread := t.threadOf(msg)
	return t.state.TopicProject(thread), thread != 0
}

func (t *telegram) Bind(msg int, project string) { t.state.SetTopic(project, t.threadOf(msg)) }

// Menu answers /menu: it puts the command keys at the bottom of the chat, where they stay.
func (t *telegram) Menu(ctx context.Context, replyTo int) {
	var kb [][]models.KeyboardButton
	for _, row := range menuKeys {
		var keys []models.KeyboardButton
		for _, k := range row {
			keys = append(keys, models.KeyboardButton{Text: k[0]})
		}
		kb = append(kb, keys)
	}
	p := &bot.SendMessageParams{ChatID: t.cfg.ChatID, MessageThreadID: t.threadOf(replyTo),
		Text: "⌨️ Commands are buttons at the bottom of the chat now. Answers come with buttons for " +
			"what you'd type next. Hide the keys with the keyboard icon in the message box; /menu brings them back.",
		ReplyMarkup: &models.ReplyKeyboardMarkup{Keyboard: kb, IsPersistent: true, ResizeKeyboard: true}}
	if replyTo != 0 {
		p.ReplyParameters = &models.ReplyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
	}
	if _, err := t.bots[t.cfg.Listener].SendMessage(ctx, p); err != nil {
		log.Printf("send the menu: %v", err)
	}
}

// noteTopic remembers which forum topic a message is in, so a reply to it can go there.
// Past 5000 messages it forgets them all and starts over.
func (t *telegram) noteTopic(msg, topic int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.topic == nil || len(t.topic) >= 5000 {
		t.topic = map[int]int{}
	}
	t.topic[msg] = topic
}

// threadOf is the forum topic message msg is in, 0 for General or an unknown message.
func (t *telegram) threadOf(msg int) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.topic[msg]
}

func split(s string, n int) []string {
	var out []string
	for len(s) > n {
		cut := strings.LastIndex(s[:n], "\n")
		if cut < n/2 {
			cut = n
			for cut > 0 && !utf8.RuneStart(s[cut]) { // never cut inside a character
				cut--
			}
		}
		out = append(out, s[:cut])
		s = strings.TrimLeft(s[cut:], "\n")
	}
	return append(out, s)
}
