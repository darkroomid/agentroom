# 12. Answers stay in the forum topic they were asked in

## Goal
In a group with Topics on, an agent's answer and the handoff it starts land in the topic of the
question.

## User story
As a group member who asks the product agent something in the "cache" topic, I read its answer
and the engineer's answer in that topic.

## Acceptance criteria
1. agentroom remembers the topic of each topic message it receives and of each message it sends
   into a topic, up to 5000 messages, then starts over.
2. A message that replies to a remembered message is sent with that topic's message_thread_id.
3. Posts that reply to nothing, such as outbox posts and plan and review announcements, still go
   to General.

## Out of scope
- Posting outbox messages and announcements into a topic.

## after:
4

## Plan
1. Keep a message-to-topic map in Room and set message_thread_id in Send, with a test where a
   person asks in topic 50.
