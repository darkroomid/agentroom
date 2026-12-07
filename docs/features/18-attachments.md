# 18. Send images and files to an agent

## Goal
A person can give an agent a screenshot, a log file or a document, not only text. Grok Bot
takes pasted images and attached files; agentroom's agents get text only: telegram.go handles
no incoming photos or documents, and only sends documents out (telegram.go:201).

## User story
As a tester, I send the engineer a screenshot of the broken page and the error log, and it
reads both.

## Acceptance criteria
1. In Telegram, a photo or document sent to the group (with or without a caption that addresses
   an agent) is saved under `.agentroom/inbox/<room>/<message id>-<name>` and the agent's prompt
   names the saved path, so Claude Code can Read it (images included).
2. In the terminal UI, `/attach <path> [text]` does the same for a local file.
3. Files over 20 MB are refused with a line saying so. Allowed users only, as for messages.
4. The transcript records the attachment by name, so later turns know it was sent.
5. A read-only turn (another agent asked) can read the file too.

## Out of scope
- Voice messages and video.
- Sending agent-made images back as photos (they stay documents).

## after:
none

## Plan
1. Download and store incoming Telegram photos and documents, pass their paths in the prompt,
   with tests against fakeTelegram.
2. `/attach` in the terminal UI, and docs.
