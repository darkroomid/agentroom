# 21. Each agent names the provider it runs on

## Goal
Each agent (product, engineer, qa) names the AI provider that runs its turns, and each
project's Noodle loop runs on the provider its `.noodle.toml` names. Claude is the only agent
provider for now. A second provider then needs one new file, and the agents keep sharing
context whichever provider each one runs on.

## User story
As an operator, I set `provider:` on an agent and it answers in the same rooms, reads the same
chat and files, and follows the same project rules as the agents on other providers.

## How it works today
- `room.go` calls `AskClaude` (`claude.go`) directly. That is the only place an agent's turn
  starts.
- `state.go` keeps one session per `agent@room` and resumes it with `--resume`.
- Agents share context outside any session: the chat log (`State.Pending` puts every room
  message since the agent's last turn into its prompt), files on disk (`plan.md`, `trd.md`,
  `tsd.md` and the code), and @mention handoffs. None of these depends on Claude.
- Claude-only parts: `allowed_tools` and `disallowed_tools` use Claude Code's rule syntax, the
  read-only turn (`relay.go` `readOnly`, plus the sandbox settings in `claude.go`), the
  `claude_bin` and `claude_config_dir` keys, and the skills in `skills/`, which load through
  Claude Code's Skill tool.
- Noodle already chooses its own provider: `[routing.defaults] provider` in `.noodle.toml`
  (`claude` or `codex`), and a stage's `with` field in an order overrides it. agentroom only
  passes `CLAUDE_CONFIG_DIR` to the loop (`noodle.go`) and names that account when
  `/noodle start` replies.

## Design
Config: an agent takes an optional `provider:` key, and leaving it out means `claude`. The
existing `claude_bin` and `claude_config_dir` keys stay as the Claude provider's settings.

```go
type Turn struct {
    Agent    *AgentConfig
    Project  string
    Session  string // "" starts a new conversation
    Prompt   string
    ReadOnly bool   // another agent started this turn
}
type Reply struct{ Text, Session string }

type Provider func(ctx context.Context, cfg *Config, t Turn) (Reply, error)

var providers = map[string]Provider{"claude": runClaude}
```

`runClaude` is `AskClaude` with a new name. `LoadConfig` rejects an unknown provider, so a
typo fails at startup and not on the first message.

Rules for every provider:
- **Read-only is the provider's job.** The room passes `ReadOnly: true`. A provider that
  can't enforce it refuses the turn. It never runs that turn with full permissions.
- **Same instructions.** A provider puts the project's instruction files in its system
  prompt (`claudeMdFiles`), because Codex reads `AGENTS.md` and Gemini reads `GEMINI.md`, not
  `CLAUDE.md`.
- **Same skills.** A provider that can't load a skill puts the skill's text in its prompt.
  Until it does, it can't follow the tech-spec, qa or execute workflows.

## Acceptance criteria
1. A turn that starts a new session gets the room's last N messages, not only those since the
   agent's last turn. This covers a first turn, a provider switch and an expired Claude
   session (the retry in `room.go` sends the same short prompt today).
2. An agent without `provider:` behaves exactly as before. The existing tests pass unchanged.
3. `provider: nope` fails `LoadConfig` with an error that names the agent.
4. The state saves each session with its provider. A session saved under another provider is
   never resumed, and the turn starts a new one.
5. The read-only shaping in `relay.go` moves into the Claude provider. The
   `TestReadOnlyTurn*` tests still pass.
6. `/noodle start` reads `routing.defaults.provider` from the project's `.noodle.toml`, passes
   that provider's account setting (`CLAUDE_CONFIG_DIR` for Claude, `CODEX_HOME` for Codex) and
   names that provider in its reply. agentroom never writes `.noodle.toml`; it stays the only
   place Noodle's provider is set.

## Out of scope
- A second agent provider. Its shape decides the design: a CLI agent (Codex CLI, Gemini CLI)
  fits `Provider` as written, while a plain model API has no tool loop or sessions, so
  agentroom would have to run both itself.
- Rewriting the prompts and skills for other providers.

## Open questions
- Which provider comes second? Decide that before criteria 2 to 5 are built: with only Claude
  they ship a key that takes one value.
- Can Noodle's Codex agents follow the shared skills? Settle it with one Codex test run on a
  small project before criterion 6. Codex isn't installed yet.

## after:
none

## Plan
1. Criterion 1, on its own. It fixes a gap that exists with Claude alone.
2. `provider` field, registry and startup check; rename `AskClaude` to `runClaude`
   (criteria 2 and 3).
3. Save the provider with each session, tested with a fake second provider (criterion 4).
4. Move read-only into the Claude provider (criterion 5).
5. Noodle reads its provider and passes that provider's account (criterion 6), after the
   Codex test run.
