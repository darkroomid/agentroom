package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-telegram/bot/models"
)

// A project's backlog is two todos files in one format. Items not built yet live in the
// pending file, which git ignores, so Product's edits and plan approvals never dirty the main
// checkout. When an item is built, its ticked line and its feature doc move into docs/ inside
// the item's own commit (adapters/backlog-bundle).
func pendingTodosPath(dir string) string {
	return filepath.Join(dir, ".agentroom", "backlog", "todos.md")
}

func builtTodosPath(dir string) string {
	return filepath.Join(dir, "docs", "todos.md")
}

// backlogStage is where an item stands, in the order /todos lists them.
type backlogStage int

const (
	stageAwaiting backlogStage = iota // pending, plan not approved yet
	stageQueued                       // pending and approved: Noodle may build it
	stageDone                         // built: checked [x] in docs/todos.md
)

var stageHeadings = [...]string{"Awaiting approval", "Queued", "Done"}

type backlogItem struct {
	ID, Title string
	Kind      string // "#feature", "#bug", or "" when the item has neither tag
	Stage     backlogStage
}

// todoLine is one item of a todos file: "12. [ ] <Text>".
type todoLine struct {
	ID, Text string
	Done     bool
}

var backlogLine = regexp.MustCompile(`^([0-9]+)\. \[([ xX])\] (.*)$`)

// readTodos parses a todos file the way backlog-sync does: numbered checkbox lines,
// skipping anything inside ``` fences.
func readTodos(path string) ([]todoLine, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var lines []todoLine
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
		lines = append(lines, todoLine{ID: m[1], Text: m[3], Done: m[2] != " "})
	}
	return lines, nil
}

// readBacklog lists the items backlog-sync shows Noodle: open ones from the pending file and
// done ones from docs/todos.md. An item in both (merged, not yet removed from the pending
// file) is done. It returns an fs.ErrNotExist error when neither file exists.
func readBacklog(dir string) ([]backlogItem, error) {
	built, errBuilt := readTodos(builtTodosPath(dir))
	pending, errPending := readTodos(pendingTodosPath(dir))
	for _, err := range []error{errBuilt, errPending} {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	if errBuilt != nil && errPending != nil {
		return nil, errPending
	}
	var items, done []backlogItem
	isDone := map[string]bool{}
	for _, l := range built {
		if l.Done {
			isDone[l.ID] = true
			done = append(done, newBacklogItem(l, stageDone))
		}
	}
	for _, l := range pending {
		switch {
		case l.Done || isDone[l.ID]:
		case hasAwaitingTag(l.Text):
			items = append(items, newBacklogItem(l, stageAwaiting))
		default:
			items = append(items, newBacklogItem(l, stageQueued))
		}
	}
	return append(items, done...), nil
}

func newBacklogItem(l todoLine, stage backlogStage) backlogItem {
	it := backlogItem{ID: l.ID, Title: itemTitle(l.Text), Stage: stage}
	for _, f := range strings.Fields(l.Text) {
		if f == "#feature" || f == "#bug" {
			it.Kind = f
			break
		}
	}
	return it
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

// todosCmd answers /todos [project].
func (r *Room) todosCmd(ctx context.Context, arg, text string, replyTo int) {
	name, dir, ok := r.commandProject(ctx, arg, text, replyTo)
	if !ok {
		return
	}
	items, err := readBacklog(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.say(ctx, "📋 "+name+" has no backlog yet.", replyTo)
	case err != nil:
		r.say(ctx, "❌ Couldn't read "+name+"'s backlog: "+err.Error(), replyTo)
	default:
		var buttons []models.InlineKeyboardButton
		for _, it := range items {
			if t, ok := tap("📄 #"+it.ID, name, "detail."+it.ID); ok && it.Stage != stageDone && len(buttons) < 16 {
				buttons = append(buttons, t)
			}
		}
		r.sayWith(ctx, formatBacklog(name, items), tapRows(4, buttons...), replyTo)
	}
}
