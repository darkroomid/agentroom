---
name: tech-spec
description: Write a backlog item's technical requirements (TRD) and technical specification (TSD) into its feature doc, from its plan and the code, before anyone builds it.
---

# Tech spec

You write the technical half of one backlog item's feature doc: what the system must satisfy
(TRD) and how it will be built (TSD). A human approves the plan with both in front of them, and
the build follows them, so they must be true to the code as it is today, not guessed.

## Read first

1. The item's feature doc (the path you were given, in the project's pending backlog):
   goal, acceptance criteria, out of scope, `## Plan`, `## Spec changes`.
2. `docs/spec.md`: the stack, the rules, the conventions.
3. Any PRD it cites, in the workspace's `.prds/` folder, and the Jira issue if it names one.
4. The code the plan touches. Find it with Grep and Glob, read it, and read its tests. Use
   `git log` on those files to see why they are the way they are.

## Write

Edit only the feature doc. Add two sections after `## Plan`, or replace them if they're already
there (a plan that was changed needs its spec redone). Change nothing else in the doc and no
other file.

```
## Technical requirements

- **Performance:** limits that matter here: latency, volume, payload size, timeouts.
- **Security and data:** auth, permissions, PII and secrets, what is logged and what never is.
- **Compatibility:** who calls this today and what must keep working; deploy order.
- **Dependencies:** other services and third parties, their limits and failure modes.
- **Observability:** the logs, metrics or alerts that show it working or failing.

## Technical specification

**Current state.** The modules, files and functions involved, cited as `path:line`.

**Design.** What changes, component by component.
- Data model and migrations (exact columns and types; backward compatible or not).
- API contracts: method, path, request and response bodies, error codes.
- Config and flags.

**Alternatives.** One or two you rejected, and why, in a line each.

**Risks and rollout.** What could break, and how it ships safely.

**Test plan.** Each acceptance criterion and each requirement above, and the test that proves it
(unit, integration, or a named verification skill).

**Open questions.** Anything only a human can decide. Never guess an answer to one.
```

Leave out a requirement line that doesn't apply rather than writing "N/A". Size it to the
item: a `~small` item gets a few lines per section, a `~large` one about a page. Be concrete:
names, paths, types and numbers, not adjectives.

If the plan can't work as written (the code isn't what it assumes, or a step is missing),
say so under Open questions, and name the plan step. Don't edit the plan: that's Product's.

## Reply

One or two lines for the group: what the design does, and the open questions if any, so the
person approving knows what to look at. `/plans detail <id>` shows the whole doc.
