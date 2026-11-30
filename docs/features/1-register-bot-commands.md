# 1. Register bot commands on startup

## Goal
The "/" menu in Telegram always matches the commands agentroom actually handles, with no
manual BotFather /setcommands step.

## User story
As someone in the team's group, when I type "/", I see every agentroom command with a short
description, including the agent commands set in config.yaml.

## Acceptance criteria
1. On startup, agentroom calls setMyCommands on the listener bot with the workspace commands
   (projects, use, where, new, noodle, reset) and one entry per agent that has a `command`
   set in config.yaml.
2. Each agent entry uses the agent's configured command name (e.g. pm, eng, qa), so renaming
   one in config.yaml changes the menu after a restart.
3. Descriptions match this list: projects "List projects in the workspace", use "Switch the
   active project: /use <name>", where "Show the active project", new "Create a new project:
   /new <name>", noodle "Noodle status, or start/stop it: /noodle start|stop [project]",
   reset "Give an agent a fresh session: /reset <agent>", agent commands "Ask the <agent> agent".
4. Commands are scoped to the configured group chat (BotCommandScopeChat with chat_id).
5. If setMyCommands fails, agentroom logs the error and keeps running.
6. A test with the fake Telegram server checks that setMyCommands is sent with the expected
   command list.

## Out of scope
- Registering commands on the non-listener agent bots.
- Localized descriptions.
- Changing what any command does.

## after:
none

## Plan
1. Build the command list from the workspace commands plus the configured agents, send it via
   setMyCommands on the listener bot at startup (scoped to the group chat, errors logged and
   ignored), and add a fake-server test that checks the payload.
