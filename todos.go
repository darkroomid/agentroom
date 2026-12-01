package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

// backlogStage is where an item in docs/todos.md stands, in the order /todos lists them.
type backlogStage int

const (
	stageAwaiting backlogStage = iota // open, plan not approved yet
	stageQueued                       // open and approved: Noodle may build it
	stageDone                         // checked [x]
)

var stageHeadings = [...]string{"Awaiting approval", "Queued", "Done"}

type backlogItem struct {
	ID, Title string
	Kind      string // "#feature", "#bug", or "" when the item has neither tag
	Stage     backlogStage
}

var backlogLine = regexp.MustCompile(`^([0-9]+)\. \[([ xX])\] (.*)$`)

// readBacklog parses docs/todos.md the way backlog-sync does: numbered checkbox lines,
// skipping anything inside ``` fences.
func readBacklog(dir string) ([]backlogItem, error) {
	raw, err := os.ReadFile(todosPath(dir))
	if err != nil {
		return nil, err
	}
	var items []backlogItem
	fence := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "```") {
			fence = !fence
			continue
		}
		m := backlogLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if fence || m == nil {
			continue
		}
		it := backlogItem{ID: m[1], Title: itemTitle(m[3]), Stage: stageQueued}
		switch {
		case m[2] != " ":
			it.Stage = stageDone
		case hasAwaitingTag(m[3]):
			it.Stage = stageAwaiting
		}
		for _, f := range strings.Fields(m[3]) {
			if f == "#feature" || f == "#bug" {
				it.Kind = f
				break
			}
		}
		items = append(items, it)
	}
	return items, nil
}

// formatBacklog groups items by stage, leaving out empty stages.
func formatBacklog(project string, items []backlogItem) string {
	if len(items) == 0 {
		return "📋 The " + project + " backlog has no items."
	}
	var b strings.Builder
	b.WriteString("📋 Backlog for " + project)
	for stage, heading := range stageHeadings {
		first := true
		for _, it := range items {
			if it.Stage != backlogStage(stage) {
				continue
			}
			if first {
				b.WriteString("\n\n" + heading)
				first = false
			}
			b.WriteString("\n" + it.ID + ". " + it.Title)
			if it.Kind != "" {
				b.WriteString(" " + it.Kind)
			}
		}
	}
	return b.String()
}

// todosCmd answers /todos [project]. The project is a #project tag anywhere in the message,
// else the argument, else the active project.
func (r *Room) todosCmd(ctx context.Context, arg, text string, replyTo int) {
	name, _, _ := strings.Cut(arg, " ")
	if mt := projectTag.FindStringSubmatch(text); mt != nil {
		name = mt[1]
	}
	if name == "" {
		name = r.state.ActiveProject()
	}
	if name == "" {
		r.say(ctx, "No active project. Use /use <name> first.", replyTo)
		return
	}
	dir, err := r.cfg.ProjectDir(name)
	if err != nil {
		r.say(ctx, "❌ "+err.Error(), replyTo)
		return
	}
	items, err := readBacklog(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.say(ctx, "📋 "+name+" has no docs/todos.md yet.", replyTo)
	case err != nil:
		r.say(ctx, "❌ Couldn't read "+name+"'s docs/todos.md: "+err.Error(), replyTo)
	default:
		r.say(ctx, formatBacklog(name, items), replyTo)
	}
}
