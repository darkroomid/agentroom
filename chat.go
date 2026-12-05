package main

import "context"

// What the room says and hears, whatever front end shows it. A message ID is a handle the
// front end gave out: the room passes it back to reply to that message, or to ask where it
// was written. 0 means no message.

// Button is a button under a message. Data is what a tap hands back to the room:
// "run:<project>:<token>", "plan-ok:<project>:<id>", "approve:<project>:<order>" and so on.
type Button struct{ Label, Data string }

// Post is a message to show.
type Post struct {
	As       string // the agent it comes from; the front end falls back to the listener
	Project  string // the project it is about, "" for a workspace answer
	Text     string
	Markdown bool // Text is Markdown, shown formatted; else plain
	Buttons  [][]Button
	ReplyTo  int
}

// Inbound is one thing a person did: typed a message, or tapped a button (Tap is set).
type Inbound struct {
	Msg   int    // this message's ID, or the ID of the message whose button was tapped
	From  string // the transcript's name for the person
	Text  string
	Tap   string // the tapped button's Data
	Quote *Quote // the message this one replies to, if any

	Answer func(text string) // a tap's short answer, shown to the tapper only ("" for none)
	Clear  func()            // remove the buttons from the tapped message
}

// Quote is a message replied to: who wrote it, and which agent that is ("" for a person).
type Quote struct{ From, Agent, Text string }

type Frontend interface {
	// Run hands each Inbound to in until ctx ends.
	Run(ctx context.Context, in func(context.Context, Inbound))
	Post(ctx context.Context, p Post) (int, error)
	// File sends page as a file named name, with p as its caption and buttons.
	File(ctx context.Context, p Post, name string, page []byte) (int, error)
	// Typing shows that agent is working, near message near, until stop is called.
	Typing(ctx context.Context, agent string, near int) (stop func())
	// Place is the project the place message msg was written in is linked to ("" for none),
	// and whether that place can be linked at all (a forum topic can, the group's General can't).
	Place(msg int) (project string, linkable bool)
	// Bind links the place message msg was written in to project.
	Bind(msg int, project string)
	// Menu puts the command keys within reach.
	Menu(ctx context.Context, replyTo int)
}
