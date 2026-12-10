package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type AgentConfig struct {
	Name            string   `yaml:"-"`
	TokenEnv        string   `yaml:"token_env"`        // env var holding the bot token (Telegram)
	Username        string   `yaml:"username"`         // bot @username, without @ (Telegram)
	Command         string   `yaml:"command"`          // e.g. "pm" -> /pm
	Provider        string   `yaml:"provider"`         // what runs its turns: claude (default) or grok
	Model           string   `yaml:"model"`            // the provider's model; "" is its default
	PromptFile      string   `yaml:"prompt_file"`      // role prompt appended to the system prompt
	AllowedTools    string   `yaml:"allowed_tools"`    // passed to claude --allowedTools
	DisallowedTools string   `yaml:"disallowed_tools"` // passed to claude --disallowedTools (deny wins)
	AddDirs         []string `yaml:"add_dirs"`         // extra folders outside the project (claude --add-dir)
	SkillNames      []string `yaml:"skills"`           // the skills it's given, by folder name (skill_dirs)
	Skills          []Skill  `yaml:"-"`                // SkillNames, as config load found them
	Token           string   `yaml:"-"`
	ID              int64    `yaml:"-"` // the bot's user ID, the token's "<bot id>:" prefix
}

// runsOn is the provider that runs the agent's turns.
func (a *AgentConfig) runsOn() string { return cmp(a.Provider, "claude") }

// Handle is how the chat @mentions the agent: its bot's username, else its name.
func (a *AgentConfig) Handle() string {
	if a.Username != "" {
		return a.Username
	}
	return a.Name
}

type Config struct {
	Frontend       string  `yaml:"frontend"` // where the team talks: telegram (default) or tui
	ChatID         int64   `yaml:"chat_id"`  // Telegram only, like allowed_users and the agents' tokens
	AllowedUsers   []int64 `yaml:"allowed_users"`
	WorkspaceRoot  string  `yaml:"workspace_root"`  // every direct subfolder is a project
	DefaultProject string  `yaml:"default_project"` // active project on first start
	StateFile      string  `yaml:"state_file"`
	Listener       string  `yaml:"listener"`      // which agent's bot receives group messages; it answers commands
	DefaultAgent   string  `yaml:"default_agent"` // who answers untargeted messages ("" = nobody)
	ClaudeBin      string  `yaml:"claude_bin"`
	GrokBin        string  `yaml:"grok_bin"`
	TimeoutMin     int     `yaml:"timeout_minutes"`
	Notify         string  `yaml:"notify"` // on or off; empty is on for the terminal UI
	// An agent's chat session that has grown past this many tokens is dropped after the turn,
	// so the next one starts fresh instead of re-reading it all on every call. -1: never.
	SessionMaxTokens int      `yaml:"session_max_tokens"`
	NoodleCmd        []string `yaml:"noodle_cmd"` // how to start the loop in a project
	// Which Claude Code config folder (account) a project's agents and Noodle loop use.
	// Empty = whatever CLAUDE_CONFIG_DIR agentroom itself was started with.
	ClaudeConfigDir        string            `yaml:"claude_config_dir"`         // default for every project
	ProjectClaudeConfigDir map[string]string `yaml:"project_claude_config_dir"` // project -> folder, overrides the default
	// Which Codex home (account) a project's Noodle loop uses when its .noodle.toml routes
	// stages to Codex. Empty = whatever CODEX_HOME agentroom itself was started with.
	CodexHome        string                  `yaml:"codex_home"`
	ProjectCodexHome map[string]string       `yaml:"project_codex_home"`
	Agents           map[string]*AgentConfig `yaml:"agents"`
	// Where an agent's skills are looked up by name, in order: <dir>/<name>/SKILL.md. An entry
	// plugin:<name> is that Claude plugin's skills folder.
	SkillDirs  []string          `yaml:"skill_dirs"`
	skillRoots map[string]string // a skill_dirs folder's root when it isn't the folder: a plugin's own folder
}

func LoadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := &Config{Frontend: "telegram", ClaudeBin: "claude", GrokBin: "grok", TimeoutMin: 20, SessionMaxTokens: 150_000, StateFile: "state.json",
		NoodleCmd: []string{"noodle", "start"}}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, err
	}
	tg := cfg.Frontend == "telegram"
	if !tg && cfg.Frontend != "tui" {
		return nil, fmt.Errorf("frontend %q: use telegram or tui", cfg.Frontend)
	}
	switch cfg.Notify {
	case "", "on", "off":
	default:
		return nil, fmt.Errorf("notify %q: use on or off", cfg.Notify)
	}
	if cfg.WorkspaceRoot == "" {
		return nil, fmt.Errorf("workspace_root is required")
	}
	if tg && cfg.ChatID == 0 {
		return nil, fmt.Errorf("chat_id is required for Telegram")
	}
	if tg && len(cfg.AllowedUsers) == 0 { // nobody could command the agents or tap a button
		return nil, fmt.Errorf("allowed_users is empty: add your numeric Telegram user ID")
	}
	root, err := filepath.Abs(cfg.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, fmt.Errorf("workspace_root: %w", err)
	}
	cfg.WorkspaceRoot = root
	for _, acc := range []struct {
		key  string
		def  *string
		proj map[string]string
	}{{"claude_config_dir", &cfg.ClaudeConfigDir, cfg.ProjectClaudeConfigDir}, {"codex_home", &cfg.CodexHome, cfg.ProjectCodexHome}} {
		if *acc.def, err = accountFolder(*acc.def); err != nil {
			return nil, fmt.Errorf("%s: %w", acc.key, err)
		}
		for p, d := range acc.proj {
			if !projectName.MatchString(p) {
				return nil, fmt.Errorf("project_%s: invalid project name %q", acc.key, p)
			}
			if acc.proj[p], err = accountFolder(d); err != nil {
				return nil, fmt.Errorf("project_%s %s: %w", acc.key, p, err)
			}
		}
	}
	for i, d := range cfg.SkillDirs {
		switch {
		case strings.HasPrefix(d, "plugin:"):
			if d, err = pluginSkills(accountDir(cfg, ""), d); err != nil {
				return nil, fmt.Errorf("skill_dirs: %w", err)
			}
			if cfg.skillRoots == nil {
				cfg.skillRoots = map[string]string{}
			}
			cfg.skillRoots[d] = filepath.Dir(d)
		case !filepath.IsAbs(expandHome(d)): // the config's folder, as prompt_file
			d = filepath.Join(filepath.Dir(path), d)
		default:
			d = expandHome(d)
		}
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("skill_dirs: %s: no such folder", d)
		}
		cfg.SkillDirs[i] = d
	}
	// Routing matches commands and @mentions case-insensitively, so each must point to
	// exactly one agent; otherwise which agent answers would depend on map order.
	owner := map[string]string{} // "/ops" or "@team_ops_bot" -> agent
	for _, c := range workspaceCommands {
		owner["/"+c.Command] = "agentroom"
	}
	for name, a := range cfg.Agents {
		a.Name = name
		a.Username = strings.TrimPrefix(a.Username, "@")
		if !tg {
			a.Username = "" // a Telegram bot's; in the TUI an agent is @<its name>
		}
		a.Command = strings.ToLower(strings.TrimPrefix(a.Command, "/"))
		if _, ok := providers[a.runsOn()]; !ok {
			return nil, fmt.Errorf("agent %s: provider %q isn't one of %s", name, a.Provider, strings.Join(providerNames(), ", "))
		}
		if a.PromptFile != "" {
			a.PromptFile = expandHome(a.PromptFile)
			if !filepath.IsAbs(a.PromptFile) { // the config's folder, not wherever agentroom was started
				a.PromptFile = filepath.Join(filepath.Dir(path), a.PromptFile)
			}
			if _, err := os.Stat(a.PromptFile); err != nil {
				return nil, fmt.Errorf("agent %s: prompt_file: %w", name, err)
			}
		}
		if a.Skills, err = findSkills(cfg.SkillDirs, cfg.skillRoots, a.SkillNames); err != nil {
			return nil, fmt.Errorf("agent %s: %w", name, err)
		}
		if tg {
			a.Token = os.Getenv(a.TokenEnv)
			if a.Token == "" {
				return nil, fmt.Errorf("agent %s: env %s is empty", name, a.TokenEnv)
			}
			id, _, _ := strings.Cut(a.Token, ":")
			if a.ID, err = strconv.ParseInt(id, 10, 64); err != nil || a.ID <= 0 {
				return nil, fmt.Errorf("agent %s: env %s doesn't hold a bot token (<bot id>:<secret>)", name, a.TokenEnv)
			}
		}
		for _, k := range []string{"/" + a.Command, "@" + strings.ToLower(a.Handle())} {
			if k == "/" || k == "@" {
				continue
			}
			if other, taken := owner[k]; taken {
				return nil, fmt.Errorf("agents %s and %s both use %s", other, name, k)
			}
			owner[k] = name
		}
	}
	if _, ok := cfg.Agents[cfg.Listener]; !ok && (tg || cfg.Listener != "") {
		return nil, fmt.Errorf("listener %q is not an agent", cfg.Listener)
	}
	if _, ok := cfg.Agents[cfg.DefaultAgent]; cfg.DefaultAgent != "" && !ok {
		return nil, fmt.Errorf("default_agent %q is not an agent", cfg.DefaultAgent)
	}
	return cfg, nil
}

// notifies reports whether the terminal should ping when an agent needs the person.
// Telegram notifies on its own. Off wins, and an empty value is on for the terminal UI.
func (c *Config) notifies() bool {
	return c.Frontend == "tui" && c.Notify != "off"
}

// ClaudeEnv is the environment that points Claude Code at the project's account, or nil
// to keep agentroom's own. Later entries win in exec.Cmd.Env, so append it last.
func (c *Config) ClaudeEnv(project string) []string {
	return accountEnv("CLAUDE_CONFIG_DIR", cmp(c.ProjectClaudeConfigDir[project], c.ClaudeConfigDir))
}

// CodexEnv is ClaudeEnv for Codex: CODEX_HOME.
func (c *Config) CodexEnv(project string) []string {
	return accountEnv("CODEX_HOME", cmp(c.ProjectCodexHome[project], c.CodexHome))
}

func accountEnv(name, dir string) []string {
	if dir == "" {
		return nil
	}
	return []string{name + "=" + dir}
}

// accountFolder expands ~ and checks the folder exists, so a typo fails at startup
// instead of sending agents to a fresh, signed-out config.
func accountFolder(d string) (string, error) {
	if d == "" {
		return "", nil
	}
	d = expandHome(d)
	if st, err := os.Stat(d); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%s is not a folder", d)
	}
	return d, nil
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func (c *Config) Allowed(userID int64) bool {
	for _, id := range c.AllowedUsers {
		if id == userID {
			return true
		}
	}
	return false
}
