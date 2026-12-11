# Telegram × Claude Code (pstack) × Noodle — Setup Guide

A Telegram group where three AI agents — **Product**, **Engineer** and **QA** — work with you on
any repo in a workspace folder on your VM. You talk to them in the group; Noodle does the coding
in the background using pstack playbooks; QA reports back, and each stage Noodle holds for review gets an Approve/Reject card.

To work in a terminal instead of a Telegram group, skip steps 2 and 3 and see
[10.4](#104-in-the-terminal-instead-of-telegram).

---

## Contents

0. [How it fits together](#0-how-it-fits-together)
1. [Prerequisites](#1-prerequisites)
2. [Create the Telegram bots](#2-create-the-telegram-bots)
3. [Create the group and get IDs](#3-create-the-group-and-get-ids)
4. [Prepare the VM](#4-prepare-the-vm)
5. [Set up the workspace](#5-set-up-the-workspace)
6. [Set up each project](#6-set-up-each-project)
7. [Optional: GitHub Issues as the backlog](#7-optional-github-issues-as-the-backlog)
8. [Install and configure agentroom](#8-install-and-configure-agentroom)
9. [Agent permissions](#9-agent-permissions)
10. [Run it](#10-run-it)
11. [Using it from Telegram](#11-using-it-from-telegram)
12. [Runtime: process vs sprites](#12-runtime-process-vs-sprites)
13. [Troubleshooting](#13-troubleshooting)
14. [Things to verify on your setup](#14-things-to-verify-on-your-setup)
15. [Appendix: file map](#15-appendix-file-map)

---

## 0. How it fits together

```
 You in Telegram group
        │   "/pm add presigned PUT with 10-min TTL"
        ▼
 Telegram servers
        │
        ▼
 agentroom (Go, on your VM) ── logs in as all 3 bots
        │   runs `claude -p` in the active project as the addressed agent
        │   (each agent has its own role prompt, permissions and session per project)
        │
        ├── Product  → files an item in the workspace backlog + writes its plan.md
        ├── Engineer → answers technical questions (read-only)
        └── QA       → answers re-check requests (read-only + tests)

 Noodle loop (one per project, started from Telegram)
        │   scheduler picks backlog items → spawns agents in git worktrees
        ├── execute stage  → follows pstack /poteto-mode playbooks → one commit per item
        └── qa stage       → verifies acceptance criteria → verdict
                 │
                 ▼  both write JSON messages into <project>/.agentroom/outbox/
 agentroom watches every outbox → posts as Engineer / QA (text only; Approve/Reject is on agentroom's own review card)
```

| Piece | Role |
|---|---|
| **Telegram bots** (3) | Accounts only: name, avatar, token. They do nothing without agentroom. |
| **agentroom** | The bot program. Reads the group, calls Claude, posts replies, runs Noodle loops. |
| **Claude Code** | The brain. Called headless (`claude -p`). |
| **pstack** | Skills/playbooks that define *how* work is done (`/poteto-mode`, `/architect`, `/interrogate`, …). |
| **Noodle** | The loop that decides *when* work runs and executes it in isolated worktrees. |

Design choices worth knowing:

- **Handoffs between agents happen inside agentroom or through the Noodle backlog, not bot-to-bot.**
  Telegram's bot-to-bot mode stays off, so bots can never reply to each other in a loop.
- **One program, three bots.** Only the Product bot reads the group. Each bot also receives taps on
  buttons it sent (Telegram delivers a button tap only to the bot that sent the message).
- **Many repos.** Every direct subfolder of `workspace_root` is a project. You switch with `/use`.
- **Roles are config.** Product, Engineer and QA are the shipped roles; add more in `config.yaml`
  (see [8.5](#85-adding-a-role)).

---

## 1. Prerequisites

On the VM:

- Linux with `git`, `go` (1.21+; it downloads the 1.26.0 toolchain `go.mod` asks for), `jq`
- **Claude Code** installed and signed in as the same Linux user that will run agentroom
  (run `claude` once interactively to log in). If you keep several accounts in separate config
  folders, agentroom uses the one in its `CLAUDE_CONFIG_DIR` (see [10.3](#103-which-claude-account))
- `bubblewrap` and `socat` (`sudo apt-get install bubblewrap socat`). A turn that one agent hands
  another runs its shell commands in Claude Code's sandbox, and fails without them (see 11)
- Optional: `gh` (GitHub CLI) if you use GitHub Issues as the backlog

On your phone/desktop: Telegram.

---

## 2. Create the Telegram bots

In **@BotFather**, repeat for **each** of the three bots (e.g. `team_pm_bot`, `team_eng_bot`, `team_qa_bot`):

1. `/newbot` → display name (e.g. "PM") → username (must end in `bot`) → **copy the token**.
2. `/mybots` → the bot → **Bot Settings → Allow Groups → Enabled** (default, but check).
3. Optional: `/setuserpic` so the three are easy to tell apart.

**Product (PM) bot only:**

4. `/setprivacy` → PM bot → **Disable**.
   Do this *before* adding it to the group. If it's already in a group, remove and re-add it —
   the change only applies when the bot joins.
5. Optional: `/setcommands` → PM bot → paste:
   ```
   projects - list projects
   use - switch project
   where - show active project
   new - create a project
   noodle - start or stop the Noodle loop
   pm - talk to product
   eng - talk to engineer
   qa - talk to QA
   reset - fresh session for an agent
   ```

**All bots:** leave **Bot-to-Bot Communication Mode off**.

Check every token:

```sh
export TG_PRODUCT_TOKEN='123456789:AAH...'     # single quotes, no spaces
curl -s "https://api.telegram.org/bot${TG_PRODUCT_TOKEN}/getMe"
```

`{"ok":true,...}` = good · `401` = wrong token · `404` = malformed URL (missing `bot` prefix,
leftover `<…>` placeholder, extra slash or whitespace).

> Keep tokens secret. If one leaks: BotFather → `/revoke`, then update your env file.

---

## 3. Create the group and get IDs

1. Create a group; add yourself and all three bots.
2. **Topics are optional, and give each project a topic of its own.** Turn them on in the
   group's settings and agentroom creates a topic named after each project the first time it
   posts for it. That project's plan and review cards, QA reports and outbox posts go there.
   A message you write in a project's topic is about that project, so you need no `#project`
   or `/use` there. Without Topics everything stays in one chat, tagged `[project]`.
   You can also make a project's topic yourself. Name it after the project (case, spaces,
   dashes and underscores don't matter) and the first message in it links it. For any other
   name, send `/use <project>` in the topic. `/where` in a topic says which project it is.
3. Make the **PM bot an admin**. With Topics on, give it the **Manage topics** right too, or
   it can't create the project topics. It then says so once in General and posts there until
   it can.
4. **Only now**, send a test message in the group and fetch updates
   (agentroom must *not* be running, or it will consume them):
   ```sh
   curl -s "https://api.telegram.org/bot${TG_PRODUCT_TOKEN}/getUpdates" | jq '.result[-1].message | {chat: .chat.id, me: .from.id}'
   ```
5. Note:
   - `chat` → **chat_id** (supergroups start with `-100…`)
   - `me` → your **numeric user ID** for `allowed_users`

> Some group setting changes (granting admin rights, history visibility) upgrade a group to a
> supergroup and **change its ID**. Fetch the ID after the group is fully set up; re-check if you
> change settings later.

---

## 4. Prepare the VM

### 4.1 pstack as a Claude Code plugin (for agentroom's chat agents)

Inside `claude`:

```
/plugin marketplace add michael-denyer/pstack-claude
/plugin install pstack@pstack-claude
```

### 4.2 pstack for Noodle's agents

Nothing to do: `setup-workspace.sh` (step 5) links the plugin installed in 4.1 into the
workspace as `.shared-pstack`, and each project's `.noodle.toml` lists that link.

### 4.3 Noodle

```sh
# Linux
curl -Lo noodle https://github.com/poteto/noodle/releases/latest/download/noodle-linux-amd64
chmod +x noodle && sudo mv noodle /usr/local/bin/
noodle --help
```

(Per-project setup comes in step 6.)

---

## 5. Set up the workspace

```sh
~/agentroom/scripts/setup-workspace.sh ~/workspace     # or no argument: workspace_root from config.yaml
```

(`~/agentroom` comes from step 8 — run this after installing it.) It is safe to rerun, and
you should rerun it after updating agentroom or the pstack plugin: it brings every shared file
to the repo's version and reports what it added, updated or left alone.

If agentroom has no `config.yaml` yet, the first run also writes one (see 8.3). An existing
`config.yaml` is never touched.

```
/home/you/workspace/
├── .shared-skills/            ← shared by all projects (dot-folders are hidden from /projects)
│   ├── telegram-post/SKILL.md
│   ├── schedule/SKILL.md
│   ├── execute/SKILL.md
│   └── qa/SKILL.md
├── .shared-adapters/          ← Noodle backlog adapters, backlog-bundle, a link to agentroom
├── .shared-pstack ->          ← link to the newest installed pstack plugin's skills
├── .backlog/                  ← every project's backlog (6.3), in the workspace's git repo
│   ├── items/0012-presign-put/
│   │   ├── item.yaml          ← number, title, kind, size, approved, projects and their builds
│   │   ├── plan.md            ← Product's plan
│   │   ├── trd.md, tsd.md     ← the engineer's tech spec
│   ├── specs/s3gate.md        ← each project's spec
│   └── next-id
├── .gitignore                 ← the workspace repo holds .backlog/ only
├── s3gate/                    ← a project: its code and its Noodle setup, nothing else
│   ├── .noodle.toml
│   └── .agents/skills/        ← optional project skills; they override shared ones
└── kebun-binatang/
    └── …
```

- `telegram-post` — lets Noodle agents post to the group via the outbox.
- `schedule` — turns the project's approved items into orders whose ID is the item number;
  build stage then `qa`. Items it can't schedule are posted to the group once.
- `execute` — the build stage: reads the project's spec and the item's plan, follows pstack's
  poteto-mode playbook in the order's worktree, verifies with the spec's commands, commits,
  folds the commits into one with `backlog-bundle`, and posts start/finish to the group as
  Engineer.
- `qa` — runs the spec's build, lint and test commands plus the project's own verification
  skills against the acceptance criteria, and posts the verdict as text. Approve/Reject is on the review card for the held stage.
- `.shared-adapters/` — let Noodle read each project's items from the workspace backlog and
  mark finished ones built, and let the build stage land an item as one commit (see 6.2).
  They run `agentroom backlog …`: the agentroom binary linked beside them, else the one on PATH.
- `.shared-pstack` — pstack's skills live under a versioned folder that moves on every plugin
  update; projects point at this link instead. Set `PSTACK_SKILLS=<dir>` to choose one.

Full text of each skill: `skills/<name>/SKILL.md` in agentroom.

---

## 6. Set up each project

```sh
~/agentroom/scripts/setup-project.sh s3gate         # a folder under workspace_root, or a path
```

Safe to rerun. It only adds what's missing. A project holds its code and its Noodle setup,
nothing else: its backlog, plans, TRDs, TSDs and spec are in the workspace backlog (6.3).

- `git init` if needed;
- `.agentroom/`, `.noodle/` and `.worktrees` in `.gitignore`. Without `.worktrees`, Noodle
  adds a line to `.gitignore` on a project's first build, and that change can block its merge;
- `.noodle.toml` (6.2) if there is none. If there is one, it only appends the backlog adapter
  block when missing, and warns about anything else it won't change;
- warnings for a project `schedule` skill that would override the shared one, and for the old
  per-project backlog files (`docs/todos.md`, `.agentroom/backlog/todos.md`, a root `todos.md`);
- a check with the real tools: how many items `backlog-sync` reads, and which `schedule`,
  `execute` and `qa` skills Noodle resolves.

Then write the project's spec, `.backlog/specs/s3gate.md` (6.4), and in Telegram: `/use s3gate`,
`/noodle start`.

A workspace whose projects still have their own backlogs (`docs/todos.md` and
`.agentroom/backlog/`) moves them all at once with `agentroom backlog migrate` (6.5).

### 6.1 Existing Noodle projects

Noodle's own installer (its `INSTALL.md`) isn't needed: the shared skills replace the
`schedule` and `execute` it would generate. If a project already went through it, run
`setup-project.sh` anyway and follow its warnings:

- delete `.agents/skills/schedule/`: project skills win over shared ones, and the shared
  `schedule` is the one that uses item numbers as order IDs;
- delete the root `todos.md` and `adapters/`; the backlog is the workspace's `.backlog/`;
- add `"/home/you/workspace/.shared-skills"` and `"/home/you/workspace/.shared-pstack"` to
  `[skills] paths`, after `".agents/skills"`.

A project-specific `.agents/skills/execute/` is fine; it replaces the shared one for that repo.

### 6.2 `.noodle.toml`

What `setup-project.sh` writes (paths filled in for your workspace; `--model` changes the model):

```toml
mode = "supervised"            # auto | supervised | manual — start supervised

[routing.defaults]
provider = "claude"
model = "claude-opus-5-5"

[skills]
# First match wins: project skills override the workspace's shared ones.
paths = [
  ".agents/skills",
  "/home/you/workspace/.shared-skills",
  "/home/you/workspace/.shared-pstack",
]

[concurrency]
max_concurrency = 2            # the scheduler keeps one slot for itself; 2 = one feature at a time

[runtime]
default = "process"            # see section 12

[server]
enabled = false                # Approve/Reject work from Telegram; no web UI needed

[review]
keep_branches = true           # Approve merges nothing: the work stays on the order's branch

[adapters.backlog]
skill = "backlog"

[adapters.backlog.scripts]     # Noodle runs these from the project root
sync = "/home/you/workspace/.shared-adapters/backlog-sync"
done = "/home/you/workspace/.shared-adapters/backlog-done"
add = "/home/you/workspace/.shared-adapters/backlog-add"     # required by Noodle, never called
edit = "/home/you/workspace/.shared-adapters/backlog-edit"   # required by Noodle, never called
```

`keep_branches` changes what review means. Each stage starts from the previous stage's branch,
so QA tests the build itself, and Noodle holds only the order's last stage, QA. Its review card
is QA's report with the branch and worktree that hold the work. Approve marks the item done
and records that branch as `kept:` in `item.yaml`; nothing is merged, so merge it yourself
before building anything that needs it. Reject deletes every stage's branch and worktree.
Without the line, Noodle holds each stage that changed code, its card shows the commits and
diff, and Approve merges it into the checked-out branch.

To keep the web UI instead, drop `[server]` or give each project a fixed `port` (4800, 4801, …):
every loop takes the first free port from 3000 to 3009 in start order, and your frontend dev
servers like 3000 too.

The backlog itself is the workspace's, not the project's: see 6.3.

Approve/Reject in Telegram talk to the loop directly, so the web UI is optional. If you keep
it, every loop starts its own UI on `127.0.0.1`, taking the first free port from 3000 to 3009
in start order. Give each project a fixed `port` (e.g. 4800, 4801, …) so it stays put and
doesn't collide with your frontend dev servers, which also like 3000.

Use **absolute paths**. Both Noodle and pstack ship skills with the same names (e.g. `unslop`);
the earlier path wins.

### 6.3 The workspace backlog

Every project's items, plans, TRDs, TSDs and specs live in one place, `<workspace>/.backlog/`,
and the workspace folder is a git repo that holds only that (`setup-workspace.sh` makes it one,
with a `.gitignore` that leaves projects and `.shared-*` out). Projects stay code only.

```
.backlog/
├── items/0012-presign-put/
│   ├── item.yaml     id, title, kind, size, approved, projects (each with done, its commit and
│   │                 the branch it must be built on, if any),
│   │                 prd, jira, tags, legacy (old numbers such as onboarding#11)
│   ├── plan.md       Product's: goal, story, acceptance criteria, ## Plan, ## Spec changes
│   ├── trd.md        the engineer's: requirements
│   └── tsd.md        the engineer's: design
├── specs/s3gate.md   each project's spec (6.4)
├── next-id           the next item's number
├── announced, specs-requested   agentroom's notes on plan cards (git-ignored)
```

Numbers are the workspace's: `#12` is one item whichever project builds it, and one item can be
built in several projects (`projects: [api, web]`). Each project's Noodle loop sees only its own
part, and the item is done once every project's build has landed.

`agentroom backlog` does all the writing, so no agent edits `item.yaml`:

| Command | Who runs it | What it does |
|---|---|---|
| `agentroom backlog new --project api[,web] --kind feature\|bug\|chore --size small\|medium\|large [--jira KEY] [--branch BRANCH] "title"` | Product, QA, you | files an item awaiting approval, prints its number and `plan.md` path, commits it. `--branch` names the branch it must be built on |
| `agentroom backlog sync [project]` | `backlog-sync` | the project's approved items as Noodle's JSON lines; `plan` is the absolute path of `plan.md`. An item whose branch isn't the one checked out is held back (Noodle cuts every worktree from the checked-out branch), with a note on stderr; `/todos` shows `⏸ waits for <branch>` |
| `agentroom backlog done <id>` | `backlog-done` | marks the item built in this project with its build commit, commits that and the project's spec. With no `feat(<id>)`/`fix(<id>)` commit or `Agentroom-Item: <id>` trailer on the checkout's branch, it leaves the item open and warns the chat; always exits 0 |
| `agentroom backlog bundle <id>` | the build stage | squashes the item's worktree branch into one `feat(12): title` commit with an `Agentroom-Item: 12` trailer |
| `agentroom backlog migrate [--dry-run] [--out dir]` | you, once | moves every project's old backlog in (6.5) |

Run from a project, the workspace and project come from where it runs; `--workspace` and
`--project` say otherwise. Approving a plan in Telegram sets `approved: true` and commits it.
Items awaiting approval are left out of sync, so Noodle never schedules a plan nobody approved
(see "Plan approval" in 11).

A build commit carries the item's number in its subject and trailer
(`git log --grep "Agentroom-Item: 12"` finds it in any project), and `item.yaml` records the
commit per project, so each side points at the other. No plan or backlog file goes into the
project's repo.

### 6.4 Project specs

`.backlog/specs/<project>.md` is the single source of truth agents read first: stack, rules,
interfaces, definition of done, and the **build, lint and test commands**. `execute` and `qa`
run exactly those commands, so list them under `## Commands`. Product proposes a spec change in
a plan's `## Spec changes` section; the build stage makes it at Finish, and `backlog done`
commits it with the item.

The shared `schedule` skill makes each order's `id` the backlog item number (`"12"`) and copies
the item's `plan` into the order's `plan`. The build stage and `backlog-done` both take the
order `id` as the item number, so any other ID leaves the item open. If a project needs its own
`schedule` skill, keep that
rule. (`backlog-done` ignores IDs it doesn't know, because a failing done command would break
Noodle's order completion.)

### 6.5 Moving per-project backlogs into the workspace

Before the workspace backlog, each project kept `docs/todos.md` (built), `.agentroom/backlog/`
(pending), `docs/features/` and `docs/spec.md`. Move them all at once:

1. Stop every loop (`/noodle stop <project>`) and let running builds finish: Noodle's orders
   carry the old numbers.
2. `scripts/setup-workspace.sh`: the workspace becomes the backlog's repo.
3. `agentroom backlog migrate --workspace ~/workspace --dry-run --out /tmp/mig` and read
   `/tmp/mig` and its report.
4. `agentroom backlog migrate --workspace ~/workspace`. Items are renumbered across the
   workspace (projects alphabetically, then by old number); each keeps its old number as
   `legacy: s3gate#12`, and `/plans s3gate#12` still finds it. Titles' `#N` references are
   rewritten, docs no item links go to `.backlog/refs/`, `docs/spec.md` becomes
   `specs/<project>.md`, and plan-card notes carry over. It commits once in the workspace repo.
5. Update `config.yaml`'s permissions from `config.example.yaml` (Product and the engineer write
   in `.backlog/items/`), restart agentroom, `/noodle start` each project.

Nothing in the projects is touched: their `docs/` stays as history, to delete when you like.

### 6.6 Taking items from Jira

The backlog is always its own item folders. A Jira source files issues there and hears when
they're built; turn it off and the items stay, as ordinary items. Set it up in
`.backlog/sources.yaml` (an example is `sources.example.yaml` in agentroom), and give agentroom
the account in its environment, never in a file the repo holds: `JIRA_USERNAME` (the email)
and `JIRA_API_TOKEN`, e.g. in the systemd unit's `EnvironmentFile`. Noodle's loops inherit
them, so a build's `backlog done` can report to Jira.

```yaml
jira:
  url: https://example.atlassian.net
  jql: project = GJ AND statusCategory != Done AND labels = agentroom
  projects_from: components            # or labels: the field that names the projects
  projects: {Onboarding: onboarding, "Doc Generator": Document-Generator-Service}
  kinds: {Task: chore}                 # unmapped: Bug is a bug, the rest features
  approved_status: Ready for Dev       # optional: this status approves the plan, as Approve does
  on_done: {transition: In Review, comment: true}
  pull_every: 15m                      # optional: else only /backlog pull
```

A pull (`/backlog pull`, the ⬇️ button, `pull_every`, or `agentroom backlog pull [--dry-run]`):

- files each issue the JQL finds as an item (`GJ-7: <summary>`, `jira: GJ-7`), awaiting
  approval unless its status is `approved_status`, with a `plan.md` that only links the issue.
  No plan card goes up until Product writes the plan; the pull's message says how to ask;
- updates the item already holding an issue's key: its title, kind and projects follow Jira,
  and Jira's status can approve it. It never touches a plan, TRD or TSD, never removes a
  project, and never takes an approval back;
- leaves out, and lists, issues none of whose components (or labels) is mapped, or mapped to a
  folder that isn't a project;
- commits what it changed, once. Pulling again changes nothing.

When a build lands (`backlog done`), agentroom comments it on the issue (`comment: true`), and
once every project's build has landed moves the issue through `transition` (a transition's
name or its target status). A Jira failure never fails Noodle's order: it's posted in the group
and the build stays done.

`/backlog` shows the source, its JQL and mapping and the last pull, with **⬇️ Pull now** and
**⏸ Turn off** / **▶️ Turn on**. On and off is `enabled:` in `sources.yaml`, committed, so the
history shows every switch. Off, nothing reads or writes Jira; on again, issues match their
items by key, so nothing is filed twice.

### 6.7 A project whose Noodle loop works straight from Jira

6.6 keeps Jira feeding the workspace backlog, so plan cards, Approve and the TRD/TSD step still
apply. A project can instead skip the backlog: its Noodle loop reads Jira itself, through the
`jira-sync` and `jira-done` adapters.

```sh
scripts/setup-project.sh onboarding --backlog jira       # switch to Jira
scripts/setup-project.sh onboarding --backlog markdown   # back to the workspace backlog
```

Either switches `.noodle.toml`'s `[adapters.backlog]` scripts; restart the loop after
(`/noodle stop`, `/noodle start`). A rerun without `--backlog` keeps the project's choice.

The adapters use the same `jira:` block of `.backlog/sources.yaml` and the same
`JIRA_USERNAME` / `JIRA_API_TOKEN`, which Noodle's loop inherits from agentroom.

- **sync** lists the issues the JQL finds that map to this project, as Noodle orders named by
  their keys (`GJ-7`). An open issue is listed only in `approved_status`: Jira's workflow is the
  approval here, so `jira-sync` refuses to run without one. Issues whose status category is
  done are listed as done. Each open order's plan is the issue's description, as Markdown, in
  `<project>/.agentroom/jira/GJ-7.md`.
- **done** comments the build on the issue and moves it through `on_done.transition`. A
  failure is posted in the group, and done still exits 0, so Noodle's order completes.
- With the source off (`/backlog off`), sync lists nothing and done tells Jira nothing.

What this project gives up: plan cards and Approve in Telegram, the engineer's TRD and TSD,
and the item history in `.backlog`. Write the acceptance criteria into the issue's description,
since that is the whole plan Noodle gets.

### 6.8 A project's own verification skill

Optional project-specific verification skill (example for a Go S3 service) —
`.agents/skills/s3-compat/SKILL.md` (no `schedule:` = agents call it when needed):

```markdown
---
name: s3-compat
description: Verify the service against real S3 clients. Use after changing any S3 operation.
---
1. Write or extend an integration test that starts the service with httptest and a temp-dir
   backend, then uses aws-sdk-go-v2 (BaseEndpoint = server URL, UsePathStyle = true).
2. Cover the happy path AND the S3 error code (status + Code the SDK recognizes).
3. Paste the commands you ran and their results into the commit message.
"Unit tests pass" alone does not count as verified.
```

---

## 7. Optional: GitHub Issues as the backlog

Skip this if the built-in backlog is fine. Adapters sync an external tracker into Noodle's backlog.

`scripts/noodle/sync` — prints one NDJSON item per open issue labeled `noodle`:

```sh
#!/usr/bin/env sh
set -e
gh issue list --label noodle --state open --limit 100 \
  --json number,title,body,labels,url |
jq -c '.[] | {
  id: (.number | tostring),
  title: .title,
  status: "open",
  tags: [.labels[].name],
  priority: (if any(.labels[]; .name=="p1") then 1
             elif any(.labels[]; .name=="p2") then 2 else 3 end),
  url: .url,
  body: (.body // "" | .[0:2000])
}'
```

`scripts/noodle/done` — called with the item ID when its order completes:

```sh
#!/usr/bin/env sh
# Noodle passes every finished order's ID, not only issue numbers, and a failing done command
# breaks Noodle's order completion. So close only numbers, and never fail.
case "$1" in '' | *[!0-9]*) exit 0 ;; esac
gh issue close "$1" --comment "✅ Completed by Noodle. See the merged commit for details." ||
  echo "done: could not close issue $1" >&2
```

```sh
chmod +x scripts/noodle/sync scripts/noodle/done
./scripts/noodle/sync | head        # must print JSON lines
```

Add to `.noodle.toml`:

```toml
[adapters.backlog]
skill = "backlog"

[adapters.backlog.scripts]
sync = "scripts/noodle/sync"
done = "scripts/noodle/done"
add = "/home/you/workspace/.shared-adapters/backlog-add"     # required by Noodle, never called
edit = "/home/you/workspace/.shared-adapters/backlog-edit"
```

If you use this, change Product to create issues instead of filing items with `agentroom backlog new`:

- `prompts/product.md`: *"Add it to the backlog by creating a GitHub issue with `gh issue create`,
  labeled `noodle` plus `feature` or `bug`, and `p1`/`p2` for priority. Put the plan in the
  body."*
- `config.yaml` → product `allowed_tools`: add `Bash(gh issue create:*)`.

---

## 8. Install and configure agentroom

### 8.1 Get the code onto the VM

Install a release. Pushing a `vX.Y.Z` tag (such as `v0.2.0`) runs
`.github/workflows/release.yml`, which tests and publishes one archive per platform (linux
amd64, macOS amd64 and arm64): the files git tracks plus a built `agentroom` binary. On the VM:

```sh
curl -fsSL https://raw.githubusercontent.com/darkroomid/agentroom/main/scripts/install.sh | bash
```

It picks the archive for the VM's CPU and unpacks it into `~/agentroom`, leaving `config.yaml`,
`.envrc` and state alone. Set `AGENTROOM_VERSION=v0.2.0` to pin a tag and `AGENTROOM_DIR` to
install elsewhere. For a private repo, set `GITHUB_TOKEN` and fetch the script with
`curl -fsSL -H "Authorization: Bearer $GITHUB_TOKEN" <url>`. Rerun it to upgrade.

To ship code you haven't released, build the installer on your machine, then paste it into the
VM terminal (recreates `agentroom/`):

```sh
cd agentroom && scripts/make-installer.sh     # writes ../install-agentroom.sh
```

It packs the files git tracks, so `config.yaml`, `.envrc` and runtime state stay behind.
Rebuild it after every change; an old installer ships old code. Or copy the folder directly:
`scp -r agentroom you@your-vm:~/`.

### 8.2 Dependencies

Dependencies are pinned in `go.mod` / `go.sum`. Check the build on the VM:

```sh
cd ~/agentroom
go test -race ./...
```

The tests drive the real code against a fake Telegram server and a fake `claude`, so they need
no tokens.

### 8.3 `config.yaml`

`setup-workspace.sh` writes it on first run, from `config.example.yaml`, with
`workspace_root` and `state_file` filled in. It leaves `chat_id: 0` and `allowed_users: []`,
and agentroom refuses to start until you fill both in, so a placeholder can't send it polling
the wrong group. Also set each agent's `username`. To keep the config elsewhere, set
`AGENTROOM_CONFIG=<file>` for the scripts and pass the same path to agentroom
(`go run . <file>`).

```yaml
chat_id: -1001234567890
allowed_users: [111111111]               # numeric IDs, not @usernames
workspace_root: /home/you/workspace      # every direct subfolder = a project
default_project: s3gate                  # optional
state_file: /home/you/.agentroom/state.json
listener: product                        # the bot with privacy mode OFF
default_agent: ""                        # "" = agents answer only when addressed
timeout_minutes: 20
# notify: off                          # the terminal pings when an agent replies in another
#                                       # room, or a card has buttons. On unless this says off
# claude_bin: /home/you/.local/bin/claude   # if `claude` isn't on PATH
# claude_config_dir: ~/.claude-personal     # Claude account per project, see 10.3
# project_claude_config_dir:
#   s3gate: ~/.claude-work

noodle_cmd: ["noodle", "start"]          # how /noodle start launches a loop in a project

agents:
  product:
    token_env: TG_PRODUCT_TOKEN
    username: team_pm_bot                # exact bot username, no @
    command: pm
    prompt_file: prompts/product.md
    add_dirs: ["/home/you/workspace/.backlog", "/home/you/workspace/.prds"]
    allowed_tools: "Read,Grep,Glob,Skill,Edit(//home/you/workspace/.backlog/items/**),Write(//home/you/workspace/.backlog/items/**),Bash(agentroom backlog new:*),Bash(noodle:*)"
  engineer:
    token_env: TG_ENGINEER_TOKEN
    username: team_eng_bot
    command: eng
    prompt_file: prompts/engineer.md
    allowed_tools: "Read,Grep,Glob,Skill,Bash(git log:*),Bash(git diff:*),Bash(git show:*),Bash(noodle status:*),Bash(noodle worktree list:*)"
  qa:
    # Allow the test commands of every stack in your workspace, e.g. Bash(cargo test:*),Bash(npm test:*)
    token_env: TG_QA_TOKEN
    username: team_qa_bot
    command: qa
    prompt_file: prompts/qa.md
    allowed_tools: "Read,Grep,Glob,Skill,Bash(go test:*),Bash(go vet:*),Bash(go build:*),Bash(git diff:*),Bash(git show:*),Bash(git rev-parse:*),Bash(ls -td:*),Bash(jq:*),Bash(noodle worktree list:*)"
```

agentroom refuses to start if `listener` or `default_agent` isn't an agent, or if two agents
share a `command` or `username` (case-insensitive), or a command clashes with a workspace
command (`/projects`, `/use`, `/where`, `/new`, `/noodle`, `/reset`).

With `frontend: tui` (10.4), agentroom doesn't need `chat_id`, `allowed_users`, `listener`, or
any agent's `token_env`. It ignores each agent's `username`, so you mention an agent by its
name.

### 8.4 Role prompts

`prompts/product.md`, `prompts/engineer.md`, `prompts/qa.md` ship with the code. Each is appended
to Claude's system prompt for that agent. `setup-workspace.sh` copies them into the workspace as
`.shared-prompts/`, and the config it writes points there. To change one, edit it in `prompts/`
and rerun `setup-workspace.sh`, which overwrites the workspace copies. A relative `prompt_file`
is read from the config file's folder, and agentroom won't start if one is missing.

### 8.5 Adding a role

A role is a config entry, a prompt file and a bot. No code changes.

1. BotFather: `/newbot`, copy the token. Leave privacy mode **on** (only the listener needs it
   off). Add the bot to the group; it doesn't need admin.
2. Add it under `agents:` in `config.yaml`. The key is the role's name:
   ```yaml
     devops:
       token_env: TG_DEVOPS_TOKEN
       username: team_ops_bot
       command: ops                     # /ops in chat
       prompt_file: prompts/devops.md
       allowed_tools: "Read,Grep,Glob,Skill,Bash(git log:*)"
   ```
3. Write `prompts/devops.md` in the shape of `prompts/engineer.md`: who it is, what it does when
   asked, what it never does.
4. Add the role to the first line of the other prompts, which list the team.
5. Export `TG_DEVOPS_TOKEN` (or add it to the service env file) and restart agentroom.

Optional: add `ops - talk to devops` to the listener's `/setcommands`, and add the name to the
`telegram-post` skill's description if Noodle stages should post as this role.

Keep new roles as advisors with read-only tools, and send real work through Product into the
Noodle backlog. A chat role that edits the repo works alongside Noodle's worktrees with nothing
coordinating the two. Approve/Reject replies always come from the `qa` role.

### 8.6 An agent on Grok

An agent runs on Claude Code unless it names another provider. `provider: grok` runs its turns
with xAI's Grok CLI (`grok`), in the same rooms, with the same chat and the same project folder:

```yaml
  engineer:
    provider: grok
    model: grok-4.6                      # optional; any agent's model, Claude's too
    prompt_file: prompts/engineer.md
    allowed_tools: "Read,Grep,Bash(git log:*)"
```

1. Install `grok` and sign in, with `grok login` or `XAI_API_KEY` in agentroom's environment.
   If `grok` isn't on agentroom's PATH, set `grok_bin:` at the top of `config.yaml`.
2. Restart agentroom. A typo in `provider:` stops it at startup and names the agent.

What differs from Claude:
- `allowed_tools` and `disallowed_tools` become Grok's `--allow` and `--deny` rules. Grok has
  rules only for `Bash`, `Edit`, `Write`, `Read`, `Grep` and `WebFetch`, so the other tools in
  the list are left out. `Bash(git log:*)` becomes `Bash(git log*)`.
- A turn another agent started gets only Grok's `read_file`, `grep` and `list_dir`, so it can't
  run commands, read-only ones included, or load a skill. On Claude, such a turn keeps its skills.
- Grok finds skills on its own, as Claude Code does: in `.grok/`, `.agents/` and `.claude/`
  under the project, its parent folders and your home folder, and in the plugins installed in
  `~/.claude`. It reads `~/.claude` even when `claude_config_dir` sends your Claude agents to
  another account, so what each provider finds on its own can differ. `grok inspect`, run in a
  project, lists what a Grok agent there finds. A project's own skills load only once Grok
  trusts its folder. To give an agent the same skills on both, list them (8.7).
- Agentroom's own skills don't depend on the agent's provider. The tech-spec skill comes inside
  the engineer's task, so a Grok engineer follows it too. `execute`, `qa` and `schedule` are
  Noodle's stages (6.2), run by the provider in `.noodle.toml`.
- The Claude account's `CLAUDE.md` and `rules/` (the account `claude_config_dir` names), the
  project's `CLAUDE.md` files and the agent's `add_dirs` go into Grok's system prompt, so a Grok
  agent follows the instructions a Claude agent does. Grok reads `~/.claude`'s itself, so they
  aren't sent twice.
- Each agent keeps one session per room per provider. After you switch an agent's provider, its
  next turn starts a new session from the room's recent messages.
- Noodle builds stay on the provider in each project's `.noodle.toml`, which offers only
  `claude` and `codex`.

### 8.7 An agent's skills

List an agent's skills in `config.yaml`, and it gets exactly those, whichever provider runs its
turns:

```yaml
skill_dirs:                    # where names are looked up, in order; the first match wins
  - ~/.claude-work/skills
  - plugin:pstack@cursor-plugins # a Claude plugin's skills, whatever version is installed
agents:
  engineer:
    skills: [principle-prove-it-works, principle-laziness-protocol]
```

A name is a skill's folder: `<dir>/<name>/SKILL.md`. A `plugin:<name>` entry is that plugin's
`skills` folder, as `claude_config_dir`'s Claude Code installed it for the user
(`plugins/installed_plugins.json`), so a plugin update needs no config change. When two
installed plugins share a name, as pstack from two marketplaces does, write
`plugin:<name>@<marketplace>`; startup names the choices. Each turn's system prompt lists the agent's
skills, one line each, with the description from the skill's frontmatter and the path of its
`SKILL.md`. The agent reads that file when a task matches, and follows it.

- A name found in no `skill_dirs` folder, a `SKILL.md` without a `description`, or a
  `skill_dirs` folder that doesn't exist stops agentroom at startup, naming the agent and the
  skill.
- Claude reads only the folders it is given, so it gets each skill's root as an `--add-dir`:
  the `skill_dirs` folder the skill was found in, or the plugin's own folder. A skill can then
  read its siblings and its plugin's files, as pstack's do. A read-only turn can read them, not
  write to them. Grok reads them as they are.
- Each skill costs one line in every turn's prompt, about 40 to 80 tokens.
- The skills each provider finds on its own (8.6) still load beside these. The listed ones are
  the ones you can count on.
- A skill edited while agentroom runs is read fresh at its next use. A skill added or renamed
  needs a restart, as other config changes do.

---

## 9. Agent permissions

Each agent runs `claude -p` with the **active project as its working directory**. Rules use
Claude Code's permission syntax in `allowed_tools` / `disallowed_tools`.

| Rule | Allows |
|---|---|
| `Edit(docs/**)` + `Write(docs/**)` | Edit existing + create new files under `docs/` (list both) |
| `Edit(docs/spec.md)` | One file |
| `Edit(//home/you/workspace/.backlog/items/**)` + `Write(…)` | The workspace backlog's items: all Product and the engineer write (with the folder in `add_dirs`) |
| `Bash(agentroom backlog new:*)` | Filing items (Product); agentroom puts itself on its agents' PATH |
| `Edit(src/**/*.go)` | Go files under `src/` |
| `Edit(//home/you/shared/**)` | Absolute path (note the **double slash**) |
| `Edit(~/notes/**)` | Path in your home folder |
| `Bash(go test:*)` | Commands starting with `go test` |

Path prefixes: `//path` absolute · `~/path` home · `/path` project root · `path` current folder.
`Edit(/home/you/…)` with one slash means *inside the project*, not your real home.

**Folders outside the project** need both `add_dirs` and an absolute rule:

```yaml
  product:
    add_dirs: ["/home/you/workspace/.shared-specs"]
    allowed_tools: "...,Edit(//home/you/workspace/.shared-specs/**),Write(//home/you/workspace/.shared-specs/**)"
```

**Block paths** (deny always wins over allow):

```yaml
    disallowed_tools: "Edit(docs/secrets/**),Write(docs/secrets/**)"
```

Limits:

- Headless agents can't ask for approval: **anything not allowed is refused**. If an agent says
  "permission denied", add the missing rule.
- `Edit(...)` rules don't restrict shell commands. A broad `Bash` rule could write anywhere —
  keep Bash rules narrow. For hard isolation, run agentroom as its own Linux user that can only
  write to `~/workspace`.
- These rules apply to the chat agents. Noodle's coding agents follow Noodle's settings.

### 9.1 Jira and Confluence (optional)

Confluence PRDs live as Markdown files in `<workspace_root>/.prds/`, one per page, and
Product reads Jira through an MCP server. With both set up, `/pm import PROJ-123` turns a Jira
issue and its sub-tasks into backlog items, with goals and acceptance criteria taken from the PRD.

Make an API token at <https://id.atlassian.com/manage-profile/security/api-tokens> with
**Create API token**, not "Create API token with scopes": a scoped token is refused on
`yourco.atlassian.net`, and `/prd` answers "Confluence refused the credentials". The username
is the email of that Atlassian account.

**PRDs.** agentroom fetches pages itself (no Claude call), so give it the credentials. Add them
to `~/.config/agentroom/env` (10.2) or export them before `go run`:

```sh
CONFLUENCE_URL=https://yourco.atlassian.net/wiki
CONFLUENCE_USERNAME=you@yourco.com
CONFLUENCE_API_TOKEN=<token>
```

| Command | Does |
|---|---|
| `/prd` | List the tracked PRDs with their Confluence version and last sync |
| `/prd add <page url or id>` | Fetch a page into `.prds/<id>-<title>.md` |
| `/prd sync [page]` | Refresh every PRD (or one); only pages whose version moved are rewritten |
| `/prd rm <page>` | Stop tracking a page and delete its file |

The files are the list: each one's front matter holds `confluence_id`, `title`, `url`,
`version` and `synced`. The page body comes from Confluence as Atlassian Document Format and is
converted to Markdown: headings, lists, task lists, tables, code, panels, expands and links
keep their shape; images become `[attachment: name]` and macros `[Confluence macro: key]`.
The mirror is read-only: sync overwrites local edits, so change the page in Confluence. A page
that fails to sync keeps its last good file.

Let the agents read the folder:

```yaml
  product:
    add_dirs: ["/home/you/workspace/.prds"]
```

**Jira.** Product reads issues through the
[mcp-atlassian](https://github.com/sooperset/mcp-atlassian) MCP server, read-only. Install
[uv](https://docs.astral.sh/uv/) on the VM (the server runs with `uvx`), then add the server to
the account the project runs on (10.3):

```sh
CLAUDE_CONFIG_DIR=~/.claude-work claude mcp add --scope user atlassian \
  -e JIRA_URL=https://yourco.atlassian.net \
  -e JIRA_USERNAME=you@yourco.com -e JIRA_API_TOKEN=<token> \
  -e CONFLUENCE_URL=https://yourco.atlassian.net/wiki \
  -e CONFLUENCE_USERNAME=you@yourco.com -e CONFLUENCE_API_TOKEN=<token> \
  -e READ_ONLY_MODE=true \
  -e ENABLED_TOOLS=jira_get_issue,jira_search,confluence_search \
  -- uvx mcp-atlassian
```

`READ_ONLY_MODE` turns off every write and `ENABLED_TOOLS` hides the server's other tools;
`confluence_search` lets Product find a PRD that isn't mirrored yet. The token ends up in that
account's `.claude.json`, so keep the folder private. To limit what the agents can see, add
`-e JIRA_PROJECTS_FILTER=PROJ`. Then allow the tools (Claude Code names them
`mcp__<server>__<tool>`):

```yaml
  product:
    allowed_tools: "...,mcp__atlassian__jira_get_issue,mcp__atlassian__jira_search,mcp__atlassian__confluence_search"
```

Check it: `CLAUDE_CONFIG_DIR=~/.claude-work claude mcp list` should show `atlassian`
connected. A turn one agent hands to another loads only the account's user settings (11), so
check that the server is there too before relying on it in a handoff.

---

## 10. Run it

### 10.1 First run (foreground)

```sh
cd ~/agentroom
export TG_PRODUCT_TOKEN='…' TG_ENGINEER_TOKEN='…' TG_QA_TOKEN='…'
go run . config.yaml
```

In the group: `/projects` (no Claude call) → then `/pm hello` (Claude call).

### 10.2 As a service (survives logout/reboot)

```sh
cd ~/agentroom && scripts/build.sh   # agentroom --version: the tag, or v0.0.0-<branch>.<sha>
mkdir -p ~/.config/agentroom ~/.config/systemd/user
cat > ~/.config/agentroom/env <<'EOF'
TG_PRODUCT_TOKEN=…
TG_ENGINEER_TOKEN=…
TG_QA_TOKEN=…
CLAUDE_CONFIG_DIR=/home/you/.claude-work   # absolute path; omit to use ~/.claude
EOF
chmod 600 ~/.config/agentroom/env
```

`~/.config/systemd/user/agentroom.service`:

```ini
[Unit]
Description=agentroom Telegram bots
After=network-online.target

[Service]
WorkingDirectory=%h/agentroom
EnvironmentFile=%h/.config/agentroom/env
Environment=PATH=%h/.local/bin:%h/go/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin
ExecStart=%h/agentroom/agentroom config.yaml
Restart=on-failure
# Stop only agentroom itself. The default (control-group) would also kill the Noodle loops it
# started, and their running builds; with this they keep running and are found again on start.
KillMode=process

[Install]
WantedBy=default.target
```

```sh
systemctl --user daemon-reload
systemctl --user enable --now agentroom
loginctl enable-linger $USER
journalctl --user -u agentroom -f
```

`PATH` must include where `claude` and `noodle` live (`which claude noodle`), or set `claude_bin`.

### 10.3 Which Claude account

Claude Code reads its login, settings and plugins from `CLAUDE_CONFIG_DIR` (default
`~/.claude`). Each project's chat agents and Noodle loop (and through it, Noodle's agents)
run on one account, picked in this order:

1. `project_claude_config_dir.<project>` in `config.yaml`
2. `claude_config_dir` in `config.yaml`
3. the `CLAUDE_CONFIG_DIR` agentroom itself was started with

```yaml
claude_config_dir: ~/.claude-personal      # every project not listed below
project_claude_config_dir:
  s3gate: ~/.claude-work                   # work repos on the work account
```

agentroom refuses to start if a listed folder doesn't exist, so a typo can't send agents to a
signed-out account. `/noodle start` says which account the loop runs on. When nothing is set in
`config.yaml`, set the variable where agentroom starts:

| How you run agentroom | Where to set it |
|---|---|
| Foreground shell | `export CLAUDE_CONFIG_DIR=$HOME/.claude-work` first, or in the project's `.envrc` |
| systemd service | `CLAUDE_CONFIG_DIR=/home/you/.claude-work` in `~/.config/agentroom/env` (no `$HOME` there) |

Check the account before starting: `CLAUDE_CONFIG_DIR=… claude auth status` should say
`"loggedIn": true`. That folder also needs pstack installed (4.1).

Noodle loops keep running across agentroom restarts with the account they started with. After
switching a project's account, `/noodle stop` and `/noodle start` it. Chat sessions belong to
an account, so each agent starts a fresh session there on its next message.

**Noodle on Codex.** A project's `.noodle.toml` picks the provider of Noodle's stages:
`[routing.defaults] provider = "codex"`, and a stage's `with` overrides it. agentroom only reads
that file and never writes it. `/noodle start` names the provider and account the loop runs on
(Claude when the file names none), and refuses to start if the file doesn't parse. Codex reads
its login from `CODEX_HOME` (default `~/.codex`), picked like Claude's account:

```yaml
codex_home: ~/.codex-personal              # every project not listed below
project_codex_home:
  s3gate: ~/.codex-work
```

The loop gets both accounts, so a stage routed with `with` to the other provider still runs on
the project's account.

### 10.4 In the terminal instead of Telegram

agentroom can show the team chat as a terminal UI. The agents, the commands in section 11,
Noodle loops and review cards work the same way.

1. Skip steps 2 and 3. You need no bots, tokens or group.
2. In `config.yaml`, set `frontend: tui`.
3. Build agentroom, then start it in a terminal at least 100 columns wide:

   ```sh
   go build -o ~/.local/bin/agentroom . && agentroom config.yaml
   ```

#### agentroom keeps running when the screen closes

With `frontend: tui`, agentroom runs in the background and the screen attaches to it. The first
`agentroom config.yaml` starts it, and the screen shows the room. Quitting the screen (q or
Ctrl+C), closing the terminal or losing the SSH connection leaves agentroom running. Its agents
finish their turns and post their replies. The next `agentroom config.yaml` shows them, below a
`new` rule. Several terminals can attach at once and show the same room.

| Command | What it does |
|---|---|
| `agentroom config.yaml` | Attaches a screen, and starts agentroom in the background first if it isn't running |
| `agentroom stop config.yaml` | Stops agentroom. Running turns are killed. It returns once agentroom has exited |
| `agentroom restart config.yaml` | Stops agentroom and starts the build you just made, in the background |
| `agentroom serve config.yaml` | Runs agentroom in the foreground with no screen, for a systemd unit |

agentroom in the background keeps the environment of the shell that started it, such as
`CONFLUENCE_URL` or `CLAUDE_CONFIG_DIR`. After changing it, or after building a new agentroom,
run `agentroom restart`. A screen from a different build than the agentroom it attaches to says
so in its status line. agentroom writes its log to `agentroom.log` next to `state_file`, and
screens attach at `agentroom.sock` there. Only your user can open the socket. A second agentroom
for the same `state_file` refuses to start (`agentroom.lock`).

To start agentroom at login instead, use the unit in 10.2 with
`ExecStart=%h/agentroom/agentroom serve config.yaml`, then attach with `agentroom config.yaml`.

The top line counts what needs a look, each in its rooms' colour: the agents at work in green,
the rooms waiting on you in orange and the unread messages in blue. A count of 0 is left out,
so with nothing going on the line only names the open room. Below it, the room list is on the
left and the open room is on the right, with the input line in its own box under it. The open
room's box has the room's name in its top border, then says where it works and whether Noodle
runs there. The bottom line lists the keys that work now. On a narrow terminal it leaves out
the least used ones, and below 110 columns the room list narrows to 20 columns, cutting long
names with `…`.

The room list has a box for each of its three sections:

- **BOTS** holds a private chat with each agent. Only that agent answers there, and it hands
  off to nobody.
- **GROUPS** holds the groups you make. Only a group's members answer there and take
  handoffs. As in a project's room, the member you mention answers, or `default_agent` if it
  is a member. A message that names no member gets no answer; it is just said to the room,
  and the next member you ask reads it.
- **PROJECTS** holds a room per project. A project's room works like a topic in a group with
  Topics on. A message you type there is about that project, and so is a command such as
  `/todos` or `/noodle`. A `#project` tag moves one message to another project.

A private chat or a group works in `workspace_root` until you pick a project for it. Type
`/use <project>` there, and its agents run Claude in that project's folder, with its outbox
and its Claude account. Its commands then act on that project. A bare `/use` takes it back to
`workspace_root`. A `#project` tag doesn't move it. When its project changes, its agents start
fresh Claude sessions, because a session belongs to a folder. Its transcript stays.

Each private chat and group keeps its own transcript and its own Claude session per agent.
Nothing said there reaches a project's room, and nothing said in a project's room reaches it.

The terminal UI has no active project. The header says where the open room works, such as
`works in kebun` or `works in the workspace`. In a private chat or a group with no project, a
command that needs one, such as `/noodle`, answers `No project here`. In a project's room,
`/use` changes nothing.

The header's third line is about Noodle in the room's project. `noodle: running · since 14:02`
is green, and `noodle: stopped` is dim. After it, `b stop` or `b start` says what b does. In a
room that works in the workspace, the line is blank, so the header is as tall in every room.

The open room reads like a chat app. Each message sits in a bubble with its sender and time
in the bubble's top border. Your messages are on the right. The agents' and agentroom's
messages are on the left, with their buttons under the bubble. A message that follows its
sender's previous one within three minutes drops the sender and the time. An agent's error,
`⚠ I hit an error: …`, has a red border.

When you open a room with unread messages, a dim `── new ──` rule sits over the first of them,
and it stays there while the room is open.

Enter sends what you wrote. Ctrl+Enter, the key the key bar names, starts a new line in the
same message, and the input's box grows with it, up to six rows. Most terminals send Shift+Enter
and Ctrl+Enter as a plain Enter, which sends, so have the terminal send Alt+Enter for them (see
The terminal UI under Troubleshooting). Ctrl+J and Alt+Enter start a new line in any terminal.
A pasted text keeps its lines.

Each bubble's bottom border ends in three icons, `↩  📋  ✕`. A click on the rest of a message
does nothing, so selecting its text never starts a reply.

- **↩** replies to the message, as in Telegram (below).
- **📋** copies all its text as it was sent, Markdown and all, as a right-click does.
- **✕** deletes it. It asks `Delete engineer's message? y/n` on the status line. y takes the message out of
  the room and out of the transcript, so a restart doesn't bring it back and no agent reads it
  again. An agent that already read it still has it in its Claude session.

Click ↩ under a message to reply to it. The input line opens with
`↩ engineer: <its first line>` in its top border. Enter sends the reply, and Esc drops the
reply but keeps what you wrote. A reply to an agent's message goes to that agent (see Replies
and handoffs). Your bubble starts with the line it replies to. The mouse wheel scrolls the
room, or the panel while one is open.

To copy part of what the room shows, drag over it with the mouse, then press y. The text you
drag over is reversed. y copies it to the clipboard without the bubbles' borders, and the
status line says `📋 Copied 3 lines`. Esc or another click drops the selection. A drag that
starts while you write leaves the input line as Esc does, and keeps what you wrote. Right-click
a message to copy all its text as it was sent, Markdown and all. The status line then says
`📋 Copied engineer's message`.

A copy goes through the terminal as an OSC 52 sequence, which WezTerm and Windows Terminal
take. To have the terminal select text instead, bubble borders and all, hold Shift as you
drag. WezTerm and Windows Terminal then select text rather than send the mouse events to
agentroom.

The rest works with the mouse too. Click a room in the room list to open it and go into it. A
click on a button taps it as Tab and Enter would, so a tap that can't be undone still asks y/n.
In the panel, a click taps its buttons, and one on `x close` closes it.

An agent's Markdown keeps its line breaks, as in Telegram. A code block keeps its lines
whole: the language shows dim above it, the code is coloured, and a line too wide for the
bubble is cut with `…`. Lines laid out in columns, such as a diffstat, show as code so the
columns line up. A ```` ```mermaid ```` flowchart, sequence diagram or ER diagram is drawn
as boxes and arrows. Any other diagram shows as its source, under `mermaid: shown as source`.

In a project's room, an answer appears next to the message it answers. Outside its project's
room, its bubble's top border names the project, such as `[project]`. A post that answers
nothing, such as a plan card or a QA verdict, goes to its project's room. A message that
belongs to no room, such as the key help, goes to the open room.

A command that changes a setting, or starts or stops Noodle, isn't conversation: `/group`,
`/invite`, `/remove`, `/rename`, `/ungroup`, `/use`, `/reset`, `/routine`, `/new`, `/noodle` and `/prd add`,
`sync` or `rm`, typed or
sent from a key's prompt. Neither the line nor its answer shows in a room. The answer shows on
the status line above the input for 6 seconds, or for 10 when it is an error, a usage line or
a refusal. A tap's short answer and a key's hint show there too. A group with no members shows
`Nobody here yet. i invites agents.` in its room. A message you type there stays in the room
and the transcript, and the status line says the same. Answers from agentroom itself, such as
`/backlog`, are labelled `agentroom`. In Telegram, the listener bot still replies to every
command.

#### The panel

A command that shows a list, a plan, where the room works or the keys isn't conversation
either: `/todos`, `/plans`, `/projects`, `/members`, `/where`, `/prd`, `/routines` and `/menu`, typed or sent with
t, p, a, m, w, c or ?. `/memory` is typed. `/prd add`, `/prd sync` and `/prd rm` answer on the status line, an error such as `❌ set CONFLUENCE_URL …` included.
Its answer opens a panel, and neither the line nor the answer shows in a room. The panel's top
border names what it shows, such as `todos · kebun`, `plans · workspace`, `plan #3`,
`plan #3 docs`, `members · core`, `where · kebun`, `PRDs`, `keys`, `routines` or `memory · product`, then `x close`. The next such command replaces the panel.

From 140 columns, the panel sits to the right of the room's box and takes 40% of the space
right of the room list. On a narrower terminal, the panel sits over the room's box, as tall
as what it shows and at most half the height, and the room keeps the rest: you can still read
and write in the room, and click its messages. x closes the panel, from the room list or from a room. Esc still goes back one
step, and the panel stays open.

While the panel is open, it has the keys. ↑ ↓, j k, PgUp and PgDn scroll it, and Tab chooses its
buttons. The buttons stay in sight under a rule while the text scrolls. To choose the buttons of
the room's messages, close the panel first.

Shift+tab gives the keys to the room. The panel stays open. The room's box turns pink. ↑ ↓, j k,
PgUp and PgDn scroll its messages, and the room's keys work, such as t, p and Enter. Shift+tab
again gives the keys back to the panel. A list then chooses its items again. A click on the
room's messages gives the keys to the room. A click on the panel's empty space gives them back.

`/todos`, `/plans` and `/plans 3` list what you can open, one to a line, and the list takes the
keys when t or p opens it: ↑ ↓ choose (the chosen line is marked `›`), Enter opens it, Esc goes
back. Space writes a new chat in the room, and the panel stays open. ↩ on a message replies to
that message. An item, in `/todos` or `/plans`, opens `/plans 3`: the plan's steps, then its documents
(`📄 Plan`, `📐 TRD`, `📐 TSD`, the ones written), then `✅ Approve plan` and `✏️ Change` under
the rule while it waits for approval. Enter on a document opens its file in your editor:
`$VISUAL`, else `$EDITOR`, else nvim, vim or vi. agentroom steps aside while it runs and comes
back to the same list when you quit it. ↓ past the documents reaches the buttons. Esc goes back to
the list you came from, its item still chosen; from the first list it gives the keys back to the
room, so Enter writes again. A click on a line opens it too.

A tap's outcome stays in the room as history. Approve posts `✅ Plan #3 approved by …`, and
Change posts `✏️ … wants changes to plan #3` into the project's room and its transcript, as in
Telegram. Then the panel runs its command again and shows how things stand. A tap that opens
another panel, such as a plan's Docs, replaces the panel instead.

| Panel | Its buttons do |
|---|---|
| `/todos` | Lists the items by stage; an item opens `/plans 3` |
| `/plans` | Lists every plan, the ones waiting for approval first; an approved or done one says so on its line. One opens `/plans 3` |
| `/plans 3`, `/plans detail 3` | Lists the documents to open in your editor. `✅ Approve plan` and `✏️ Change` decide, with their line in the room. `📄 Docs` shows the plan, TRD and TSD whole in the panel (Esc comes back to the plan, then to the list), `📐 Write spec` asks the engineer for them (a message in the room), `🚫 Cancel` drops the item after asking, `↩️ Uncancel` brings it back |
| `/projects` | `▶ kebun` sits under that project and sends `/use kebun`, which answers on the status line. The panel then marks where the room works |
| `/prd` | `🔄 Checkout v2` sits under that page and syncs it. `🗑 Checkout v2` sits under that page and asks `Stop tracking PRD 111? … y/n` on the status line. Their outcome shows on the status line, and the panel then lists the PRDs as they stand |
| `/members` | `➖ @engineer` asks `Remove engineer from this group? y/n` on the status line. y removes the member, a notice, and the panel lists who is left |
| `/where` | `🧹 Reset product` asks y/n on the status line. y gives the agent a fresh session in the room |

`/plans detail 3` shows the plan, TRD and TSD whole in the panel, instead of the HTML files it
sends in Telegram. A plan shown in the panel isn't a message, so it doesn't count as announced.

A plan waiting for approval is announced in its room as one line with no buttons, such as
`📋 Plan #3 Return IDs waits for approval · /plans 3 opens it`. You approve or change it in the
panel, so the room never keeps a card whose buttons have gone stale. Telegram still gets the
whole card with its buttons.
The room still gets the plan's card when Product writes it, and again when Product revises it
after a Change.

A panel about the open room closes when another room opens: a group's members, where the room
works, and a project's backlog or waiting plans. `/projects`, a plan, and the workspace's backlog stay open. Outside a
group, `/members` and m answer on the status line.

A tap that can't be undone asks on the status line, as d does before it deletes a group:
removing a member, resetting an agent's session, stopping Noodle and removing a PRD. y does it,
and any other key cancels.

#### Noodle

In a room that works in a project, b asks on the status line: `Start Noodle for kebun? y/n`, or
`Stop Noodle for kebun? y/n` while it runs. y sends `/noodle start` or `/noodle stop`, and its
answer, such as the log's path, shows on the status line. Any other key cancels. In a room
with no project, b says `No project here. /use <name> picks one.` Typed `/noodle` shows whether Noodle runs, on the
status line. In Telegram, `/noodle` still answers with a Start or Stop button.

Each room's row starts with a mark that says what the room is doing:

| Mark | The room |
|---|---|
| Green dot, pulsing | An agent's turn runs there. A private chat shows it while its bot works anywhere |
| Orange `?` | Waits on you: its newest message has buttons you haven't tapped |
| Blue dot | Has messages that came since you last opened it |
| Grey ring | Has nothing new |

The column on the right of a row counts the messages that came since you last opened the
room, and the room's name is bold. With none, the column says how long ago the room's newest
message came, such as `now`, `17s`, `6m`, `3h` or `2d`. Your own messages don't count. 🍜 marks a
running Noodle loop.

Each room starts with its transcript, so a restart keeps the conversation, and a reply keeps
its `↩` line. A room shows its
newest 500 messages.

#### Keys

The screen starts in the room list, where single keys act on the rooms. ↑ and ↓ show each
room as you pass it. Enter goes into the open room, and there single keys act in that room.
In a room, Enter takes you to the input line and Tab takes you to the room's buttons. Esc
goes back one step.

The box that has the keys is pink. In the room list, the open room's row is reversed. In a
room, the room's box is pink and the open room's row underlines its name. While the panel has
the keys, the panel's box is pink instead. Shift+tab gives the keys to the room, and the room's
box is pink.

| Key in the room list | Does |
|---|---|
| ↑ ↓, j k | Show the room above or below |
| Enter | Go into the open room |
| f | Find a room. The input line asks `find room ›`. The list keeps the rooms whose names contain what you type. ↑ ↓ or j k move the mark. Enter opens that room. Esc clears the filter |
| n | Make a group. The input line asks `new group ›` for its name, then its agents |
| e | In a group, rename it. The input line asks `rename <group> ›` for the new name |
| d | In a group, delete it. y confirms, and any other key keeps the group |
| x | Close the panel |
| r | Read the project folders again and redraw the screen |
| ? | Show the keys in the panel. ? again closes it |
| q | Close the screen. agentroom keeps running |

In the room list, a key that works in a room, such as w or Tab, sends nothing. The line above
the input says `Press Enter to go into the room first.`

| Key in a room | Does |
|---|---|
| Enter | Write in the room |
| f | Find text in this room. The input line asks `find ›`. Enter lists the matches in the panel, newest first, one per message. Enter on a match scrolls that message into view. Esc closes the list and leaves the room where it was. A word in no message says so, and opens no panel |
| t, p, a, w, c, r | Show `/todos`, `/plans`, `/projects`, `/where`, `/prd` or `/routines` in the panel. The same key again closes it |
| b | Ask whether to start or stop Noodle for the room's project. y does it |
| s | Ask whether to stop the agent working in the room. y does it. `/stop <agent>` stops that agent |
| Tab | Choose a button. With the panel open, it highlights the panel's first button. Otherwise it highlights the first button of the newest message with buttons. With none, the line above the input says so |
| Shift+tab | With the panel open, give the keys to the room, or back to the panel. The panel stays open |
| o | Open the room's newest doc file with `xdg-open` or `open` |
| i | In a group, invite agents. The input line asks `invite to <group> ›` |
| m | In a group, show its members in the panel with `/members`. m again closes it |
| x | Close the panel |
| / | Write a command. The line starts with `/` |
| ↑ ↓, j k | Scroll one line. The panel scrolls while it has the keys, and the room scrolls while the room has them |
| y | Copy the text you dragged over. With none, the line above the input says how to select it |
| Esc | Drop the text you dragged over. With none, go back to the room list |
| ? | Show the keys in the panel. ? again closes it |
| q | Close the screen. agentroom keeps running |

In a room, a key of the room list, such as n or d, does nothing. The line above the input says
`Press Esc to go back to the room list first.`

n, i and e open the input line with a label, such as `invite to core ›`. Backspace can't delete
the label, and the line holds only what you type. Enter sends the command with your line, and
Esc cancels it. Either way, you go back to where you pressed the key.

f opens a labeled line too. On the room list it filters the rooms. In a room it searches that
room. Enter does not send what you typed as a message.

In the invite prompt, the list of agents opens at once and leaves out the group's members.
Type the start of an agent's handle or name, with or without `@`, to narrow it. Tab and Shift+Tab
move the highlight down and up, and Enter puts `@handle ` in the line, so one line can invite
several agents. The new group prompt lists
the agents after the group's name.

| Key while choosing a button | Does |
|---|---|
| ← →, h l | Highlight the button before or after, across the message's rows |
| Enter | Tap the highlighted button and go back to the room. A tap that can't be undone asks y/n first |
| ↑ ↓, k j | Highlight the first button of the older or newer message with buttons, and scroll to it. In the panel, of the row above or below |
| x | Close the panel and go back to the room |
| Esc | Go back to the room without tapping. q doesn't quit here |

The highlighted button is reversed. While you choose, the other messages' buttons are dim.

| Key on the input line | Does |
|---|---|
| Enter | Send the line |
| @ | List the agents whose handle or name starts with what you type next. In a group, its members come first. Enter puts the highlighted one in the line, Tab and ↓ move the highlight down, Shift+Tab and ↑ move it up, going round from one end of the list to the other, and Esc closes the list |
| Esc | Go back to the room |

| Key anywhere | Does |
|---|---|
| PgUp, PgDn | Scroll the panel while it's open, else the room |
| Ctrl+C | Close the screen. agentroom keeps running |

#### Groups

These commands make and change groups. They work only in the terminal UI.

| Command | Does |
|---|---|
| `/group <name> [agent …]` | Make a group and open it. In the group's own room, add agents to it |
| `/invite <agent> …` | In a group, add agents |
| `/remove <agent> …` | In a group, remove agents |
| `/members` | In a group, list its members and where it works, in the panel. A ➖ button removes a member after you press y |
| `/rename <group> <new name>` | Rename a group. Its transcript and sessions move with it |
| `/ungroup <group>` | Delete a group, its transcript and its sessions |

An agent is its name or its handle, with or without `@`: `product`, `@pm_bot` and `pm_bot` name
the same agent. Answers name agents by handle, such as `👥 core: @engineer, @qa.`

A group's name starts with a letter or a digit, followed by letters, digits, `.`, `_` or `-`.
agentroom doesn't rename or delete a group while an agent works in it.

Only a group's own room shows who its members are. `/members` takes no name and lists the group
you type it in. In another room, it answers `/members works in a group room.` `/group` with the
name of a group that exists, typed in another room, changes nothing. It answers `There is a
group core already. Open it to invite agents.`

Some things differ from Telegram:

- To address an agent, mention it by name (`@engineer`) or use its command (`/eng`). You can't
  reply to a message.
- `/use` picks the project of a private chat or a group, and `/where` says where the room
  works. Neither touches an active project.
- `/new <name>` opens the new project's room.
- `/plans detail` writes the HTML files to `<workspace>/.agentroom/view/` and shows their paths.
- A tap's short answer, such as "That section is gone", shows on the line above the input.
  So does the name of each agent at work.
- The log goes to `agentroom.log` next to `state_file`, so it doesn't draw over the screen.
- q in the room list or in a room, or Ctrl+C anywhere, closes the screen. agentroom keeps
  running, and its agents finish their turns. `agentroom stop` stops it. Noodle loops keep
  running either way.

---

## 11. Using it from Telegram

The commands work the same in the terminal UI (10.4), where t, p, b, a, w and c in the room list
stand in for the `/menu` keys.
There, `/use` picks a private chat's or a group's project instead of the active project.

### Commands

| Command | Does |
|---|---|
| `/menu` | Put the command keys at the bottom of the chat (see Buttons below) |
| `/projects` | List projects and which have Noodle running. ▶ marks the active project in Telegram and the room's project in the terminal UI |
| `/use <name>` | Switch active project. Inside a topic: link that topic to `<name>` |
| `/where` | Show the active project in Telegram and the room's project in the terminal UI's panel |
| `/new <name>` | Create folder + `git init`, switch to it |
| `/noodle start` · `/noodle stop [name]` | Run/stop the Noodle loop for a project |
| `/todos [name]` | The workspace backlog, or one project's, grouped as awaiting approval, queued, done and cancelled |
| `/plans [name]` | The plans waiting for approval, in the workspace or one project, each with Plan, Docs and Write spec buttons |
| `/plans <id>` | Show plan `<id>` at any stage; Approve/Change buttons only while it waits for approval. `<id>` is the workspace number, or an old one like `s3gate#12` |
| `/plans detail <id>` | Item `<id>`'s plan, TRD and TSD, each as an HTML file with a button per section that posts just that section; the Confluence PRDs they cite; Approve/Change while it waits |
| `/spec <id>` | The engineer writes, or redoes, item `<id>`'s TRD and TSD; a card already posted is posted again with them |
| `/cancel <id>` | Drop item `<id>`, awaiting approval or queued, without approving it: `cancelled: true` in its `item.yaml`, committed. It moves to Cancelled in `/todos` and Noodle stops seeing it. A plan card's `🚫 Cancel` does the same after asking. A project already built stays done |
| `/uncancel <id>` | Bring cancelled item `<id>` back where it was: awaiting approval, or queued if it was approved, which Noodle builds again. A cancelled plan's card has `↩️ Uncancel` |
| `/backlog [pull\|on\|off]` | The Jira source (6.6): its state with Pull now and Turn on/off buttons, or that action |
| `/pm …` · `/eng …` · `/qa …` | Talk to an agent about the active project (each agent's `command:` in `config.yaml`) |
| `#name` anywhere in a message | Target that project for this message only |
| `/reset <agent> …` | Fresh session for those agents (exact names) in the active project. The memory file stays. agentroom also does this itself once a session passes `session_max_tokens` (150k), and when the agent's system prompt changed (its prompt file, `skills:`, `add_dirs`; not its memory), since a resumed session, Claude's or Grok's, keeps the prompt it started with. A fresh session starts from the group's last 20 messages |
| `/routines` | Each routine, with its next run and its last result, and Pause or Resume, Run now and Delete |
| `/memory [agent]` | That agent's memory. With no name, a private chat shows its agent, and any other room shows every agent |
| `/skills [agent]` | Each agent's skills (8.7) and the provider that runs it: name, description and `SKILL.md` path, as every turn's index lists them. With no name, every agent |
| `/routine add <name> <agent> [#room] <trigger> -- <prompt>` | Add a routine in this room, or in `#room`. It does not run at the minute you add it. See Routines below |
| `/routine pause\|resume\|run\|delete <name>` | Pause, resume, run once, or delete a routine. Run now leaves a paused routine paused. Delete from a button asks first |
| `/attach <path> [text]` | Copy a local file into the room and send `[text]` with it. The agent's reply is the answer. A missing file, or one over 20 MB, is a notice |
| `/prd [add\|sync\|rm] [page]` | Mirror Confluence PRDs into `.prds/` (9.1) |

Each agent keeps a **separate session per project**; contexts never mix. Every agent message is
prefixed with `[project]`.

### Routines

A routine runs an agent on a schedule, or when a Noodle stage finishes or fails, or when a
GitHub check fails. You keep the list in `<workspace>/.agentroom/routines.yaml`. agentroom
keeps the last run in `.agentroom/routines-state.json` next to that file. Pause lives in the
yaml, so you can pause a routine by editing `paused`.

`/routines` opens the list in the panel. Each routine shows its next run and its last result,
and its Pause or Resume, Run now, and Delete sit under that routine. Each of those buttons
names its routine. Delete asks first. Typing
`/routine delete <name>` deletes it without asking.

Add one in the room you are in. `#room` names a project instead.

```
/routine add morning product 0 9 * * 1-5 -- what's waiting for approval
/routine add ci engineer #proj github main -- look at why
/routine add built engineer noodle failed execute -- the stage failed
```

The cron expression is five fields: minute, hour, day of month, month, day of week. `*` is
every value. Lists, ranges and steps work, as in `1,15`, `1-5` and `*/15`. Day 0 and day 7
are Sunday. When both the day of the month and the day of the week are restricted, a time
matches if either one does. Times use `timezone` in the file, an IANA name such as
`Asia/Jakarta`. Leave it out to use the machine's local zone. A bad name is reported, and
nothing runs.

A new routine does not run in the minute you add it. The next run is the next matching time
after that. The first time agentroom sees a stage, or the failures already on a branch, it
records them and does not run. The next change runs the routine once.

The reply starts with `🔁 <name>`, then the agent's text. A failed run posts one line,
`❌ routine <name>: …`, and the schedule stays. A routine does not start a second run while
its previous run is still going. The list then shows that the run was skipped.

A Noodle routine matches a stage that changes to `finished` or `failed`. Add the stage name,
such as `execute`, to match only that stage. In the file, `project` limits it to one project.
With no project, any project matches. A GitHub routine watches one branch of the room's
project through `gh`. If `gh` is missing or fails, agentroom writes a log line and does not
post about it every minute.

### Memory

Each agent has a memory file, `<workspace>/.agentroom/memory/<agent>.md`, one fact per line, at
most 200 lines. A turn reads it, including a turn another agent started. The file stays when
you `/reset` the agent, and when you remove the agent from config.

The agent writes it with `agentroom memory add "fact"`, `agentroom memory forget "text"`, or
`agentroom memory replace` with one argument per line. A writable turn is allowed to run those.
A read-only turn is not. When a writable turn changes the file, the room posts one line naming
the agent and what it saved, forgot, or rewrote.

`/memory` shows the file in the panel. In Telegram the same command posts it in the chat.

### Attachments

A photo or a document you send in Telegram is saved under
`<workspace>/.agentroom/inbox/<room>/`. The caption is the message. An `@mention` in it runs
that agent. Voice and video are ignored. `/attach <path> [text]` copies a file that is
already on the machine. In a project's room, a relative path starts in that project's
directory. In a private chat or a group, it starts in the workspace root. The text after the
path is the message.

The transcript records the file name and the full path. A later turn can read the file there,
including a turn another agent started. The bytes stay on disk. A file over 20 MB is not
saved. The room says so.

### Buttons

`/menu` (or `/start`) puts six keys at the bottom of the chat, in place of the phone keyboard
until you hide it with the keyboard icon in the message box:

```
[ 📋 Todos ]    [ 🗂 Plans ]  [ 🍜 Noodle ]
[ 📁 Projects ] [ 📍 Where ]  [ 📄 PRDs ]
```

A key sends its label, and agentroom runs the command it stands for, for the project of the
topic you're in (else the active one). The answers then carry buttons for what you'd type next:

| Answer | Buttons |
|---|---|
| Todos | `📄 #12` per item not built yet: its plan, TRD and TSD |
| Plans | per waiting plan: `📋 #12 Plan` (steps, Approve, Change), `📄 Docs`, `📐 Write spec` while it has none |
| A plan card | Approve, Change, `📄 Docs`, and `📐 Write spec` while it has none |
| Projects | `▶️ <name>` per project: switch to it, or in a topic link the topic |
| Noodle | `▶️ Start` or `⏹ Stop` |
| Where | `🧹 Reset <agent>` per agent |
| PRDs | `🔄 <page>`, `🗑 <page>` per page |

A button runs exactly the typed command (its data is `run:<project>:<token>`, such as
`run:s3gate:detail.12` for `/plans detail 12 s3gate`), so typing still works the same. Stop,
Reset and Remove ask "Sure?" first. Taps check the allowed users like messages do, and an old
button acts on things as they are now. Only `/new <name>` and `/prd add <url>` need typing.

### Long docs

An item's plan, TRD and TSD run to pages, so `/plans detail <id>` doesn't paste them into the
chat. It sends each as an `.html` file (tables, code and headings as a web page, light or dark
to match your phone; open it in Telegram or a browser), with a button per `##` section. The
plan's caption has the item's stage and links to the Confluence PRDs the three cite; the last
file carries Approve and Change while the plan waits. Tap the TSD's Design, say, and just that
section is posted below, formatted; a very long one stops after 3 messages and points at the
file. The file stays in your group; nothing is published elsewhere.
PRDs themselves aren't sent: their caption link opens the page in Confluence, titled from the
`.prds/` mirror. `AGENTROOM_WORKSPACE=<workspace> go test -run RealDocs -v ./...` renders every
item's docs in a workspace this way and lists their sections and PRDs.

### Formatting

Agents write Markdown, and agentroom shows it formatted: bold, italic, strikethrough, `code`,
code blocks, links, quotes and lists. Headings become bold lines, and tables become monospace
columns, since Telegram has neither. Relative links, such as a plan's path, show as
text. If Telegram ever refuses a formatted message, agentroom sends it again as the Markdown
it was written in, so nothing is lost. agentroom's own replies to commands stay plain text.
To check every message your group has seen converts cleanly:
`AGENTROOM_STATE=<workspace>/.agentroom/state.json go test -run RealMessages ./...`

### Replies and handoffs

- **A reply to an agent's message addresses that agent**, the same as an @mention. A command or
  an @mention in the reply wins over the reply target. A reply to a person's message reaches no
  agent, even with `default_agent` set. The agent sees the message you replied to, quoted.
  In a group with Topics on, Telegram marks each message in a topic as a reply to the topic's
  first message. agentroom ignores that mark, so a plain message in a topic goes to
  `default_agent`. An agent posts its answer in the topic of the message it replies to, so the
  answer and any handoff it starts stay in your topic. Posts that reply to no message (outbox
  posts, plan and review cards, results of an Approve tap) go to their project's topic.
- **In a project's topic, that project is the one you're working on.** Agents, `/todos`,
  `/plans`, `/noodle` and `/where` use it (outside a topic, `/todos` and `/plans` cover the
  whole workspace, and the others the active project); a `#project` tag still
  wins. agentroom keeps each project's topic in `.agentroom/state.json`. If you delete a topic
  it creates a new one on the next post; if you close one, posts for it go to General.
- **Agents can hand a question to each other.** When an agent's reply @mentions another agent's
  bot, agentroom runs that agent next, with the reply in its new messages. Telegram never shows
  one bot's messages to another, so agentroom passes them on itself. An agent that mentions
  itself starts nothing. A chain stops after 2 handoffs. Messages posted through the outbox
  hand off too. A file that an agent or Noodle writes there starts a new chain. A reply that
  agentroom retries through the outbox after a failed send still counts toward its chain's 2
  handoffs. A person's message starts a chain too. Within one chain, the same text from the same
  agent reaches a given agent at most once a minute, so two requests that lead to the same
  question both hand it off. The group gets at most 6 handoffs a minute.
- **A turn that another agent started is read-only.** For that turn agentroom keeps only these
  `allowed_tools` entries: `Read`, `Grep`, `Glob`, `Skill`, `WebSearch`, and the `Bash` rules for
  `git log`, `git diff`, `git show`, `git status`, `noodle status`, `noodle worktree list`,
  `go test` and `go vet`. `WebFetch` isn't kept: it could send data out in a URL the other
  agent's message wrote. A tool is kept only if the agent's own `allowed_tools` has it. It drops
  every other entry, including ones it doesn't recognize, and denies `Edit`,
  `Write` and `NotebookEdit`. If the request needs a change, the agent says that a person has
  to ask for it. The turn skips the project's settings files, so their allow rules don't apply.
  agentroom passes their deny rules and hooks to the turn itself.
- **A read-only turn's shell commands run in a sandbox** that can't write to the project or the
  agent's `add_dirs`. Checks still work: `go test` can write Go's build cache. A test that writes
  into the project fails, and so does `git diff --output=<file>`. The sandbox needs `bubblewrap`
  and `socat`. Without them the turn fails rather than run unsandboxed.
- **A read-only turn loads your account when its settings can't add tools.** If the account's
  `settings.json` has no allow rules, no `defaultMode` and no `sandbox` block, or doesn't exist, Claude Code loads
  the account's settings, skills, `CLAUDE.md` and rules as usual. Otherwise the turn skips the
  account's settings too, account skills don't load, and agentroom logs that. agentroom then
  passes the account's `settings.json` without its allow rules and permission mode, and adds
  the account's `CLAUDE.md` and `rules/*.md` to the system prompt. To get account skills on
  these turns, keep allow rules out of the account's `settings.json`.
- **A read-only turn gets the project's instruction files.** Claude Code loads them only with
  the project's settings, so agentroom adds them to the system prompt: `CLAUDE.md` in each
  parent folder, the project's `CLAUDE.md`, `.claude/CLAUDE.md` and `CLAUDE.local.md`, and each
  `.claude/rules/**/*.md` without `paths:` in its frontmatter. It follows `@path` imports in
  them the way Claude Code does, up to 5 deep. An `@mention` that names no file stays text.

### End-to-end example (illustrative)

```
You:      /use s3gate
PM bot:   📂 Now working on s3gate
You:      /noodle start
PM bot:   🍜 Noodle started for s3gate. Log: …/.agentroom/noodle.log

You:      /pm users need presigned PUT links too, max 10 minutes for the invoices bucket
Product:  [s3gate] Two questions: allow overwriting an existing key? Content-Type fixed at signing?
You:      no overwrite, content-type fixed
Product:  [s3gate] Added #12 Presigned PUT with TTL policy.
Engineer: [s3gate] Spec written: PUT presigned via the existing signer, TTL capped at 600 s.
          Open question: log the object key? It can hold customer names.
Product:  [s3gate] 📋 Plan for #12 Presigned PUT with TTL policy (.backlog/items/0012-presigned-put-with-ttl-policy/plan.md)
          1. Presign endpoint for PUT with TTL policy, with tests
          2. Reject overwrites and enforce Content-Type at upload
          📐 TRD ✓ · TSD ✓ · /plans detail 12 shows them
          Approve to let Noodle build it.
          [✅ Approve plan] [✏️ Change]
You:      tap ✅ Approve plan
Product:  [s3gate] ✅ Plan #12 approved by @you. Noodle picks it up on its next cycle.

Engineer: [s3gate] Starting #12 · playbook: Feature
Engineer: [s3gate] #12 committed. go test -race ✓ · s3-compat ✓ (PUT via raw http, 403 after expiry)
QA:       [s3gate] PASS · Presigned PUT (order 12). Criteria 6/6.
          [✅ Approve] [❌ Reject]
You:      tap ✅ Approve
QA:       [s3gate] ✅ 12 approved by @you. Noodle is merging it.

You:      /eng #kebun-binatang why do idle agents stay at their desk?
Engineer: [kebun-binatang] The idle timer resets on every heartbeat (src/state.rs:88) …
```

### Plan approval

Every item Product files gets a `## Plan` in its `plan.md`: 1 step for a small item, at most 4
for a large one, each a slice you can test, with no separate steps for tests, types or docs.
It's filed awaiting approval (`approved: false` in `item.yaml`), which keeps Noodle off it.

Before the plan goes up, the engineer writes its technical half with the tech-spec skill
(`skills/tech-spec/SKILL.md`, built into agentroom), as two files beside the plan in the item's
folder: `trd.md`, the TRD (performance, security and data, compatibility, dependencies,
observability), and `tsd.md`, the TSD (current state cited by file, design, data model, API
contracts, alternatives, risks and rollout, a test per criterion, open questions). The engineer
never edits the plan, and Product never edits these. All three stay in the workspace backlog.
You approve plan and design together, the build follows both, and QA checks the diff against
them. The card says `📐 TRD ✓ · TSD ✓`, or which is missing if the engineer couldn't write it;
`/spec <id>` asks again. Without an `engineer` agent in config.yaml, plans go up without one.
The engineer is asked once per plan (`.backlog/specs-requested`); Change asks again, since a
revised plan needs its spec redone.

Then agentroom posts the plan with **✅ Approve plan** and
**✏️ Change**. Approve sets `approved: true`, commits it in the workspace repo, and Noodle
schedules the item on its next cycle. Change
keeps it held; tell Product what to change (`/pm change plan 12: …`) and the revised plan is
posted again. Both buttons run inside agentroom and cost no tokens.

Lost a card, or asked Product to "show plan 12"? `/plans 12` posts that plan again: with its
buttons while it waits for approval, and marked approved or done, without buttons, after that.
Numbers are the workspace's, so no project is needed; an old project number from before the
move (`/plans s3gate#12`) finds the item too. `/plans` lists every plan waiting for approval,
`/plans s3gate` one project's, and `/todos` the whole backlog (inside a project's topic, that
project's).

How this keeps token use down:

- The plan is written in the same Product call that files the item, not in a planning session.
- Held items never reach Noodle's scheduler, so it spends nothing on them.
- The whole plan is one build session; each extra stage would re-read the project.
- QA's multi-model `/interrogate` review runs only for `~large` or `#risky` items.

### Going faster

After a few clean reviews: set `mode = "auto"` in `.noodle.toml` and raise `max_concurrency` above 2
for features that don't depend on each other.

---

## 12. Runtime: process vs sprites

| | `process` (default) | `sprites` |
|---|---|---|
| Where agents run | Your VM (child processes) | Isolated Fly.io cloud VMs |
| Setup | None | Sprites token + sprite name + GitHub token |
| Default `max_concurrent` | 4 | 50 |
| Isolation | Shares your VM | Each agent in its own VM |
| Cost | Claude usage | Claude usage + Fly.io billing |

```toml
[runtime]
default = "process"

[runtime.sprites]
token_env = "SPRITES_TOKEN"
sprite_name = "s3gate"
git_token_env = "GITHUB_TOKEN"
max_concurrent = 10
```

**Telegram impact:** agents in a sprite can't write to your VM's outbox, so their updates won't
reach Telegram. If you use sprites, run `execute` on sprites and **keep `qa` on `process`** (tell
the scheduler via your `schedule` skill) so QA's verdict and buttons still arrive. Sprites also
need the repo on GitHub and your toolchain installed inside the sprite.

Recommendation: stay on `process` until your VM is the bottleneck.

---

## 13. Troubleshooting

### agentroom won't start

| Symptom | Fix |
|---|---|
| `download go1.26 …: toolchain not available` | The `go` line in `go.mod` needs a patch number: `go 1.26.0`, not `go 1.26` |
| `env TG_… is empty` | Export tokens in the same shell/user (or use the service env file) |
| `env TG_… doesn't hold a bot token` | Copy the whole token from BotFather, `<bot id>:<secret>` |
| A handed-off turn fails with a sandbox error | Install `bubblewrap` and `socat` (step 1) |
| `workspace_root: no such file` | Create it or fix the path |
| `workspace_root is required` | Set `workspace_root` to the workspace folder |
| `chat_id is required for Telegram` | Fill in `chat_id` (step 3); `setup-workspace.sh` leaves it at 0. For the terminal UI, set `frontend: tui` (10.4) |
| `frontend "…": use telegram or tui` | Fix `frontend` in `config.yaml`, or remove it for Telegram |
| `allowed_users is empty` | Add your numeric Telegram user ID (step 3) |
| `listener "product" is not an agent` | `listener` must match a key under `agents:` |
| `default_agent "…" is not an agent` | Fix the name or set `default_agent: ""` |
| `agents X and Y both use /cmd` | Give each agent its own `command` and `username` |
| `bot …: unauthorized` | Wrong token — test with `getMe` |
| `Conflict: terminated by other getUpdates` | Another instance or a webhook — stop it / `deleteWebhook` |

### Bots are silent

- PM bot privacy mode: set **Disable**, then **remove and re-add** it to the group, re-admin.
- `chat_id` changed after a supergroup upgrade → re-fetch.
- `allowed_users` must be numeric IDs.
- With `default_agent: ""`, plain messages get no reply — use `/pm …` or `@bot`, or reply to the
  agent's message.
- A reply to a person's message reaches no agent, even with `default_agent` set.
- Try `/projects` first (it doesn't call Claude).

### Bot replies "⚠️ I couldn't answer. …"

The message says what Claude Code reported. The messages the turn was answering stay
pending, so the agent's next turn sees them.

- `usage limit is reached. It resets …` → the account's 5-hour or weekly limit; mention the
  agent again after the reset, or give the project another account (10.3).
- `Claude Code couldn't start` → set `claude_bin` or fix the service `PATH`.
- `Claude can't log in` → the account the project runs on isn't signed in. The message names
  its folder; run `CLAUDE_CONFIG_DIR=<folder> claude` and `/login`; see 10.3.
- `rate-limiting` or `having trouble` → Anthropic's API; it passes, try again later.
- `didn't finish within N minutes` → raise `timeout_minutes`, or ask for a smaller step.
- "permission denied" on a tool → add the rule to that agent's `allowed_tools`. A turn that
  another agent started drops write rules from `allowed_tools` (see 11).

### No Engineer/QA updates from Noodle

- Files in `<project>/.agentroom/outbox/` but nothing in Telegram → agentroom isn't running, or
  that bot isn't in the group. agentroom retries a message Telegram rejects every 2 seconds and
  holds the later ones back so order is kept.
- Files in `<project>/.agentroom/outbox/failed/` → the message was unreadable JSON, or Telegram
  kept rejecting it for 10 minutes. The reason is in agentroom's log. Move a file back into
  `outbox/` to retry it.
- No files → the agent didn't find `telegram-post` or `AGENTROOM_OUTBOX`. Check
  `.agentroom/noodle.log` and the `[skills] paths` in `.noodle.toml`.
- Using sprites → see section 12.

### Approve / Reject

A tap appends a `merge` or `reject` command to `<project>/.noodle/control.ndjson` (the same
file Noodle's web UI writes) and waits up to 60 s for Noodle's answer in
`control-ack.ndjson`. QA then posts the result.

- Nothing happens → your Telegram ID must be in `allowed_users`.
- `Noodle isn't running for …` → `/noodle start <project>`, then tap again.
- `no pending review for "…"` → already approved or rejected (a double tap lands here), or
  the order isn't waiting for review.
- `hasn't confirmed after 1m0s` → the loop is busy or stuck; check `noodle status` and
  `.agentroom/noodle.log`.

### Noodle

- Loops keep running when agentroom restarts, and agentroom finds them again through
  `<project>/.agentroom/noodle.pid`. Under the systemd unit in 10.2, stopping the service
  also stops the loops (systemd's default `KillMode` stops everything the service started).
- Fatal config diagnostics → check `.noodle.toml` against the configuration reference.
- Leftover worktrees → `noodle worktree list`, `noodle worktree prune`.
- Several loops each take a web UI port, 3000–3009 in start order (see 6.2). Past ten, or when
  something else holds those ports, `noodle.log` says `no available port` and the loop runs
  without a UI. Set `[server] enabled = false` or a fixed `port`.
- Running out of usage → lower `max_concurrency`, `/noodle stop` idle projects.

### The terminal UI

| Symptom | Fix |
|---|---|
| A letter does something other than type itself | The room list or a room has the keys, and there single keys act. In a room, press Enter to write. From the room list, press Enter twice |
| An agent in a private chat or a group doesn't know the project | Private chats and groups work in `workspace_root`. Name the project's folder in your message, or ask in the project's room |
| `/group` doesn't make a group in Telegram | Groups and private chats exist only in the terminal UI |
| The first keys you type vanish | At start, agentroom asks the terminal for its background colour. A terminal that never answers, such as some serial consoles, takes the first keys as the answer. Use a terminal emulator, or type again |
| Lines wrap and the screen breaks up | Widen the terminal to at least 100 columns |
| Shift+Enter or Ctrl+Enter sends instead of starting a new line | The terminal sends them as a plain Enter. Ctrl+J and Alt+Enter work in any terminal. To use Shift+Enter, have the terminal send Alt+Enter for it. In WezTerm, add `{ key = "Enter", mods = "SHIFT", action = wezterm.action.SendString("\x1b\r") }` to `config.keys`, and the same with `mods = "CTRL"` for Ctrl+Enter. In Windows Terminal, add an action `{ "command": { "action": "sendInput", "input": "\u001b\r" }, "keys": "shift+enter" }` |
| The status line says `📋 Copied` but nothing pastes | agentroom copies with an OSC 52 sequence. The terminal ignored the sequence, or a program between the terminal and agentroom, such as tmux, dropped it. WezTerm and Windows Terminal take OSC 52. To select the text in the terminal instead, hold Shift as you drag in WezTerm or Windows Terminal |
| Nothing shows in the screen when something fails | Read `agentroom.log` next to `state_file` |

---

## 14. Things to verify on your setup

These parts are reasonable assumptions that the docs didn't fully confirm:

1. **Environment inheritance** — that agents spawned by Noodle see `AGENTROOM_OUTBOX`. If not,
   hard-code the outbox path in the `telegram-post` skill.
2. **QA as a follow-up stage** — that the scheduler runs `qa` right after `execute` in the same
   order, as its `schedule:` line asks.

---

## 15. Appendix: file map

The skills' full text lives in agentroom's `skills/<name>/SKILL.md`; `setup-workspace.sh` copies
them into the workspace. agentroom adds the project to button data automatically
(`approve:<project>:<order-id>`) and tags every message with `[project]` based on which outbox
it came from.


| File | What it does |
|---|---|
| `main.go` | Loads config, starts the outbox watcher and the bots |
| `config.go` | Config schema and validation |
| `projects.go` | Workspace projects: safe path resolution, list, create |
| `room.go` | Telegram handling: commands, routing, replies, buttons |
| `commands.go` | The workspace commands and the "/" menu registered on startup |
| `todos.go` | `/todos`: reads the pending and built backlog |
| `plans.go` | Posts plans awaiting approval with Approve/Change buttons |
| `reviews.go` | Announces Noodle stages waiting for review |
| `prd.go` · `adf.go` | `/prd`: mirrors Confluence pages into `.prds/`, converting their ADF body to Markdown |
| `telegram_html.go` | Renders agents' Markdown as the HTML Telegram formats |
| `techspec.go` · `skills/tech-spec/` | The engineer writes each plan's TRD and TSD before its card goes up; `/spec` |
| `taps.go` | `/menu`'s bottom keys, and the buttons on answers that run a command (`run:<project>:<token>`) |
| `docview.go` | `/plans detail`: plan, TRD and TSD as HTML files, section buttons, cited PRD links |
| `topics.go` | One forum topic per project, and which project a topic is |
| `relay.go` | Agent-to-agent handoffs, their guards, and read-only tools for those turns |
| `claude.go` | Runs `claude -p` per agent/project with permissions and session resume |
| `state.go` | Active project, sessions per agent+project, shared transcript |
| `outbox.go` | Watches every project's outbox and posts messages as the right agent |
| `noodle.go` | Starts/stops one Noodle loop per project, tracked in `.agentroom/noodle.pid` |
| `routines.go` | Routines in `.agentroom/routines.yaml`: a cron schedule, a Noodle stage, or a failing GitHub check |
| `memory.go` | Each agent's memory in `.agentroom/memory/<agent>.md`, and `agentroom memory` |
| `attachments.go` | Saves a Telegram photo or document, and `/attach`, under `.agentroom/inbox/<room>/` |
| `prompts/*.md` | Role prompts for product, engineer, qa |
| `skills/` | `telegram-post`, `schedule`, `execute` and `qa`, shared by every project |
| `adapters/` | Noodle backlog adapters, and `backlog-bundle`, which lands an item as one commit |
| `agentroom_test.go` · `prd_test.go` | Behavior tests against a fake Telegram server and a fake `claude` |
| `scripts/make-installer.sh` | Builds `install-agentroom.sh` from the files git tracks |
| `.github/workflows/release.yml` | On a `vX.Y.Z` tag: test, build the archives, attach them to the release |
| `scripts/build-release.sh` | Builds the per-platform release archives into `dist/` (run by the release workflow) |
| `scripts/install.sh` | Downloads and unpacks the release for this machine's OS and CPU |
| `scripts/setup-workspace.sh` | Puts shared skills, role prompts, adapters and the pstack link into the workspace |
| `scripts/setup-project.sh` | Prepares one project: backlog, spec stub, `.noodle.toml`, ignores |
