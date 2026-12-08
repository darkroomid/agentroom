# 22. Each project's Noodle loop runs on the provider its .noodle.toml names

## Goal
`/noodle start` starts a project's loop with the account of the provider the project's
`.noodle.toml` names, and says which provider it started. Split out of item 21, which gave
the chat agents their providers.

## How it works today
- Noodle chooses its own provider: `[routing.defaults] provider` in `.noodle.toml` (`claude`
  or `codex`), and a stage's `with` field in an order overrides it.
- agentroom passes only `CLAUDE_CONFIG_DIR` to the loop (`noodle.go`) and names that Claude
  account when `/noodle start` replies, whichever provider the project uses.

## Acceptance criteria
1. `/noodle start` reads `routing.defaults.provider` from the project's `.noodle.toml`, passes
   that provider's account setting (`CLAUDE_CONFIG_DIR` for Claude, `CODEX_HOME` for Codex) and
   names that provider in its reply. agentroom never writes `.noodle.toml`; it stays the only
   place Noodle's provider is set.

## Open questions
- Can Noodle's Codex agents follow the shared skills? Settle it with one Codex test run on a
  small project first. Codex isn't installed yet.

## after:
21
