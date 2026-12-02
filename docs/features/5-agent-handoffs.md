# 5. Agents hand questions to each other

## Goal
When an agent's post @mentions another agent's bot, agentroom runs that agent. Telegram never
shows one bot's messages to another, so agentroom passes them on itself.

## User story
As a group member, I ask the product agent about a feature, it asks @eng_bot whether it is
feasible, and the engineer answers in the group without me relaying the question.

## Acceptance criteria
1. An agent's reply, or an outbox post, that @mentions another agent runs that agent. The
   post still appears in the group.
2. An agent that mentions itself starts nothing.
3. A chain stops after 2 handoffs. A reply retried through the outbox keeps its depth, and a
   negative depth in an outbox file counts as 0.
4. The same text from the same agent to the same agent is dropped within a minute.
5. The group gets at most 6 handoffs a minute.
6. Every prompt lists the teammate agents' @handles.

## Out of scope
- More than one chat.

## after:
4

## Plan
1. Add handOff with the hop, self, duplicate and rate guards, call it after a reply or an
   outbox post, with tests for each guard.
