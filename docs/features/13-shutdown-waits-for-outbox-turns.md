# 13. Shutdown waits for the turns the outbox started

## Goal
Listen starts everything that starts turns, so its shutdown wait covers them all, and a test
proves it.

## User story
As an operator restarting agentroom, a turn that an outbox post handed off ends before the
process exits.

## Acceptance criteria
1. Listen starts the outbox watcher and counts it as a run. main only calls Listen.
2. A test runs Listen with a slow agent that an outbox post hands off to, cancels it while that
   agent's claude runs, and checks that the turn ended before Listen returned.

## Out of scope
none

## after:
5

## Plan
1. Move the watcher start into Listen and add the shutdown test.
