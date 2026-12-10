# Plan: an agent has the same skills and instructions on any provider

## What changes

You list an agent's skills in `config.yaml`, and the agent gets exactly those, whether Claude or Grok runs its turn:

```yaml
skill_dirs:                          # where skill names are looked up, first match wins
  - ~/.claude-personal/skills
  - plugin:pstack@cursor-plugins     # a Claude plugin's skills, by name
agents:
  engineer:
    provider: grok
    skills: [principle-prove-it-works, principle-laziness-protocol, tdd]
```

Each turn's system prompt gains a short index, one line per skill: its name, its description, and the path of its `SKILL.md`. The agent reads that file with its own file tool when a task matches, and follows it. agentroom does for every listed skill what it already does for the tech-spec skill (`techspec.go`): the skill reaches the agent through agentroom, not through the provider's own discovery.

A name that resolves nowhere stops agentroom at startup and names the agent and the skill, as a typo in `provider:` does.

`/skills [agent]` lists what each agent gets and where each skill was found.

Each provider also reads the instructions of the Claude account in `claude_config_dir`: its `CLAUDE.md` and `rules/`. Today a Claude turn reads them and a Grok turn doesn't: Grok reads `~/.claude/rules` on its own, whatever `claude_config_dir` says. In `~/development` that leaves `~/.claude-work/rules/planning-poteto-mode.md` on Claude agents only.

## What it does not do

- It does not turn off a provider's own skills. Grok still loads `~/.claude`, `~/.agents`, its bundled skills and Claude plugins. Claude still loads its account's. Those are extra, and they differ between providers. The listed skills are the guarantee. Grok can't be stripped of its own skills for one turn: `GROK_CONFIG` can't touch discovery, and `[compat.claude] skills = false` leaves plugins and bundled skills on (Grok docs, `08-skills.md`).
- It does not change Noodle. `execute`, `qa` and `schedule` stay Noodle's stages, run by the provider in `.noodle.toml`.
- It does not make answers match. Claude and Grok are different models, and the same skills and instructions don't make them answer alike. It removes the differences agentroom controls.
- It does not move tech-spec. That skill's whole body goes into the engineer's task, which is a stronger guarantee than an index line. It stays as it is.

## Why this works (measured 2026-12-11)

- A Grok turn in a project folder (`~/personal/demo`) read `~/.claude-personal/skills/principle-prove-it-works/SKILL.md` and quoted its `name:` line.
- The same session, resumed as a read-only turn (`--tools read_file,grep,list_dir`), read `principle-laziness-protocol/SKILL.md` and quoted its `name:` line. So a skill outside the project needs no flag on Grok, on any turn agentroom runs.
- Grok's `--add-dir` can't be combined with `--resume`, so the plan never passes skill folders to Grok as directories. It doesn't need to.
- Claude reads files outside the project only in folders given with `--add-dir`. agentroom already passes `add_dirs` that way, on normal and read-only turns (`claude.go`). Not yet run with a skill folder: the first PR's test does.
- `<account>/plugins/installed_plugins.json` lists each installed plugin with its `installPath`. Its skills are in `<installPath>/skills/<name>/SKILL.md`. pstack's resolves to `~/.claude/plugins/cache/cursor-plugins/pstack/0.15.43/skills`.

## Landing order and dependencies

```
account-rules   (independent, land first)
skill-index ──► plugin-skills
            └─► skills-command
```

| PR | Touches | Effort | Review-gated |
| --- | --- | --- | --- |
| account-rules | `grok.go`, `grok_test.go`, `GUIDE.md` | ~1 hour | no |
| skill-index | `config.go`, `provider.go`, `claude.go`, tests, `GUIDE.md`, `config.example.yaml` | ~1 day | yes, new config keys |
| plugin-skills | `config.go`, tests, `GUIDE.md` | ~2 hours | yes, reads Claude's plugin file |
| skills-command | `room.go`, `commands.go`, tests, `GUIDE.md` | ~2 hours | no |

`plugin-skills` and `skills-command` both wait for `skill-index` and don't depend on each other.

## The data shape

Settle this before `skill-index` writes code.

A skill is parsed once, at config load, from its `SKILL.md` frontmatter. Its folder is what Claude gets as `--add-dir`, so the skill's scripts and references beside `SKILL.md` are readable too.

```go
// Skill is one skill an agent is given, as config load resolved it.
type Skill struct {
	Name        string // the folder name, which a config entry names
	Description string // from the frontmatter; the index line, so it is kept to one line
	Path        string // absolute SKILL.md
}

// In Config: where names are looked up, in order. An entry is a folder of skill folders,
// or plugin:<name> (plugin-skills).
SkillDirs []string `yaml:"skill_dirs"`

// In AgentConfig: the names it lists, then what they resolved to.
SkillNames []string `yaml:"skills"`
Skills     []Skill  `yaml:"-"`
```

Resolution is at the boundary. Config load turns names into `Skill`s or fails. Turns trust `a.Skills` and never touch the filesystem to find a skill. A skill edited while agentroom runs is read fresh by the agent, since the index only points at the file. A skill added or renamed needs a restart, as other config changes do.

The index is built in one place, `scope.system` in `provider.go`, which both `askClaude` and `askGrok` already call. That is what makes it the same on both providers.

```
Skills. When a task matches one, read its SKILL.md first and follow it:
- principle-prove-it-works: Apply after completing a task, before declaring done. … (/home/…/SKILL.md)
```

## account-rules

- [x] Depends on nothing.
- [x] `askGrok` appends `claudeMdFiles(accountDir(cfg, project), sc.dir)`, not `claudeMdFiles("", sc.dir)` (`grok.go:51`): the account's `CLAUDE.md` and `rules/`, as a Claude turn reads them, then the project's.
- [x] On the default account, `~/.claude`, nothing is added: Grok reads it on its own. On another account, the rules Grok also finds in `~/.claude/rules` can arrive twice. In this setup those are `my-models.md` and `pstack-models.md`, which configure the operator's tools, not the agents.
- [x] Tests: with `claude_config_dir` pointing at a fake account holding `rules/x.md`, the fake grok's `--rules` contains `x.md`'s text.
- [ ] You see it: in `~/development`, ask the Grok product agent to plan an item. Its turn has `planning-poteto-mode.md` in its rules, and it plans through poteto-mode as the Claude agent does.

## skill-index

- [x] Depends on nothing.
- [x] `skill_dirs` and each agent's `skills` load from `config.yaml`. `~` expands. A name is looked up in each `skill_dirs` entry in order: `<dir>/<name>/SKILL.md`. The first hit wins.
- [x] A name found nowhere, or a `SKILL.md` without a `description`, stops startup with `agent engineer: skill tdd: not in skill_dirs (…)`.
- [x] `scope.system` appends the index when the agent has skills, and nothing when it has none. The description is cut to its first line, at most 200 characters.
- [x] `askClaude` adds `--add-dir <skill folder>` for each skill, on normal and read-only turns.
- [x] Tests, through the fake `claude` and `grok` binaries the suite already uses: an agent with two skills gets the same index in Claude's `--append-system-prompt` and in Grok's `--rules`. Claude's args carry `--add-dir` for each skill folder. An agent with no `skills:` gets no index. A bad name fails config load with the agent and the skill in the message.
- [x] `GUIDE.md` 8.6 says the listed skills are the ones both providers share, and what stays provider-specific. `config.example.yaml` shows `skill_dirs` and one agent's `skills`.
- [ ] You see it: the engineer on Grok and the product agent on Claude, both with `principle-prove-it-works`. Ask each, in a room, which skills it was given, then give each a task that the skill governs. Both name the skill, and the transcript shows each reading its `SKILL.md`.

## plugin-skills

- [x] Depends on `skill-index`.
- [x] A `skill_dirs` entry `plugin:<name>` reads `<account>/plugins/installed_plugins.json`, the account being `claude_config_dir` (else `CLAUDE_CONFIG_DIR`, else `~/.claude`). It takes that plugin's entry with `user` scope. Its folder is `<installPath>/skills`.
- [x] Two installed plugins can share a name: `~/.claude-work` has `pstack@cursor-plugins` and `pstack@pstack-claude`. Then `plugin:pstack` fails startup and names both, and `plugin:pstack@cursor-plugins` picks one.
- [x] A plugin that isn't installed, or is installed only for a project, fails startup and names the plugin.
- [x] A skill's `Root`, the folder Claude gets as `--add-dir`, is the plugin's own folder for a plugin and the `skill_dirs` folder otherwise. pstack's `poteto-mode` reads `../<name>/SKILL.md` and `../../docs/harness/claude-code.md`, which its own folder alone wouldn't allow on Claude.
- [x] After a plugin update, a restart picks up the new `installPath`. Nothing in `config.yaml` names a version.
- [x] Tests: a fake account resolves `plugin:eng` to its user-scope `skills` folder with the plugin as root, and `plugin:pstack@pstack-claude` to one of two. An ambiguous name, a missing plugin and a project-only plugin each fail config load with their message.

## skills-command

- [ ] Depends on `skill-index`.
- [ ] `/skills` lists each agent with its provider and its skills. `/skills engineer` lists one agent, each skill with the path it resolved to.
- [ ] It opens in the panel in the terminal UI, like `/memory`.
- [ ] Tests: the command's text for an agent with skills and one without. The command is in the `/` menu.

## Open questions

- **Plugin startup hooks.** pstack's plugin runs a session-start hook on Claude turns that steers the agent toward poteto-mode for multi-file work, design choices and bugs. Grok runs only the hooks in `~/.claude/settings.json`, not plugin hooks (`grok inspect`, 2026-12-11). So a Claude agent is nudged into pstack playbooks and a Grok agent isn't. Either let a skill or rule carry that nudge to both, or decide the chat agents shouldn't get it at all. The engineer prompt already says not to load a skill to explain code.

- **Turn off native skills per agent.** On Claude, `--disable-slash-commands` turns off the account's skills for a turn. Grok has no per-turn switch. A `native_skills: false` would give exact parity on Claude only. Leave it out until a duplicate or a stray native skill causes a real problem.
- **Prompt size.** Each skill costs one index line, about 40 to 80 tokens. Ten skills cost under 1k tokens a turn. A list of 50 starts to matter. The plan adds no limit, and `/skills` makes a long list visible.
- **A skill named in two `skill_dirs` entries.** The first wins, as Grok and Claude resolve theirs. `/skills` shows which path won.
