# agentroom

A Telegram group or a terminal UI ⇄ Claude Code (pstack) ⇄ Noodle, across every repo in one
workspace folder.

- `product` bot: turns requests into plans in the workspace backlog, which Noodle builds.
- `engineer` bot: Noodle's voice; posts progress and answers technical questions.
- `qa` bot: posts QA verdicts and the Approve/Reject card for each stage Noodle holds for review; answers re-check requests.
- With Topics on in the group, each project gets its own topic, created on its first post.

## Chat commands

Send `/menu` once: the commands become keys at the bottom of the chat (Todos, Plans, Noodle,
Projects, Where, PRDs), and their answers carry buttons for the next step (a project to switch
to, an item's docs, Start/Stop, Write spec, Reset). Only `/new` and `/prd add` still need typing.

    /menu                  put the command keys at the bottom of the chat
    /projects              list folders in workspace_root (▶ = active, noodle status)
    /use <name>            switch the active project; inside a topic, link that topic to <name>
    /where                 show the active project
    /new <name>            create a folder (git init) and switch to it
    /noodle start|stop [name]   run or stop the Noodle loop for a project
    /todos [name]          the workspace backlog (or one project's): awaiting approval, queued, done
    /plans [name]          the plans waiting for approval, each with Plan, Docs and Write spec buttons
    /plans <id>            show plan <id>; with Approve/Change buttons only while it waits for approval
    /plans detail <id>     item <id>'s plan, TRD and TSD as HTML files, a button per section, the PRDs they cite
    /spec <id>             the engineer writes (or redoes) item <id>'s TRD and TSD
    /backlog [pull|on|off] the Jira source: its state, pull now, turn it on or off (GUIDE 6.6)
                           (item numbers are the workspace's; an old one like s3gate#12 works too)
    /prd [add|sync|rm] [page]   mirror Confluence PRDs as Markdown in workspace_root/.prds/
    /pm /eng /qa <text>    talk to an agent about the active project (names set by `command:` in config.yaml)
    #name                  anywhere in a message: target that project for this message only
    /reset <agent>         fresh Claude session for that agent in the active project. Its memory stays
    /memory [agent]        that agent's memory. With no name, a private chat shows its agent, and any other room shows every agent
    /routines              list routines, with the next run, the last result, and Pause, Run now, Delete
    /routine …             add, pause, resume, run or delete a routine (GUIDE 11)
    /attach <path> [text]  copy a local file into the room and send the text with it

Each agent keeps a separate Claude session per project, so contexts never mix.

## Run

    scripts/setup-workspace.sh ~/workspace   # shared skills, prompts, adapters, pstack link; writes config.yaml if missing
    # fill in chat_id, allowed_users and the bot usernames in config.yaml (Telegram only)
    scripts/setup-project.sh <name>          # backlog, spec stub, .noodle.toml
    export TG_PRODUCT_TOKEN=... TG_ENGINEER_TOKEN=... TG_QA_TOKEN=...
    go test -race ./... && go run . config.yaml

Both scripts are safe to rerun (GUIDE.md 5–6). To install a published release instead of
building, see GUIDE.md 8.1; Jira and Confluence setup is in 9.1.

Noodle loops run in their own process group and survive an agentroom restart; agentroom
finds them again through `<project>/.agentroom/noodle.pid`.

## Run in the terminal

The agents, commands and Noodle loops also work in a terminal UI. You need no bots, tokens or
group.

    scripts/setup-workspace.sh ~/workspace   # writes config.yaml if missing
    # in config.yaml, uncomment `frontend: tui`
    scripts/setup-project.sh <name>
    go run . config.yaml

The left column has three sections. BOTS holds a private chat with each agent. GROUPS holds
the groups of agents you make. PROJECTS holds a room per project, like a topic in the group.
A project's room works in its project. A private chat or a group works in the workspace root
until `/use <project>` picks a project for it, and a bare `/use` takes it back. The header says
where the open room works. Mention an agent by its name (`@engineer`) or use its command (`/eng`).

The screen starts in the room list, where single keys act on the rooms:

| Key in the room list | Does |
|---|---|
| ↑ ↓, j k | Show the room above or below |
| Enter | Go into the open room |
| n | Make a group. The input line asks for its name, then its agents |
| e, d | In a group: rename it, delete it |
| r | Refresh |
| ? | Show the keys |
| q | Close the screen. agentroom keeps running. Noodle loops keep running |

In a room, single keys act in that room. Its box turns pink.

| Key in a room | Does |
|---|---|
| Enter | Write in the room |
| t, p, b, a, w, c, r | Send `/todos`, `/plans`, `/noodle`, `/projects`, `/where`, `/prd`, `/routines`. t, p, a, w, c and r close that panel when it is already open |
| s | Ask whether to stop the agent working in the room. y does it |
| Tab | Choose a button: ← → pick one, ↑ ↓ pick another message's, Enter taps, Esc goes back |
| o | Open the room's newest doc file |
| i | In a group, invite agents. The list of agents opens at once |
| m | In a group, list its members (`/members`) |
| ↑ ↓, j k | Scroll the room |
| Esc | Go back to the room list |
| ? | Show the keys |
| q | Close the screen. agentroom keeps running |

Esc goes back one step: from the input line or the buttons to the room, and from the room to
the list. n, i and e ask on the input line behind a label that Backspace can't delete. Esc
cancels it. While you write, @ lists the agents: Tab and Shift+Tab move down and up, and Enter puts one in
the line. PgUp and PgDn
scroll, and Ctrl+C stops agentroom from anywhere.

The log goes to `agentroom.log` next to `state_file`. GUIDE.md 10.4 has the details.
