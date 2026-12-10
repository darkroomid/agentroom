package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// backlogStage is where an item stands, in the order /todos lists them.
type backlogStage int

const (
	stageAwaiting  backlogStage = iota // plan not approved yet
	stageQueued                        // approved: Noodle may build it
	stageDone                          // built in every project
	stageCancelled                     // dropped before it was built: Noodle never builds it
)

var stageHeadings = [...]string{"Awaiting approval", "Queued", "Done", "Cancelled"}

// open reports whether the item still waits for something: approval or its build.
func (s backlogStage) open() bool { return s == stageAwaiting || s == stageQueued }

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
// project, each item then naming its projects). A build that must be on a branch names it, and
// says it waits while its project has another checked out (on gives a project's branch).
func formatBacklog(project string, items []Item, on func(project string) string) string {
	where, empty := "the workspace", "📋 The workspace backlog has no items."
	if project != "" {
		where, empty = project, "📋 The "+project+" backlog has no items."
	}
	if len(items) == 0 {
		return empty + "\nAsk Product for a feature or a fix: it files the item here, with its plan."
	}
	var b strings.Builder
	b.WriteString("📋 Backlog for " + where)
	for _, e := range backlogList(project, items, on) {
		if e.Data == "" {
			b.WriteString("\n")
		}
		b.WriteString("\n" + e.Label)
	}
	return b.String()
}

// backlogList is the backlog as a panel lists it: each stage's heading, then its items, each
// opening its plan and documents. formatBacklog writes the same lines.
func backlogList(project string, items []Item, on func(project string) string) []Button {
	var list []Button
	for stage, heading := range stageHeadings {
		first := true
		for _, it := range items {
			if it.Stage(project) != backlogStage(stage) {
				continue
			}
			if first {
				list = append(list, Button{Label: heading})
				first = false
			}
			var b strings.Builder
			b.WriteString(strconv.Itoa(it.ID) + ". " + it.Title)
			if it.Kind != "" {
				b.WriteString(" #" + it.Kind)
			}
			if project == "" {
				b.WriteString(" · " + it.ProjectNames())
			}
			for _, p := range it.Projects {
				switch {
				case p.Branch == "" || p.Done || project != "" && p.Name != project:
				case p.waits(on(p.Name)):
					fmt.Fprintf(&b, " · ⏸ waits for %s (%s is on %s)", p.Branch, p.Name, cmp(on(p.Name), "no branch"))
				default:
					b.WriteString(" · " + p.Branch)
				}
			}
			e, _ := tap(b.String(), firstProject(it), "plan."+strconv.Itoa(it.ID)) // a panel has no data limit
			list = append(list, e)
		}
	}
	return list
}

// commandProject picks a workspace command's project: a #project tag anywhere in the message,
// else the argument, else the project where it was sent (see projectHere).
// It answers the user itself when there is none.
func (r *Room) commandProject(ctx context.Context, ans answer, arg, text string, replyTo int) (name, dir string, ok bool) {
	name, _, _ = strings.Cut(arg, " ")
	if mt := projectTag.FindStringSubmatch(text); mt != nil {
		name = mt[1]
	}
	if name == "" {
		name = r.projectHere(replyTo)
	}
	if name == "" {
		ans.say(ctx, r.noProject(), replyTo)
		return "", "", false
	}
	dir, err := r.cfg.ProjectDir(name)
	if err != nil {
		ans.say(ctx, "❌ "+err.Error(), replyTo)
		return "", "", false
	}
	return name, dir, true
}

// todosCmd answers /todos [project]: that project's items, the topic's project's inside a
// topic, else every project's. A project's backlog is the room's own; the workspace's isn't.
func (r *Room) todosCmd(ctx context.Context, ans answer, arg, text string, replyTo int) {
	name := ""
	if linked, _ := r.ui.Place(replyTo); arg != "" || projectTag.MatchString(text) || linked != "" {
		var ok bool
		if name, _, ok = r.commandProject(ctx, ans, arg, text, replyTo); !ok {
			return
		}
	}
	items, err := r.backlog().ListFor(name)
	if err != nil {
		ans.say(ctx, "❌ Couldn't read the backlog: "+err.Error(), replyTo)
		return
	}
	on := checkedOut(r.cfg.WorkspaceRoot)
	ans = ans.about("todos · "+cmp(name, "workspace"), name != "")
	if ans.kind == inPanel && len(items) > 0 { // the items to pick from, in place of their lines
		head, _, _ := strings.Cut(formatBacklog(name, items, on), "\n")
		ans.post(ctx, Post{Text: head, List: backlogList(name, items, on), ReplyTo: replyTo})
		return
	}
	var buttons []Button
	for _, it := range items {
		id := strconv.Itoa(it.ID)
		if t, ok := tap("📄 #"+id, firstProject(it), "detail."+id); ok && it.Stage(name).open() && len(buttons) < 16 {
			buttons = append(buttons, t)
		}
	}
	ans.sayWith(ctx, formatBacklog(name, items, on), tapRows(4, buttons...), replyTo)
}

// firstProject is the project an item's messages go to: its first.
func firstProject(it Item) string {
	if len(it.Projects) == 0 {
		return "-"
	}
	return it.Projects[0].Name
}
