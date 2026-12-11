package main

import (
	"context"
	"log"
	"sort"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// workspaceCommands are the commands the listener bot answers itself, in menu order.
var workspaceCommands = []models.BotCommand{
	{Command: "menu", Description: "Put the command buttons at the bottom of the chat"},
	{Command: "projects", Description: "List projects in the workspace"},
	{Command: "use", Description: "Switch the active project: /use <name>"},
	{Command: "where", Description: "Show the active project"},
	{Command: "new", Description: "Create a new project: /new <name>"},
	{Command: "noodle", Description: "Noodle status, or start/stop it: /noodle start|stop [project]"},
	{Command: "todos", Description: "Show the backlog: /todos [project]"},
	{Command: "plans", Description: "Plans waiting for approval, or one: /plans [project] or /plans [detail] <id>"},
	{Command: "spec", Description: "Engineer writes an item's TRD and TSD: /spec <id>"},
	{Command: "cancel", Description: "Drop an item from the todos, without approval: /cancel <id>"},
	{Command: "uncancel", Description: "Bring a cancelled item back: /uncancel <id>"},
	{Command: "prd", Description: "Confluence PRDs: /prd [add|sync|rm] [page]"},
	{Command: "backlog", Description: "Where items come from (Jira): /backlog [pull|on|off]"},
	{Command: "reset", Description: "Give an agent a fresh session: /reset <agent>"},
	{Command: "stop", Description: "Stop an agent's running turn: /stop <agent>"},
	{Command: "routines", Description: "List routines with the next run and the last result"},
	{Command: "routine", Description: "Add, pause, resume, run or delete a routine: /routine …"},
	{Command: "memory", Description: "Show an agent's memory: /memory [agent]"},
	{Command: "skills", Description: "Show an agent's skills: /skills [agent]"},
}

// botCommands is the "/" menu: the workspace commands, then one entry per agent
// that has a command, sorted by command.
func botCommands(cfg *Config) []models.BotCommand {
	var agents []models.BotCommand
	for name, a := range cfg.Agents {
		if a.Command != "" {
			agents = append(agents, models.BotCommand{Command: a.Command, Description: "Ask the " + name + " agent"})
		}
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].Command < agents[j].Command })
	return append(append([]models.BotCommand(nil), workspaceCommands...), agents...)
}

// registerCommands sets the listener bot's "/" menu for the group chat. A failure
// only costs the menu, so it is logged and agentroom keeps running.
func (t *telegram) registerCommands(ctx context.Context) {
	_, err := t.bots[t.cfg.Listener].SetMyCommands(ctx, &bot.SetMyCommandsParams{
		Commands: botCommands(t.cfg),
		Scope:    &models.BotCommandScopeChat{ChatID: t.cfg.ChatID},
	})
	if err != nil {
		log.Printf("setMyCommands: %v", err)
	}
}
