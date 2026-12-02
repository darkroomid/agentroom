# 6. A turn another agent started is read-only

## Goal
Agents can't pass each other actions a human never asked for. A handed-off turn may answer,
explain, check status and run checks, but changes nothing.

## User story
As a group member, when the product agent asks the engineer to commit, nothing is committed
until I ask the engineer myself.

## Acceptance criteria
1. A handed-off turn keeps only the read-only entries of the agent's allowed_tools (Read,
   Grep, Glob, Skill, and Bash rules for git log/diff/show/status, noodle status, noodle
   worktree list, go test, go vet). Unknown entries are dropped. Edit, Write and
   NotebookEdit are denied.
2. Allow rules and the permission mode from Claude settings files don't apply. The turn runs
   with --setting-sources "" and gets the account's settings (plugins, hooks, model) and
   every deny rule from the account's and the project's settings through --settings.
3. The account's and the project's CLAUDE.md reach the turn through the system prompt.
4. The prompt says who addressed the agent and that the turn is read-only.

## Out of scope
- Skills in the account's skills/ folder and claude.ai account skills on these turns.

## after:
5

## Plan
1. Add readOnly() for tools and the settings it runs with, wire it into runAgent and
   AskClaude, with tests on the flags Claude receives.
