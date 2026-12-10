package main

import (
	"context"
	"strings"
)

// What the room says and hears, whatever front end shows it. A message ID is a handle the
// front end gave out: the room passes it back to reply to that message, or to ask where it
// was written. 0 means no message.

// Button is a button under a message. Data is what a tap hands back to the room:
// "run:<project>:<token>", "plan-ok:<project>:<id>", "approve:<project>:<order>" and so on.
type Button struct{ Label, Data string }

// Chat is a room people talk in. A project's room works in its project, like a Telegram topic.
// A DM (one agent) and a group (the agents invited to it) work in the project /use picked for
// them, else in the workspace. Telegram has only projects' rooms.
type Chat struct {
	Kind ChatKind
	Name string // the project, the DM's agent, or the group
}

type ChatKind uint8

const (
	ProjectChat ChatKind = iota
	DMChat
	GroupChat
)

// Key names the room in the transcript, the saved sessions and the screen: the project's name,
// "dm:<agent>" or "group:<name>". Project names hold no ":", so a project's room keeps its key.
func (c Chat) Key() string {
	switch c.Kind {
	case DMChat:
		return "dm:" + c.Name
	case GroupChat:
		return "group:" + c.Name
	}
	return c.Name
}

// parseChat is the chat a key names.
func parseChat(key string) Chat {
	kind, name, ok := strings.Cut(key, ":")
	switch {
	case ok && kind == "dm":
		return Chat{DMChat, name}
	case ok && kind == "group":
		return Chat{GroupChat, name}
	}
	return Chat{ProjectChat, key}
}

// PanelPart is one stretch of a panel answer and the buttons drawn under it.
type PanelPart struct {
	Text    string
	Buttons []Button
}

// Post is a message to show.
type Post struct {
	As       string // the agent it comes from, "" for agentroom itself (Telegram's listener bot sends it)
	Project  string // the room it belongs in (Chat.Key), "" for a workspace answer
	Text     string
	Markdown bool // Text is Markdown, shown formatted; else plain
	Buttons  [][]Button
	// Parts, when set, is the answer in stretches. A panel draws each stretch's buttons under
	// its text and not in the footer. Buttons stays filled for a front end without a panel.
	Parts []PanelPart
	// List is what a panel lists to pick from, under Text and over Buttons: an entry with Data
	// is picked as a button is tapped, one without is a heading. Only a panel's answer has one.
	List    []Button
	ReplyTo int
}

// openFile is the Data of a list entry that opens the file after it in the person's editor.
const openFile = "file:"

// Inbound is one thing a person did: typed a message, or tapped a button (Tap is set).
type Inbound struct {
	Msg   int    // this message's ID, or the ID of the message whose button was tapped
	From  string // the transcript's name for the person
	Text  string
	Files []string // saved attachment paths, already on disk
	Tap   string   // the tapped button's Data
	Quote *Quote   // the message this one replies to, if any
	Chat  Chat     // the room it was written in. For a project's room, the room works out which project.

	Answer func(text string) // a tap's short answer, shown to the tapper only ("" for none)
	Clear  func()            // remove the buttons from the tapped message
}

// Quote is a message replied to: who wrote it, and which agent that is ("" for a person).
type Quote struct{ From, Agent, Text string }

// panel is a front end that shows what a command shows (the backlog, a plan, a group's members)
// beside the rooms, as the terminal does, until the next such answer replaces it. Telegram has
// none: it posts those answers in the chat.
type panel interface {
	Show(ctx context.Context, v view) (int, error)
}

// view is a command's answer as a panel shows it: its Post under title. cmd, run in the room the
// Post replies to, shows it again as things stand. A view of that room's own (a group's members,
// its project's backlog) closes when another room opens; the workspace's stays.
type view struct {
	Post
	title, cmd string
	own        bool
}

type Frontend interface {
	// Run hands each Inbound to in until ctx ends.
	Run(ctx context.Context, in func(context.Context, Inbound))
	Post(ctx context.Context, p Post) (int, error)
	// Notice answers outside the conversation: a command that changes a setting or starts or
	// stops Noodle, or a message in a group nobody can hear. A front end may show its text outside
	// the room, its buttons left out. A notice that starts with ❌ is an error, one in words is a
	// usage line or a refusal, and one that starts with another emoji says the change is made.
	Notice(ctx context.Context, p Post)
	// File sends page as a file named name, with p as its caption and buttons.
	File(ctx context.Context, p Post, name string, page []byte) (int, error)
	// Typing shows that agent is working, near message near, until stop is called.
	Typing(ctx context.Context, agent string, near int) (stop func())
	// Place is the project the place message msg was written in is linked to ("" for none),
	// and whether that place can be linked at all (a forum topic can, the group's General can't,
	// and a terminal project's room is its project).
	Place(msg int) (project string, linkable bool)
	// Bind links the place message msg was written in to project. A front end with rooms also
	// takes "", which unlinks it.
	Bind(msg int, project string)
	// Menu puts the command keys within reach.
	Menu(ctx context.Context, replyTo int)
}
