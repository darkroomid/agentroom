# 20. Approve an agent's action when it asks

## Goal
When an agent wants a tool its config doesn't allow, the team can allow it once, always, or
deny it, from the chat, instead of the turn failing. Grok Bot shows "Allow once", "Always
allow" and "Deny" cards; agentroom's tool rules are fixed in config.yaml, and a refused tool
just fails the call.

## User story
As a team member, Engineer asks to run `go generate`, which isn't on its list; I tap Allow
once, and it carries on.

## Acceptance criteria
1. A tool call outside an agent's allowed tools posts a card in its room naming the agent, the
   tool and its input, with Allow once, Always allow and Deny. The turn waits for the answer.
2. Allow once lets that call run. Always allow also adds the rule to the agent's allowed tools
   in config.yaml (with a backup) and says so. Deny refuses it, and the agent is told.
3. A card nobody answers within 30 minutes is a Deny.
4. Only allowed users can answer; in a read-only turn (another agent asked) no card is
   offered, the call is refused as today.
5. Edit, Write and anything matching the agent's disallowed tools are never offered.

## Out of scope
- Rules with conditions (paths, arguments) beyond what Claude Code's rule syntax has.

## after:
15

## Plan
1. A permission-prompt MCP tool that agentroom serves to each turn (`--permission-prompt-tool`),
   which posts the card and waits, with tests.
2. Always allow writing to config.yaml, and docs.
