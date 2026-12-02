# 10. A read-only turn gets every instruction file the project loads

## Goal
A handed-off turn follows the same instructions as a turn a person started.

## User story
As an operator who keeps team rules in .claude/rules and in a parent folder's CLAUDE.md, the
engineer follows them when another agent asks it something.

## Acceptance criteria
1. The system prompt has CLAUDE.md from each parent folder, from / down, then the project's
   CLAUDE.md, .claude/CLAUDE.md, CLAUDE.local.md and .claude/rules/**/*.md.
2. A rule whose frontmatter has paths: is left out.
3. @path imports are followed: at the start of a line or after whitespace, outside ``` fences,
   relative to the importing file, with ~ expanded, 5 deep, each file once. A token that names
   no file stays text.
4. When agentroom stands in for the account (8), the account's CLAUDE.md and rules/*.md come
   first.

## Out of scope
- CLAUDE.md in subfolders, which Claude Code doesn't load at startup.

## after:
8

## Plan
1. Collect the files in claudeMdFiles and expand imports, with a test covering a parent folder,
   CLAUDE.local.md, rules with and without paths:, a nested import, a cycle and an @mention.
