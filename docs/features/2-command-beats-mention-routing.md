# 2. Command beats @mention when routing

## Goal
A message addressed with an agent command goes to that agent, even if it also contains
another bot's @username.

## User story
As a group member, when I tap /eng from the "/" menu and Telegram sends "/eng@CingikBot",
the engineer answers, not the product agent.

## Acceptance criteria
1. route() checks the leading command against every agent's command before it checks any
   @mention, so "/eng@<listener bot>" goes to the engineer every time.
2. If there is no matching command, an @mention still picks the agent, as it does today.
3. If neither matches, the default agent is used, as it does today.
4. The result no longer depends on Go map iteration order. A test runs the
   "/eng@<pm bot username>" case many times and gets the engineer every time.

## Out of scope
- Changing which bot is the listener.
- Supporting more than one addressed agent per message.

## after:
none

## Plan
1. Split route() into two passes, commands first and @mentions second, and add a test for
   "/eng@<other bot>" plus the existing mention and default cases.
