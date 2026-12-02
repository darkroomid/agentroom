# 11. A duplicate handoff is dropped only within its chain

## Goal
Two separate requests that lead to the same question both get it handed off.

## User story
As a group member, when a teammate and I each ask the product agent to check the cache with the
engineer, the engineer answers both of us.

## Acceptance criteria
1. A person's message starts a chain with that message's ID. A handoff keeps its caller's
   chain. An outbox post starts a chain with its own post ID.
2. The same text from the same agent to the same agent is dropped within a minute only in the
   same chain.
3. The cap of 6 handoffs a minute still covers the whole group.

## Out of scope
none

## after:
5

## Plan
1. Add chain to caller and to the relay's duplicate key, with a test of two chains and of one
   message delivered twice.
