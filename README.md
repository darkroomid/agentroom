# agentroom

Telegram group ⇄ Claude Code (pstack) ⇄ Noodle, across every repo in one workspace folder.

- `product` bot: turns requests into feature docs + Noodle backlog items.
- `engineer` bot: Noodle's voice; posts progress and answers technical questions.
- `qa` bot: posts Noodle's QA-stage verdicts with Approve/Reject buttons; answers re-check requests.

## Chat commands

    /projects              list folders in workspace_root (▶ = active, noodle status)
    /use <name>            switch the active project
    /where                 show the active project
    /new <name>            create a folder (git init, docs/features/) and switch to it
    /noodle start|stop [name]   run or stop the Noodle loop for a project
    /pm /eng /qa <text>    talk to an agent about the active project
    #name                  anywhere in a message: target that project for this message only
    /reset <agent>         fresh Claude session for that agent in the active project

Each agent keeps a separate Claude session per project, so contexts never mix.

## Run

    scripts/setup-workspace.sh ~/workspace   # shared skills, prompts, adapters, pstack link; writes config.yaml if missing
    # fill in chat_id, allowed_users and the bot usernames in config.yaml
    scripts/setup-project.sh <name>          # docs/todos.md backlog, spec stub, .noodle.toml
    export TG_PRODUCT_TOKEN=... TG_ENGINEER_TOKEN=... TG_QA_TOKEN=...
    go test -race ./... && go run . config.yaml

Both scripts are safe to rerun (GUIDE.md 5–6).

Noodle loops run in their own process group and survive an agentroom restart; agentroom
finds them again through `<project>/.agentroom/noodle.pid`.
