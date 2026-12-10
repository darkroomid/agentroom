package main

import (
	"context"
	"fmt"
	"strings"
)

// Buttons instead of typing, two kinds:
//   - The keyboard at the bottom of the chat (/menu). Each key's label stands for a command;
//     tapping one sends the label, and onMessage runs the command.
//   - Buttons on answers, with callback data "run:<project>:<token>". A token names a command
//     and its argument ("detail.12"); tapCommand turns it back into the typed command, so a tap
//     does exactly what typing it would. Workspace commands use the project "-".

// menuKeys is the bottom keyboard, row by row: label, then the command it sends.
var menuKeys = [][][2]string{
	{{"📋 Todos", "/todos"}, {"🗂 Plans", "/plans"}, {"🍜 Noodle", "/noodle"}},
	{{"📁 Projects", "/projects"}, {"📍 Where", "/where"}, {"📄 PRDs", "/prd"}},
}

// menuCommand is the command a bottom-keyboard label stands for.
func menuCommand(text string) (string, bool) {
	for _, row := range menuKeys {
		for _, k := range row {
			if text == k[0] {
				return k[1], true
			}
		}
	}
	return "", false
}

// tap is an answer's button that runs the command token stands for in project ("-" for a
// workspace command). ok is false when its data wouldn't fit Telegram's 64 bytes.
func tap(label, project, token string) (b Button, ok bool) {
	data := "run:" + project + ":" + token
	return Button{Label: label, Data: data}, len(data) <= 64 && safeID.MatchString(token)
}

// tapRows lays buttons out n to a row, leaving out any that don't fit.
func tapRows(n int, buttons ...Button) [][]Button {
	var kb [][]Button
	for i, b := range buttons {
		if i%n == 0 {
			kb = append(kb, nil)
		}
		kb[len(kb)-1] = append(kb[len(kb)-1], b)
	}
	return kb
}

// tapCommand is the command token stands for in project, or "" for a token it doesn't know.
func tapCommand(project, token string) string {
	verb, arg, _ := strings.Cut(token, ".")
	withArg := map[string]string{"plan": "/plans %s %s", "detail": "/plans detail %s %s", "spec": "/spec %s %s",
		"reset": "/reset %s #%s", "cancel": "/cancel %s %s",
		"uncancel": "/uncancel %s %s"}
	plain := map[string]string{"todos": "/todos %s", "plans": "/plans %s", "use": "/use %s",
		"noodle": "/noodle status %s", "start": "/noodle start %s", "stop": "/noodle stop %s"}
	switch {
	case withArg[verb] != "" && arg != "":
		return fmt.Sprintf(withArg[verb], arg, project)
	case plain[verb] != "" && arg == "" && project != "-":
		return fmt.Sprintf(plain[verb], project)
	case (verb == "todos" || verb == "plans") && arg == "" && project == "-":
		return "/" + verb
	case verb == "pull" && arg == "":
		return "/backlog pull"
	case verb == "source" && (arg == "on" || arg == "off"):
		return "/backlog " + arg
	case verb == "prdsync" && arg == "":
		return "/prd sync"
	case verb == "prdsync" && arg != "":
		return "/prd sync " + arg
	case verb == "prdrm" && arg != "":
		return "/prd rm " + arg
	case verb == "remove" && arg != "" && project == "-":
		return "/remove " + arg
	case (verb == "rpause" || verb == "rresume" || verb == "rrun" || verb == "rdel") && arg != "" && project == "-":
		return "/routine " + map[string]string{"rpause": "pause", "rresume": "resume", "rrun": "run", "rdel": "delete"}[verb] + " " + arg
	}
	return ""
}

// sure asks before the taps another tap can't undo; the question's Yes button carries the
// token with ".yes" added.
var sure = map[string]struct{ question, yes string }{
	"stop":   {"Stop Noodle for %s? An item it's building stops mid-way.", "⏹ Yes, stop it"},
	"prdrm":  {"Stop tracking PRD %s? Its file in .prds goes.", "🗑 Yes, remove it"},
	"reset":  {"Give %s a fresh session? It forgets this project's conversation.", "🧹 Yes, reset"},
	"remove": {"Remove %s from this group?", "➖ Yes, remove"},
	"rdel":   {"Delete routine %s?", "🗑 Yes, delete"},
	"cancel": {"Cancel #%s? It leaves the todos, and Noodle won't build it.", "🚫 Yes, cancel"},
}

// question is what a tap of data asks before it acts, and the button that answers yes: "" for
// a tap that acts at once, a yes among them. yes has no data when it wouldn't fit.
func question(data string) (string, Button) {
	parts := strings.SplitN(data, ":", 3)
	if len(parts) != 3 || parts[0] != "run" || strings.HasSuffix(parts[2], ".yes") {
		return "", Button{}
	}
	project, token := parts[1], parts[2]
	verb, arg, _ := strings.Cut(token, ".")
	s, ok := sure[verb]
	if !ok {
		return "", Button{}
	}
	yes, ok := tap(s.yes, project, token+".yes")
	if !ok {
		yes = Button{}
	}
	return fmt.Sprintf(s.question, cmp(arg, project)), yes
}

// onTap runs the command a tapped answer button stands for, as a reply to the tapped message.
func (r *Room) onTap(ctx context.Context, in Inbound, project, token string) {
	answer, replyTo := in.Answer, in.Msg
	confirmed := strings.HasSuffix(token, ".yes")
	cmd := tapCommand(project, strings.TrimSuffix(token, ".yes"))
	if cmd == "" {
		answer("This button doesn't do anything any more.")
		return
	}
	answer("")
	if q, yes := question(in.Tap); q != "" {
		if yes.Data != "" {
			r.sayWith(ctx, "⚠️ "+q, [][]Button{{yes}}, replyTo)
		}
		return
	}
	if confirmed {
		in.Clear()
	}
	r.command(ctx, cmd, in.Chat, replyTo, in.From)
}

// sayWith is say with buttons under the message.
func (r *Room) sayWith(ctx context.Context, text string, buttons [][]Button, replyTo int) {
	r.ui.Post(ctx, Post{Text: text, Buttons: buttons, ReplyTo: replyTo})
}

// planTaps are a plan's buttons beyond Approve / Change: its docs, asking the engineer for its
// spec while it waits and the spec is missing, Cancel until it's built, and Uncancel once cancelled.
func (r *Room) planTaps(project string, p itemPlan) [][]Button {
	var row []Button
	if b, ok := tap("📄 Docs", project, "detail."+p.ID); ok && p.Doc != "" {
		row = append(row, b)
	}
	if trd, tsd := specWritten(p); p.Stage == stageAwaiting && (!trd || !tsd) && p.Doc != "" {
		if _, eng := r.cfg.Agents[specAgent]; eng {
			if b, ok := tap("📐 Write spec", project, "spec."+p.ID); ok {
				row = append(row, b)
			}
		}
	}
	if b, ok := tap("🚫 Cancel", project, "cancel."+p.ID); ok && p.Stage.open() {
		row = append(row, b)
	}
	if b, ok := tap("↩️ Uncancel", project, "uncancel."+p.ID); ok && p.Stage == stageCancelled {
		row = append(row, b)
	}
	if len(row) == 0 {
		return nil
	}
	return [][]Button{row}
}

// waitingPlans answers /plans without an item: the plans waiting for approval, each with its
// buttons. A project's are the room's own; the workspace's aren't. A panel lists every plan
// instead, each opening its documents, and its decision while it waits for approval.
func (r *Room) waitingPlans(ctx context.Context, ans answer, project string, replyTo int) {
	where, scope := project, project
	if project == "" {
		where, scope = "the workspace", "-"
	}
	ans = ans.about("plans · "+cmp(project, "workspace"), project != "")
	if ans.kind == inPanel {
		r.panelPlans(ctx, ans, project, where, replyTo)
		return
	}
	plans := r.pendingPlans(project)
	if len(plans) == 0 {
		b, _ := tap("📋 Todos", scope, "todos")
		ans.sayWith(ctx, "🗂 No plan in "+where+" waits for approval.", [][]Button{{b}}, replyTo)
		return
	}
	var text strings.Builder
	var kb [][]Button
	text.WriteString("🗂 Waiting for approval in " + where + ":")
	for _, p := range plans {
		text.WriteString("\n#" + p.ID + " " + p.Title)
		if project == "" {
			text.WriteString(" · " + strings.Join(p.Projects, ", "))
		}
		var row []Button
		if b, ok := tap("📋 #"+p.ID+" Plan", p.postProject(), "plan."+p.ID); ok {
			row = append(row, b)
		}
		for _, more := range r.planTaps(p.postProject(), p) {
			row = append(row, more...)
		}
		if len(row) > 0 && len(kb) < 10 {
			kb = append(kb, row)
		}
	}
	text.WriteString("\n\nTap Plan for its steps and Approve, Docs for the plan, TRD and TSD.")
	ans.sayWith(ctx, text.String(), kb, replyTo)
}

// panelPlans lists every plan in project to pick from, waiting ones first. One approved or done
// says so on its line; its card has no Approve or Change.
func (r *Room) panelPlans(ctx context.Context, ans answer, project, where string, replyTo int) {
	plans := r.allPlans(project)
	if len(plans) == 0 {
		ans.say(ctx, "🗂 No plan in "+where+" yet.", replyTo)
		return
	}
	waiting := 0
	var list []Button
	for _, p := range plans {
		label := "#" + p.ID + " " + p.Title
		if project == "" {
			label += " · " + strings.Join(p.Projects, ", ")
		}
		if p.Stage == stageAwaiting {
			waiting++
		} else {
			label += " · " + stageNames[p.Stage]
		}
		e, _ := tap(label, p.postProject(), "plan."+p.ID) // a panel has no data limit
		list = append(list, e)
	}
	text := fmt.Sprintf("🗂 Plans in %s · %d waiting for approval:", where, waiting)
	ans.post(ctx, Post{Text: text, List: list, ReplyTo: replyTo})
}
