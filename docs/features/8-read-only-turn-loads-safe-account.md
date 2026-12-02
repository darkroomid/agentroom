# 8. A read-only turn loads a safe account with its skills

## Goal
A handed-off turn gets the claude.ai account skills, the account's CLAUDE.md and its rules
whenever the account's settings can't add tools.

## User story
As a group member, when the product agent asks the engineer something, the engineer can use my
account's skills to answer.

## Acceptance criteria
1. If the account's settings.json has no permissions.allow entries and no
   permissions.defaultMode, or doesn't exist, the turn runs with --setting-sources user, and
   --settings carries only the project's deny rules and hooks.
2. Otherwise the turn runs with --setting-sources "". --settings carries the account's
   settings.json without allow rules and permission mode, the account's CLAUDE.md and
   rules/*.md go into the system prompt, and agentroom logs that account skills are off.
3. Tests cover both cases and check the flags the fake claude receives.

## Out of scope
- Account skills on a turn whose account settings allow tools. Claude Code loads them only with
  the user source.

## after:
6

## Plan
1. Decide once in readOnlySettings whether the account is safe, and pick the setting source and
   the inlined files from that, with tests on both paths.
