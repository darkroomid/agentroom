# 17. Routines: agent jobs on a schedule or an event

## Goal
An agent can run a job on its own, on a schedule or when something happens, and post the
result in its room. Grok Bot's routines run a workflow "on a schedule, or as soon as something
happens in an app you use"; agentroom's only timer is the Jira pull (backlog_cmd.go:150).

## User story
As a team lead, I set "every weekday at 09:00 Product posts what's waiting for approval" and
"when CI fails on main, Engineer looks at why", and they happen without me asking.

## Acceptance criteria
1. A routine names an agent, a room, a prompt, and a trigger: a cron schedule in the workspace's
   time zone, or an event. Routines live in a workspace file, `.agentroom/routines.yaml`.
2. `/routines` lists them with their next run and last result; buttons Pause/Resume, Run now and
   Delete. `/routine add …` creates one from chat.
3. A new routine waits for its next time; it doesn't run when created.
4. A routine's turn runs like a turn a person started in that room, and its reply says which
   routine ran it. Two runs of one routine never overlap: a run still going skips the next.
5. A failed run posts one line with the error, and the routine keeps its schedule.
6. Events: a Noodle stage finishing or failing, and a GitHub check failing on a branch (polled
   with `gh`). Others can follow.

## Out of scope
- Slack, email or webhook triggers.
- Teaching a routine by demonstration.

## after:
none

## Plan
1. The routines file and its schedule runner, with `/routines` and `/routine add`, tested with
   a fake clock.
2. Event triggers for Noodle stages and GitHub checks.
3. Docs: GUIDE section and README line.
