# 3. /todos command: backlog status in Telegram

## Goal
Anyone in the group can check the active project's backlog from Telegram without opening
docs/todos.md.

## User story
As a group member, I send /todos and see which items are waiting for approval, which are
queued for Noodle, and which are done.

## Acceptance criteria
1. /todos is a workspace command, answered by the listener bot directly with no Claude call,
   like /projects.
2. It reads docs/todos.md of the active project, or of the project given as an argument
   (/todos <project>), or of a #project tag in the message.
3. The reply groups items into three sections, in this order: "Awaiting approval" (tagged
   #awaiting-approval), "Queued" (unchecked and approved), "Done" (checked [x]). Each line
   shows the number, title, and #feature or #bug.
4. Empty sections are left out. If the backlog has no items, the reply says so.
5. With no active project and no argument, it replies "No active project. Use /use <name>
   first."
6. If the project has no docs/todos.md, it says so instead of failing.
7. /todos appears in the "/" command menu registered at startup (feature #1), described as
   "Show the backlog: /todos [project]".
8. Tests cover the grouping with a sample todos.md, the empty backlog, a missing file, and
   the no-active-project reply.

## Out of scope
- Approving, editing or reordering items from /todos.
- Showing which item Noodle is building right now.
- Links to the plan docs.

## after:
1

## Plan
1. Add /todos as a workspace command. It parses docs/todos.md into Awaiting approval,
   Queued and Done, replies with the grouped list, and is added to the startup command
   menu. Add tests for grouping, the empty backlog, a missing file and no active project.
