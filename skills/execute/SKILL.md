---
name: execute
description: Build one backlog item for an agentroom project, following pstack's poteto-mode playbooks, verified with the commands in the project's spec, with progress posted to the team chat.
schedule: "As the build stage of every backlog item order; the schedule skill places it"
---

# Execute

Build the order you were given. Work autonomously: never ask anyone, and don't stop until the
work is committed and verified, or you're blocked.

## Before you start

1. Load pstack's poteto-mode with the Skill tool, skill `pstack:poteto-mode`, before anything
   else. Don't look for its file on disk. It routes you to a playbook (Feature, Bug fix,
   Refactoring, …); follow that playbook within the approved plan's steps. QA reads this
   session's log, and fails the item if the load isn't in it.
2. Plans and specs live in the workspace backlog, not in the project: `<workspace>/.backlog/`,
   where the workspace is the folder above the project's main checkout. Read the project's
   spec, `<workspace>/.backlog/specs/<project>.md`: the stack, the rules, and the build, lint
   and test commands.
3. Read the order's plan if it has one: an absolute path to the item's `plan.md`, such as
   `/home/you/workspace/.backlog/items/0012-presign-put/plan.md`. Read it there; don't copy it
   into the project or edit it. Its
   acceptance criteria are the definition of done, and its `## Plan` is the approved
   breakdown: build every step, in order, in this one session, one commit per step. Don't
   split steps further or add steps; if the plan turns out wrong, stop and post what's wrong
   instead of quietly changing it. Without a plan, the order's prompt is the scope.
   If the item has a TRD and a TSD, `trd.md` and `tsd.md` beside its `plan.md`, they're the
   design the human approved with the plan: meet every requirement, and build what
   the TSD specifies (its data model, contracts and test plan). If the code proves the TSD
   wrong, stop and post what's wrong instead of building something else.
   If the plan has a `## Spec changes` section for this project, you make those edits to the
   project's spec at Finish (below), not in the worktree.

## Keep the session small

Every call re-sends the whole session, so whatever you read is paid for again on every later
call. A session that reads freely grows past 200k tokens and costs several times one that
doesn't.

- Find, then read: `grep -n`/`rg -n` for the symbol, then read only those lines (`sed -n
  120,180p`, or Read with offset and limit). Don't `cat` a whole file over ~200 lines, or
  several files at once.
- Don't read a file again unless it changed since; you still have it.
- To survey code you don't need line by line ("how do the payment services fit together",
  "where is X handled"), ask a subagent (the Agent tool, Explore type) and keep its summary.
- Keep command output short: tests and builds piped through `| tail -40`, or only their
  failures; `git diff --stat` before any full diff.
- Change files with Edit, not by printing them whole.

## Where you work

Noodle gives each stage its own git worktree under `.worktrees/`. After review it merges the
work, or, when the project keeps branches, leaves it on the order's branch.
If your working directory is inside `.worktrees/`, work and commit there. Otherwise create one
with `noodle worktree create <order-id>-<short-name>` and use absolute paths into it; never
`cd` into a worktree. Never edit files on the main checkout.

Don't open pull requests, push, tag, deploy or delete data. Note anything irreversible you
would have needed in the commit message instead.

## Verify, then commit

- Run every build, lint and test command from the project's spec. All must pass before you commit.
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

When everything is committed and verified, and the order ID is a backlog item number (`12`),
fold your step commits into the item's one commit:

```sh
"$AGENTROOM_BACKLOG_BUNDLE" <order-id>
```

It works on the branch checked out where it runs, so run it inside the worktree, or from
elsewhere as `(cd <worktree> && "$AGENTROOM_BACKLOG_BUNDLE" <order-id>)`. It squashes the
branch into one commit, `feat(12): <title>`, with an `Agentroom-Item: 12` trailer; no plan or
backlog file goes into the project. If it fails, fix what it names (usually uncommitted work)
and run it again. If you can't, stop and post its message as blocked instead of yielding. If
`AGENTROOM_BACKLOG_BUNDLE` isn't set, skip it and say so in your final message.

If the plan has a `## Spec changes` section for this project, now make exactly those edits to
`<workspace>/.backlog/specs/<project>.md` (create it if it's missing) and nothing else there.
When Noodle marks the item done, agentroom commits the spec with it in the workspace's repo.

Then tell Noodle the stage is done:

```sh
noodle event emit --session "$NOODLE_SESSION_ID" stage_yield --payload '{"message": "Implemented: <summary>"}'
```

Without it the stage only completes when your process exits cleanly, and interrupted work is
lost to the pipeline.
