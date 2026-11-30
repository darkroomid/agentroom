---
name: execute
description: Build one backlog item for an agentroom project, following pstack's poteto-mode playbooks, verified with the commands in docs/spec.md, with progress posted to the team's Telegram group.
schedule: "As the build stage of every backlog item order; the schedule skill places it"
---

# Execute

Build the order you were given. Work autonomously: never ask anyone, and don't stop until the
work is committed and verified, or you're blocked.

## Before you start

1. Read `docs/spec.md`: the stack, the rules, and the build, lint and test commands.
2. Read the order's plan (a feature doc such as `docs/features/12-presign-put.md`) if it has
   one. Its acceptance criteria are the definition of done, and its `## Plan` is the approved
   breakdown: build every step, in order, in this one session, one commit per step. Don't
   split steps further or add steps; if the plan turns out wrong, stop and post what's wrong
   instead of quietly changing it. Without a plan, the order's prompt is the scope.
3. Read pstack's poteto-mode `SKILL.md` in full, including its Principles index. Pick the
   matching playbook (Feature, Bug fix, Refactoring, …) and follow it within the approved
   plan's steps.

## Where you work

Noodle gives each order its own git worktree under `.worktrees/` and merges it after review.
If your working directory is inside `.worktrees/`, work and commit there. Otherwise create one
with `noodle worktree create <order-id>-<short-name>` and use absolute paths into it; never
`cd` into a worktree. Never edit files on the main checkout.

Don't open pull requests, push, tag, deploy or delete data. Note anything irreversible you
would have needed in the commit message instead.

## Verify, then commit

- Run every build, lint and test command from `docs/spec.md`. All must pass before you commit.
  If the spec lists none, use the stack's standard ones and say so in the commit message.
- Prove each acceptance criterion on the real surface (a real request, a real client), not only
  with unit tests.
- Commit with `<type>(<scope>): <summary>` (feat, fix, refactor, test, docs, chore), one
  logical change per commit. List the commands you ran and their results in the body.

Only change what the order asks for. Something broken elsewhere goes in your final message as
a suggested `[bug]` item, not into this change.

## Team updates

Use the telegram-post skill as agent "engineer":

- one message when you start: item, chosen playbook, order ID;
- one when you've committed: what changed, and each check with ✓ or ✗;
- if you're blocked instead: what blocked you and what would unblock it.

## Finish

When everything is committed and verified, tell Noodle the stage is done:

```sh
noodle event emit --session "$NOODLE_SESSION_ID" stage_yield --payload '{"message": "Implemented: <summary>"}'
```

Without it the stage only completes when your process exits cleanly, and interrupted work is
lost to the pipeline.
