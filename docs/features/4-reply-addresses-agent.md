# 4. A reply to an agent's message addresses it

## Goal
Replying to an agent's message in the group reaches that agent without an @mention, and the
agent knows which message "this" refers to.

## User story
As a group member, I reply to the engineer's message with "why?" and the engineer answers.

## Acceptance criteria
1. A message whose reply_to_message comes from an agent's bot (matched by the bot ID in its
   token) goes to that agent.
2. An agent command or an @mention in the reply wins over the reply target.
3. A reply to a person's message reaches no agent, even with default_agent set.
4. The transcript line for a reply starts with (replying to <who>: "<quoted text>"), cut to
   300 characters.
5. In a forum topic, Telegram's implicit reply to the topic's first message is not a reply.
   A plain topic message goes to default_agent.

## Out of scope
- Posting agentroom's own messages into the right forum topic.

## after:
none

## Plan
1. Read bot IDs from tokens, route replies, quote the replied-to text, ignore the topic's
   implicit reply, with tests for each case.
