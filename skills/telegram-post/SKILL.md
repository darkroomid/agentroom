---
name: telegram-post
description: Post a message to the team chat (Telegram or the terminal UI) as the product, engineer or qa agent. Use to report progress, results, or to ask a human for a decision.
---
Write ONE JSON file into the directory in the AGENTROOM_OUTBOX environment variable.
The agentroom service picks it up within a few seconds and posts it.

File name: <unix-time-ms>-<short-random>.json (the timestamp keeps messages in order).
Write to a temp name first and rename it into place so the file is never half-written.

Shape:
  {"agent": "engineer", "text": "…"}
Messages are text only. agentroom adds Approve/Reject itself, to its own card for a stage Noodle
is holding for review, so never ask for buttons.

Rules:
- Under ~1500 characters. Markdown shows formatted (bold, italic, `code`, code blocks, lists, links); tables show as monospace, so prefer lists. Link to files instead of pasting long logs.
- One message per milestone. Don't post every small step.
- If AGENTROOM_OUTBOX is not set, skip posting and mention it in your commit message.

Example (bash):
  f="$AGENTROOM_OUTBOX/$(date +%s%3N)-$RANDOM.json"
  printf '%s' "$json" > "$f.tmp" && mv "$f.tmp" "$f"
