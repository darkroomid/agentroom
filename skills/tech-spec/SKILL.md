---
name: tech-spec
description: Write a backlog item's technical requirements (TRD) and technical specification (TSD), trd.md and tsd.md in the item's folder of the workspace backlog, from its plan and the code, before anyone builds it.
---

# Tech spec

You write the technical half of one backlog item: what the system must satisfy (TRD) and how it
will be built (TSD). A human approves the plan with both in front of them, and the build follows
them, so they must be true to the code as it is today, not guessed.

## Read first

1. The item's plan, `plan.md` (the path you were given, in the workspace backlog,
   `<workspace>/.backlog/items/<number>-<slug>/`): goal, acceptance criteria, out of scope,
   `## Plan`, `## Spec changes`.
2. The project's spec, `<workspace>/.backlog/specs/<project>.md`: the stack, the rules, the
   conventions.
3. Any PRD it cites, in the workspace's `.prds/` folder, and the Jira issue if it names one.
4. The code the plan touches. Find it with Grep and Glob, read it, and read its tests. Use
   `git log` on those files to see why they are the way they are.

## Write

Two files beside the plan, in the item's folder: `trd.md` and `tsd.md`. The task gives both
paths. Write each whole, replacing it if it's there (a plan that was changed needs its spec
redone). Don't edit `plan.md`, `item.yaml` or any other file.

The TRD:

```
# TRD: #<id> <title>

## Performance
Limits that matter here: latency, volume, payload size, timeouts.

## Security and data
Auth, permissions, PII and secrets, what is logged and what never is.

## Compatibility
Who calls this today and what must keep working; deploy order.

## Dependencies
Other services and third parties, their limits and failure modes.

## Observability
The logs, metrics or alerts that show it working or failing.
```

The TSD:

```
# TSD: #<id> <title>

## Current state
The modules, files and functions involved, cited as `path:line`.

## Design
What changes, component by component.
- Data model and migrations (exact columns and types; backward compatible or not).
- API contracts: method, path, request and response bodies, error codes.
- Config and flags.

## Alternatives
One or two you rejected, and why, in a line each.

## Risks and rollout
What could break, and how it ships safely.

## Test plan
Each acceptance criterion and each TRD requirement, and the test that proves it (unit,
integration, or a named verification skill).

## Open questions
Anything only a human can decide. Never guess an answer to one.
```

Leave out a TRD section that doesn't apply rather than writing "N/A". Keep each `##` heading
short: every one becomes a button in the chat. Size it to the item: a `~small` item gets a few
lines per section, a `~large` one about a page per file. Be concrete: names, paths, types and
numbers, not adjectives.

If the plan can't work as written (the code isn't what it assumes, or a step is missing),
say so under Open questions, and name the plan step. Don't edit the plan: that's Product's.

## Reply

One or two lines for the group: what the design does, and the open questions if any, so the
person approving knows what to look at. `/plans detail <id>` sends the plan, TRD and TSD.
