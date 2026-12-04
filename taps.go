package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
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

// showMenu answers /menu: it puts the command keys at the bottom of the chat, where they stay.
func (r *Room) showMenu(ctx context.Context, replyTo int) {
	var kb [][]models.KeyboardButton
	for _, row := range menuKeys {
		var keys []models.KeyboardButton
		for _, k := range row {
			keys = append(keys, models.KeyboardButton{Text: k[0]})
		}
		kb = append(kb, keys)
	}
	p := &bot.SendMessageParams{ChatID: r.cfg.ChatID, MessageThreadID: r.threadOf(replyTo),
		Text: "⌨️ Commands are buttons at the bottom of the chat now. Answers come with buttons for " +
			"what you'd type next. Hide the keys with the keyboard icon in the message box; /menu brings them back.",
		ReplyMarkup: &models.ReplyKeyboardMarkup{Keyboard: kb, IsPersistent: true, ResizeKeyboard: true}}
	if replyTo != 0 {
		p.ReplyParameters = &models.ReplyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
	}
	if _, err := r.bots[r.cfg.Listener].SendMessage(ctx, p); err != nil {
		log.Printf("send the menu: %v", err)
	}
}

// tap is an answer's button that runs the command token stands for in project ("-" for a
// workspace command). ok is false when its data wouldn't fit Telegram's 64 bytes.
func tap(label, project, token string) (b models.InlineKeyboardButton, ok bool) {
	data := "run:" + project + ":" + token
	return models.InlineKeyboardButton{Text: label, CallbackData: data}, len(data) <= 64 && safeID.MatchString(token)
}

// tapRows lays buttons out n to a row, leaving out any that don't fit.
func tapRows(n int, buttons ...models.InlineKeyboardButton) [][]models.InlineKeyboardButton {
	var kb [][]models.InlineKeyboardButton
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
		"reset": "/reset %s #%s"}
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
	case verb == "prdrm" && arg != "":
		return "/prd rm " + arg
	}
	return ""
}

// sure asks before the taps another tap can't undo; the question's Yes button carries the
// token with ".yes" added.
var sure = map[string]struct{ question, yes string }{
	"stop":  {"Stop Noodle for %s? An item it's building stops mid-way.", "⏹ Yes, stop it"},
	"prdrm": {"Stop tracking PRD %s? Its file in .prds goes.", "🗑 Yes, remove it"},
	"reset": {"Give %s a fresh session? It forgets this project's conversation.", "🧹 Yes, reset"},
}

// onTap runs the command a tapped answer button stands for, as a reply to the tapped message.
func (r *Room) onTap(ctx context.Context, receiver *bot.Bot, q *models.CallbackQuery, project, token string) {
	answer := func(text string) {
		_, _ = receiver.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: text})
	}
	replyTo := 0
	if q.Message.Message != nil {
		replyTo = q.Message.Message.ID
	}
	confirmed := strings.HasSuffix(token, ".yes")
	token = strings.TrimSuffix(token, ".yes")
	cmd := tapCommand(project, token)
	if cmd == "" {
		answer("This button doesn't do anything any more.")
		return
	}
	verb, arg, _ := strings.Cut(token, ".")
	if s, ok := sure[verb]; ok && !confirmed {
		answer("")
		what := project
		if arg != "" {
			what = arg
		}
		yes, ok := tap(s.yes, project, token+".yes")
		if !ok {
			return
		}
		r.sayWith(ctx, "⚠️ "+fmt.Sprintf(s.question, what), [][]models.InlineKeyboardButton{{yes}}, replyTo)
		return
	}
	answer("")
	if confirmed {
		r.clearButtons(ctx, receiver, q)
	}
	r.command(ctx, cmd, replyTo)
}

// sayWith is say with buttons under the message.
func (r *Room) sayWith(ctx context.Context, text string, buttons [][]models.InlineKeyboardButton, replyTo int) {
	r.Send(ctx, r.cfg.Listener, text, buttons, replyTo)
}

// planTaps are a plan's buttons beyond Approve / Change: its docs, and asking the engineer for
// its spec while it waits and the spec is missing.
func (r *Room) planTaps(project string, p itemPlan) [][]models.InlineKeyboardButton {
	var row []models.InlineKeyboardButton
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
	if len(row) == 0 {
		return nil
	}
	return [][]models.InlineKeyboardButton{row}
}

// waitingPlans answers /plans without an item: the plans waiting for approval, each with its
// buttons.
func (r *Room) waitingPlans(ctx context.Context, project string, replyTo int) {
	plans := r.pendingPlans(project)
	where, scope := project, project
	if project == "" {
		where, scope = "the workspace", "-"
	}
	if len(plans) == 0 {
		b, _ := tap("📋 Todos", scope, "todos")
		r.sayWith(ctx, "🗂 No plan in "+where+" waits for approval.", [][]models.InlineKeyboardButton{{b}}, replyTo)
		return
	}
	var text strings.Builder
	var kb [][]models.InlineKeyboardButton
	text.WriteString("🗂 Waiting for approval in " + where + ":")
	for _, p := range plans {
		text.WriteString("\n#" + p.ID + " " + p.Title)
		if project == "" {
			text.WriteString(" · " + strings.Join(p.Projects, ", "))
		}
		var row []models.InlineKeyboardButton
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
	r.sayWith(ctx, text.String(), kb, replyTo)
}
