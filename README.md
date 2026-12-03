# agentroom

Telegram group ⇄ Claude Code (pstack) ⇄ Noodle, across every repo in one workspace folder.

- `product` bot: turns requests into feature docs + Noodle backlog items.
- `engineer` bot: Noodle's voice; posts progress and answers technical questions.
- `qa` bot: posts QA verdicts and the Approve/Reject card for each stage Noodle holds for review; answers re-check requests.
- With Topics on in the group, each project gets its own topic, created on its first post.

## Chat commands

    /projects              list folders in workspace_root (▶ = active, noodle status)
    /use <name>            switch the active project; inside a topic, link that topic to <name>
    /where                 show the active project
    /new <name>            create a folder (git init, docs/features/) and switch to it
    /noodle start|stop [name]   run or stop the Noodle loop for a project
    /todos [name]          show the backlog: awaiting approval, queued, done
    /plans <id> [name]     show plan <id>; with Approve/Change buttons only while it waits for approval
    /plans detail <id> [name]   item <id>'s plan, TRD and TSD as HTML files, a button per section, the PRDs they cite
    /spec <id> [name]      the engineer writes (or redoes) item <id>'s TRD and TSD
    /prd [add|sync|rm] [page]   mirror Confluence PRDs as Markdown in workspace_root/.prds/
    /pm /eng /qa <text>    talk to an agent about the active project (names set by `command:` in config.yaml)
    #name                  anywhere in a message: target that project for this message only
    /reset <agent>         fresh Claude session for that agent in the active project

Each agent keeps a separate Claude session per project, so contexts never mix.

## Run

    scripts/setup-workspace.sh ~/workspace   # shared skills, prompts, adapters, pstack link; writes config.yaml if missing
    # fill in chat_id, allowed_users and the bot usernames in config.yaml
    scripts/setup-project.sh <name>          # backlog, spec stub, .noodle.toml
    export TG_PRODUCT_TOKEN=... TG_ENGINEER_TOKEN=... TG_QA_TOKEN=...
    go test -race ./... && go run . config.yaml

Both scripts are safe to rerun (GUIDE.md 5–6). To install a published release instead of
building, see GUIDE.md 8.1; Jira and Confluence setup is in 9.1.

Noodle loops run in their own process group and survive an agentroom restart; agentroom
finds them again through `<project>/.agentroom/noodle.pid`.
