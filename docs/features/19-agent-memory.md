# 19. Each agent keeps a memory that outlives its session

## Goal
An agent remembers the team's preferences, rules and what it worked on, even after `/reset` or
a lost session. Grok Bot keeps "preferences, rules, facts about you" and "a dated log of what it
has worked on"; agentroom's agents keep context only in their Claude Code session.

## User story
As a team member, I tell Product once "always write acceptance criteria as numbered lists"
and it still does after a reset next week.

## Acceptance criteria
1. Each agent has a memory file, `.agentroom/memory/<agent>.md` in the workspace, loaded into
   every turn's system prompt (a read-only turn included).
2. An agent saves to it with `agentroom memory add "<fact>"` (allowed in its tools), and the
   room gets one line saying what it saved. A person can ask an agent to forget something,
   and it edits the file the same way.
3. `/memory [agent]` shows the file in the panel (terminal UI) or as a message (Telegram).
4. The file is capped (e.g. 200 lines); past the cap the agent is told to merge entries.
5. `/reset` keeps the memory; deleting an agent from config leaves the file for a human.

## Out of scope
- Memory shared between agents (each keeps its own).
- Automatic summaries of every session.

## after:
none

## Plan
1. The memory file, its loading into prompts, and the `agentroom memory` command, with tests.
2. `/memory` and docs.
