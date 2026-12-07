# 16. The terminal UI notifies when an agent needs you

## Goal
When the terminal isn't in front of you, or another room is open, you hear about an agent
reply or a card waiting for you. Grok Bot notifies "when that Bot finishes or is waiting for
you"; agentroom's terminal UI stays silent. Telegram already notifies on its own.

## User story
As someone running agentroom in a terminal tab, I switch away while the engineer works, and
my desktop tells me when it answers or a plan waits for approval.

## Acceptance criteria
1. An agent's reply in a room that isn't open, or any card with buttons (a plan, a review), sends
   a desktop notification through the terminal (OSC 9, which WezTerm and Windows Terminal show),
   naming the agent and the room, with the reply's first line.
2. A reply in the open room notifies only when the terminal has lost focus (focus reporting),
   not while you watch it.
3. `notify: off` in config.yaml turns it off. It's on by default for `frontend: tui`.
4. At most one notification per room every 10 seconds, so a burst of replies is one ping.

## Out of scope
- Phone notifications.
- Sounds other than what the terminal does for OSC 9.

## after:
none

## Plan
1. Write OSC 9 through the same sink pattern as the clipboard (tui.copy), with focus
   reporting and the rate limit, and tests through the harness.
