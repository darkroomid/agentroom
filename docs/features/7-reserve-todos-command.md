# 7. /todos is reserved like the other workspace commands

## Goal
An agent can't be configured with a command that a workspace command shadows.

## User story
As an operator, if I give an agent `command: todos`, agentroom refuses to start and says why.

## Acceptance criteria
1. LoadConfig reserves every command in the "/" menu list, /todos included.
2. A test configures an agent with command todos and expects an error.

## Out of scope
none

## after:
none

## Plan
1. Build the reserved set from workspaceCommands and extend the ambiguous-routing test.
