---
name: schedule
description: Orders scheduler for agentroom projects. Reads .noodle/mise.json, writes .noodle/orders-next.json. Turns open backlog items from the pending backlog (.agentroom/backlog/todos.md) into orders whose ID is the item number.
schedule: "When orders are empty, after backlog changes, or when session history suggests re-evaluation"
---

# Schedule

Read `.noodle/mise.json`, write `.noodle/orders-next.json`. Never write `orders.json`; the loop
promotes `orders-next.json` itself. `noodle schema mise` and `noodle schema orders` are the
source of truth for both shapes. Work autonomously: never ask anyone to choose.

## Order IDs: the backlog item number

Open items come from the pending backlog, `.agentroom/backlog/todos.md` (`12. [ ] …` is item
`"12"`), and done items from `docs/todos.md`. The build stage lands item 12 as one commit that
ticks it in `docs/todos.md`. When the order finishes, Noodle passes the order `id` to the
`backlog-done` adapter, which removes the item from the pending backlog.

- An order for a backlog item uses the item's `id` **exactly**: `"12"`. Not `"item-12"`,
  `"ord-12"` or `"12-presign-put"`; anything else leaves the item open forever.
- One order per backlog item. Put all its work in that order's stages.
- An order that isn't for a backlog item (shared infrastructure, maintenance) gets a slug that
  contains a letter, like `"infra-shared-types"`. Never use a bare number that isn't an open
  backlog item: the build would land as whatever item has that number.
- Don't create backlog items. Only the Product agent and humans add lines to the pending
  backlog.

## What to schedule

Take open items (`status` is `"open"`) in file order, which is priority order.

**Items with a `plan`** (an absolute path to the item's feature doc in the pending backlog, such
as `/home/you/workspace/s3gate/.agentroom/backlog/features/12-presign-put.md`): read the doc. If
its `after:` line names items that aren't done yet (`status` `"done"`, which comes from
`docs/todos.md`), skip it for now. Otherwise schedule:

1. a build stage: `do` = `feature` if `task_types` has it, else `execute`;
2. a `qa` stage right after it, if `task_types` has `qa`.

Copy the item's `plan` into the order's `plan`. In the build stage's `extra_prompt`, tell the
agent to read that doc, build every step of its `## Plan`, and meet every acceptance criterion.
The whole plan is **one** build stage: never a stage or an order per plan step, since each
stage is a fresh session that re-reads the project. A human already approved the plan;
don't re-plan or split it.

**Items without a `plan`:** if the title alone is a small, clear change, schedule it the same
way with the title as the prompt. If it needs design decisions, don't guess: hold it (below).

**Failures:** an item whose order failed twice in `recent_history` is held instead of being
scheduled again.

**Holding an item:** add its `id` to `action_needed` and leave it out of `orders`. Noodle only
shows `action_needed` in its web UI, which may be off, so also tell the team: if the `id` isn't
listed in `.agentroom/held-items`, post one message with the telegram-post skill as agent
"engineer" ("Item 15 '<title>' is waiting: needs a feature doc from Product" or "failed twice:
<reason>"), then append the `id` on its own line to `.agentroom/held-items`. Once listed, don't
post about it again.

**Nothing to do:** still write `{"orders": []}`, so the loop knows scheduling ran.

## Stages

- `"runtime": "process"` on every stage.
- Leave out `with` and `model` unless the item says otherwise; routing defaults apply.
- `rationale` on every order: one line naming the rule above that placed it.

## Example

```json
{
  "orders": [
    {
      "id": "12",
      "title": "Presigned PUT with TTL policy",
      "plan": ["/home/you/workspace/s3gate/.agentroom/backlog/features/12-presign-put.md"],
      "rationale": "Oldest open item with a feature doc and no pending after: dependencies",
      "stages": [
        {"do": "execute", "runtime": "process",
         "extra_prompt": "Read /home/you/workspace/s3gate/.agentroom/backlog/features/12-presign-put.md, build every step of its ## Plan, and meet every acceptance criterion."},
        {"do": "qa", "runtime": "process"}
      ]
    }
  ],
  "action_needed": ["15"]
}
```
