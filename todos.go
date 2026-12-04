package main

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-telegram/bot/models"
)

// backlogStage is where an item stands, in the order /todos lists them.
type backlogStage int

const (
	stageAwaiting backlogStage = iota // plan not approved yet
	stageQueued                       // approved: Noodle may build it
	stageDone                         // built in every project
)

var stageHeadings = [...]string{"Awaiting approval", "Queued", "Done"}

// backlog is the workspace backlog every project shares.
func (r *Room) backlog() Backlog { return workspaceBacklog(r.cfg.WorkspaceRoot) }

// rel is path as the group sees it: relative to the workspace.
func (r *Room) rel(path string) string {
	if p, err := filepath.Rel(r.cfg.WorkspaceRoot, path); err == nil && !strings.HasPrefix(p, "..") {
		return p
	}
	return path
}

// formatBacklog groups items by stage, leaving out empty stages. Of project ("" for every
// project, each item then naming its projects).
func formatBacklog(project string, items []Item) string {
	where, empty := "the workspace", "📋 The workspace backlog has no items."
	if project != "" {
		where, empty = project, "📋 The "+project+" backlog has no items."
	}
	if len(items) == 0 {
		return empty
	}
	var b strings.Builder
	b.WriteString("📋 Backlog for " + where)
	for stage, heading := range stageHeadings {
		first := true
		for _, it := range items {
			if it.Stage(project) != backlogStage(stage) {
				continue
			}
			if first {
				b.WriteString("\n\n" + heading)
				first = false
			}
			b.WriteString("\n" + strconv.Itoa(it.ID) + ". " + it.Title)
			if it.Kind != "" {
				b.WriteString(" #" + it.Kind)
			}
			if project == "" {
				b.WriteString(" · " + it.ProjectNames())
			}
		}
	}
	return b.String()
}

// commandProject picks a workspace command's project: a #project tag anywhere in the message,
// else the argument, else the project of the topic it was sent in, else the active project.
// It answers the user itself when there is none.
func (r *Room) commandProject(ctx context.Context, arg, text string, replyTo int) (name, dir string, ok bool) {
	name, _, _ = strings.Cut(arg, " ")
	if mt := projectTag.FindStringSubmatch(text); mt != nil {
		name = mt[1]
	}
	if name == "" {
		name = r.projectHere(replyTo)
	}
	if name == "" {
		r.say(ctx, "No active project. Use /use <name> first.", replyTo)
		return "", "", false
	}
	dir, err := r.cfg.ProjectDir(name)
	if err != nil {
		r.say(ctx, "❌ "+err.Error(), replyTo)
		return "", "", false
	}
	return name, dir, true
}

// todosCmd answers /todos [project]: that project's items, the topic's project's inside a
// topic, else every project's.
func (r *Room) todosCmd(ctx context.Context, arg, text string, replyTo int) {
	name := ""
	if arg != "" || projectTag.MatchString(text) || r.state.TopicProject(r.threadOf(replyTo)) != "" {
		var ok bool
		if name, _, ok = r.commandProject(ctx, arg, text, replyTo); !ok {
			return
		}
	}
	items, err := r.backlog().ListFor(name)
	if err != nil {
		r.say(ctx, "❌ Couldn't read the backlog: "+err.Error(), replyTo)
		return
	}
	var buttons []models.InlineKeyboardButton
	for _, it := range items {
		id := strconv.Itoa(it.ID)
		if t, ok := tap("📄 #"+id, firstProject(it), "detail."+id); ok && it.Stage(name) != stageDone && len(buttons) < 16 {
			buttons = append(buttons, t)
		}
	}
	r.sayWith(ctx, formatBacklog(name, items), tapRows(4, buttons...), replyTo)
}

// firstProject is the project an item's messages go to: its first.
func firstProject(it Item) string {
	if len(it.Projects) == 0 {
		return "-"
	}
	return it.Projects[0].Name
}
