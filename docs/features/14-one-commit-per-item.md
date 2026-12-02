# 14. Each backlog item lands as one commit

## Goal
Each backlog item lands on the project's source branch as one commit that holds its code, its
feature doc and its ticked line in docs/todos.md. Nothing edits a tracked file in the main
checkout, so Noodle's merge is never blocked by uncommitted changes.

## User story
As an operator, I approve a build and Noodle merges it, while Product keeps adding items and
plans keep getting approved in the same checkout.

## Acceptance criteria
1. Pending items live only in `.agentroom/backlog/todos.md`, with their docs in
   `.agentroom/backlog/features/`. Built items live in `docs/todos.md` and `docs/features/`.
2. `adapters/backlog-bundle <id>`, run in the item's worktree, squashes the branch since the
   source branch into one commit named `feat(<id>): <title>` or `fix(<id>): <title>`. The
   commit adds the doc to `docs/features/` and the ticked line to its section of
   `docs/todos.md`, lists the squashed subjects and keeps each Co-Authored-By trailer once. It
   refuses a dirty worktree or a branch with no commits, and a second run changes nothing.
3. Items built side by side from one base both merge, though each adds a line to the same
   section of `docs/todos.md`.
4. `backlog-done <id>` removes the pending copy. If the build never bundled, it commits only
   the line and the doc, and posts to the group. It always exits 0.
5. `backlog-sync` reports pending items as open, with an absolute plan path, and built items
   as done. Items awaiting approval stay hidden.
6. Plan approval edits only the pending file. `/todos` shows both files.
7. Noodle's agents get `AGENTROOM_BACKLOG_BUNDLE`, and the execute skill runs it before
   `stage_yield`.
8. `setup-project.sh` creates the pending backlog and moves an existing project's open items
   and their docs into it, committing only their removal. A second run changes nothing.
9. Product writes only in `.agentroom/backlog/`. A spec change goes in the doc's
   `## Spec changes` section, and the build applies it inside the item's commit.

## Out of scope
- Migrating this repo's own backlog. Every item in it was built before this change.

## after:
none

## Plan
1. Add `backlog-bundle` and the shared `backlog-lib`, with tests against real git worktrees.
2. Move `backlog-done`, `backlog-sync`, plan approval and `/todos` to the two files.
3. Pass the bundle path to Noodle, and teach the skills and prompts the new flow.
4. Migrate projects in `setup-project.sh`, and document the flow in the GUIDE.
