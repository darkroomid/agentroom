# 9. A read-only turn runs the project's hooks

## Goal
The project's hooks run on handed-off turns, as on every other turn.

## User story
As an operator with a PreToolUse hook in the project's .claude/settings.json, the hook also
guards turns that another agent started.

## Acceptance criteria
1. --settings carries the hooks of the project's .claude/settings.json and
   .claude/settings.local.json.
2. When agentroom also passes the account's settings, each event's hook list is the account's,
   then the project's, then the local file's.

## Out of scope
none

## after:
8

## Plan
1. Merge hooks per event in readOnlySettings, with a test for each path.
