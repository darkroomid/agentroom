# 15. Stop an agent's running turn

## Goal
A person can stop an agent's turn while it runs, instead of waiting for it to finish or for the
20-minute timeout. Grok Bot has "Stop now" for this; agentroom's only stop today is
`/noodle stop` (room.go:463).

## User story
As a team member who sent an agent off in the wrong direction, I stop its turn at once and ask
again.

## Acceptance criteria
1. `/stop <agent>` in a room cancels that agent's running turn there. In the terminal UI a key
   in the room asks `Stop <agent>? y/n` on the status line, like the other irreversible keys.
2. The stopped turn's claude process ends, its typing status goes away, and the room gets one
   line saying who stopped it. Its session stays, so the next message continues it.
3. A turn the stopped turn handed off keeps running; stopping it takes its own `/stop`.
4. `/stop` with no running turn says so and changes nothing.
5. Shutdown still waits for every turn, stopped or not (no leaked runs).

## Out of scope
- Steering a turn with new instructions while it runs: a message sent meanwhile still waits
  for the next turn.
- Stopping Noodle's build sessions.

## after:
none

## Plan
1. Keep each running turn's cancel func by agent and room, add `/stop` and the TUI key, with
   tests for each criterion.
