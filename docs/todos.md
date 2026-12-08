# Todos

<!-- next-id: 23 -->

## Features
1. [x] [Register bot commands on startup](features/1-register-bot-commands.md) #feature ~small
3. [x] [/todos command: backlog status in Telegram](features/3-todos-command.md) #feature ~small
4. [x] [A reply to an agent's message addresses it](features/4-reply-addresses-agent.md) #feature ~small
5. [x] [Agents hand questions to each other](features/5-agent-handoffs.md) #feature ~medium
6. [x] [A turn another agent started is read-only](features/6-read-only-agent-turns.md) #feature ~small
14. [x] [Each backlog item lands as one commit](features/14-one-commit-per-item.md) #feature ~large
15. [ ] [Stop an agent's running turn](features/15-stop-a-running-turn.md) #feature ~small
16. [ ] [The terminal UI notifies when an agent needs you](features/16-tui-notifications.md) #feature ~small
17. [ ] [Routines: agent jobs on a schedule or an event](features/17-routines.md) #feature ~medium
18. [ ] [Send images and files to an agent](features/18-attachments.md) #feature ~medium
19. [ ] [Each agent keeps a memory that outlives its session](features/19-agent-memory.md) #feature ~medium
20. [ ] [Approve an agent's action when it asks](features/20-action-approvals.md) #feature ~large
21. [x] [Each agent names the provider it runs on](features/21-agent-providers.md) #feature ~large
22. [ ] [Each project's Noodle loop runs on the provider its .noodle.toml names](features/22-noodle-provider.md) #feature ~small

## Bugs
2. [x] [Command beats @mention when routing](features/2-command-beats-mention-routing.md) #bug ~small
7. [x] [/todos is reserved like the other workspace commands](features/7-reserve-todos-command.md) #bug ~small
8. [x] [A read-only turn loads a safe account with its skills](features/8-read-only-turn-loads-safe-account.md) #bug ~small
9. [x] [A read-only turn runs the project's hooks](features/9-read-only-turn-runs-project-hooks.md) #bug ~small
10. [x] [A read-only turn gets every instruction file the project loads](features/10-read-only-turn-instruction-files.md) #bug ~medium
11. [x] [A duplicate handoff is dropped only within its chain](features/11-duplicate-handoff-per-chain.md) #bug ~small
12. [x] [Answers stay in the forum topic they were asked in](features/12-answers-stay-in-their-topic.md) #bug ~small
13. [x] [Shutdown waits for the turns the outbox started](features/13-shutdown-waits-for-outbox-turns.md) #bug ~small
