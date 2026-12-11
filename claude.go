package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

type claudeResult struct {
	Result    string `json:"result"`
	SessionID string `json:"session_id"`
	IsError   bool   `json:"is_error"`
	Usage     struct {
		Iterations []struct { // per call; usage's own totals add up every call of the turn
			Input         int `json:"input_tokens"`
			CacheRead     int `json:"cache_read_input_tokens"`
			CacheCreation int `json:"cache_creation_input_tokens"`
		} `json:"iterations"`
	} `json:"usage"`
}

// contextTokens is how big the session is after the turn: the last call's whole input.
func (r claudeResult) contextTokens() int {
	it := r.Usage.Iterations
	if len(it) == 0 {
		return 0
	}
	last := it[len(it)-1]
	return last.Input + last.CacheRead + last.CacheCreation
}

// scope is where an agent's turn runs.
type scope struct {
	dir   string   // the folder Claude works in
	root  string   // the workspace, where an agent's memory file lives
	env   []string // what the turn's tools are told about it
	about string   // what the system prompt says about it
}

// scope is where a turn in project runs: in the project's folder, or for "" in the workspace
// root, whose subfolders are the projects. Only a project's turn has an outbox.
func (c *Config) scope(project string) (scope, error) {
	if project == "" {
		return scope{dir: c.WorkspaceRoot, root: c.WorkspaceRoot, env: []string{"AGENTROOM_PROJECT="},
			about: "You are working in the workspace folder " + c.WorkspaceRoot +
				". Each of its direct subfolders is a project."}, nil
	}
	dir, err := c.ProjectDir(project)
	if err != nil {
		return scope{}, err
	}
	outbox, err := c.OutboxDir(project)
	if err != nil {
		return scope{}, err
	}
	return scope{dir: dir, root: c.WorkspaceRoot, env: []string{"AGENTROOM_OUTBOX=" + outbox, "AGENTROOM_PROJECT=" + project},
		about: "You are working in the project folder " + dir + " (project name: " + project + ")." +
			" Stay inside this folder; other projects in the workspace are off limits."}, nil
}

// askClaude runs Claude Code headless as one agent, for a turn in project ("" for the workspace,
// see scope). Sessions are kept per agent AND per room, so contexts never mix between repos.
func askClaude(ctx context.Context, cfg *Config, t Turn) (Reply, error) {
	a, project, prompt := t.Agent, t.Project, t.Prompt
	if t.ReadOnly {
		a = claudeReadOnly(*a)
	}
	var out claudeResult
	sc, err := cfg.scope(project)
	if err != nil {
		return Reply{}, err
	}
	dir := sc.dir
	system, err := sc.system(a)
	if err != nil {
		return Reply{}, err
	}
	// The agent's own prompt: a read-only turn adds what its settings sources would have loaded.
	stamp := sc.promptStamp(a, system)
	sessionID, err := resumable(t.Session, stamp)
	if err != nil {
		return Reply{}, err
	}
	var readOnly []string // Claude Code skips the settings files, and the allow rules in them
	if t.ReadOnly {
		account := accountDir(cfg, project)
		settings, accountSafe, err := readOnlySettings(account, dir, slices.Concat(a.AddDirs, skillFolders(a.Skills)))
		if err != nil {
			return Reply{}, err
		}
		// A safe account loads as the user source, with its skills, CLAUDE.md and rules.
		// Otherwise no source loads, and agentroom passes on what it can of the account itself.
		sources, inline := "user", ""
		if !accountSafe {
			sources, inline = "", account
			log.Printf("%s@%s: read-only turn without account skills: %s allows tools", a.Name, project,
				filepath.Join(account, "settings.json"))
		}
		system += claudeMdFiles(inline, dir) // the project source loads them, and this turn skips it
		readOnly = []string{"--setting-sources", sources, "--settings", settings}
	}
	args := []string{"-p", prompt, "--output-format", "json", "--append-system-prompt", system}
	if a.Model != "" {
		args = append(args, "--model", a.Model)
	}
	allowed := a.AllowedTools
	if !t.ReadOnly {
		allowed = withMemoryTool(allowed)
	}
	if allowed != "" {
		args = append(args, "--allowedTools", allowed)
	}
	if a.DisallowedTools != "" {
		args = append(args, "--disallowedTools", a.DisallowedTools)
	}
	args = append(args, readOnly...)
	for _, d := range a.AddDirs {
		args = append(args, "--add-dir", expandHome(d))
	}
	for _, d := range skillFolders(a.Skills) { // Claude reads only the folders it is given
		args = append(args, "--add-dir", d)
	}
	if sessionID != "" {
		args = append(args, "--resume", sessionID)
	}

	turnEnv := cfg.ClaudeEnv(project)
	if t.ReadOnly {
		turnEnv = append(turnEnv, "AGENTROOM_READONLY=1")
	}
	stdout, stderr, ctxErr, err := runAgent(ctx, cfg, a, sc, cfg.ClaudeBin, args, turnEnv)
	if err != nil {
		if sessionID != "" && strings.Contains(string(stderr), "No conversation found") {
			return Reply{}, errSessionGone
		}
		return Reply{}, claudeFailure(ctxErr, cfg.TimeoutMin, accountDir(cfg, project), err, stdout, stderr)
	}
	if err := json.Unmarshal(stdout, &out); err != nil {
		return Reply{}, fmt.Errorf("Claude's answer couldn't be read (%v): %s", err, tail(string(stdout), 300))
	}
	if out.IsError {
		return Reply{}, claudeFailure(nil, cfg.TimeoutMin, accountDir(cfg, project), nil, stdout, stderr)
	}
	return Reply{Text: out.Result, Session: out.SessionID + "@" + stamp, Context: out.contextTokens()}, nil
}

// readOnlyTools are the tools a turn another agent started may keep. WebSearch is on it: it
// changes nothing. WebFetch isn't: it could send data out in a URL that agent's message wrote.
var readOnlyTools = []string{"Read", "Grep", "Glob", "Skill", "WebSearch",
	"Bash(git log", "Bash(git diff", "Bash(git show", "Bash(git status",
	"Bash(noodle status", "Bash(noodle worktree list", "Bash(go test", "Bash(go vet"}

// claudeReadOnly is the agent's config for a Claude turn another agent started. It keeps only
// the allowed tools that can't change anything, so an entry it doesn't know is dropped, and
// denies edits outright.
func claudeReadOnly(a AgentConfig) *AgentConfig {
	var keep []string
	for _, t := range strings.Split(a.AllowedTools, ",") {
		t = strings.TrimSpace(t)
		if isReadOnly(t) {
			keep = append(keep, t)
		}
	}
	a.AllowedTools = strings.Join(keep, ",")
	deny := "Edit,Write,NotebookEdit"
	if a.DisallowedTools != "" {
		deny = a.DisallowedTools + "," + deny
	}
	a.DisallowedTools = deny
	return &a
}

// isReadOnly matches "Read" exactly, and "Bash(git log" only as a whole command:
// "Bash(git log:*)" matches, "Bash(git logs:*)" doesn't.
func isReadOnly(tool string) bool {
	for _, ro := range readOnlyTools {
		if !strings.HasPrefix(ro, "Bash(") {
			if tool == ro {
				return true
			}
			continue
		}
		if strings.HasPrefix(tool, ro) && len(tool) > len(ro) && strings.ContainsRune(": )", rune(tool[len(ro)])) {
			return true
		}
	}
	return false
}

// readOnlySettings is the --settings JSON of a read-only turn, and whether the account's
// settings.json is safe for Claude Code to load: it has no allow rules and no permission mode,
// so it can't add tools. A missing file is safe. An unsafe one goes into the JSON without its
// allow rules and permission mode. The JSON also carries every deny rule and hook of the
// project's settings files, which the turn doesn't load, so --allowedTools alone decides what may run.
func readOnlySettings(account, dir string, addDirs []string) (string, bool, error) {
	settings := map[string]any{}
	deny := []any{}
	hooks := map[string][]any{} // event -> its hooks, from each file in turn
	accountSafe := true
	for i, f := range []string{filepath.Join(account, "settings.json"),
		filepath.Join(dir, ".claude", "settings.json"), filepath.Join(dir, ".claude", "settings.local.json")} {
		raw, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var s map[string]any
		if err == nil {
			err = json.Unmarshal(raw, &s)
		}
		if err != nil {
			return "", false, fmt.Errorf("read-only turn: %s: %v", f, err)
		}
		p, _ := s["permissions"].(map[string]any)
		if i == 0 {
			allow, _ := p["allow"].([]any)
			_, mode := p["defaultMode"]
			_, sandbox := s["sandbox"] // its write paths would merge with the sandbox below
			if accountSafe = len(allow) == 0 && !mode && !sandbox; accountSafe {
				continue // Claude Code loads it
			}
			settings = s
		}
		d, _ := p["deny"].([]any)
		deny = append(deny, d...)
		h, _ := s["hooks"].(map[string]any)
		for event, list := range h {
			if l, _ := list.([]any); len(l) > 0 {
				hooks[event] = append(hooks[event], l...)
			}
		}
	}
	settings["permissions"] = map[string]any{"deny": deny}
	settings["sandbox"] = readOnlySandbox(dir, addDirs)
	if len(hooks) > 0 {
		settings["hooks"] = hooks
	}
	raw, err := json.Marshal(settings)
	return string(raw), accountSafe, err
}

// readOnlySandbox runs a read-only turn's shell commands where they can't write to the project
// or the agent's add_dirs, so a test or a flag like `git diff --output` can't change files.
// Go's build cache stays writable for `go test`. Without bubblewrap the turn fails instead of
// running unsandboxed, and the sandbox never approves a command --allowedTools doesn't.
// Paths are absolute: Claude Code resolves a relative path in inline --settings JSON against
// its own temp folder, not the project, so "." would leave the project writable.
func readOnlySandbox(dir string, addDirs []string) map[string]any {
	deny := []any{dir}
	for _, d := range addDirs {
		deny = append(deny, expandHome(d))
	}
	cache := os.Getenv("GOCACHE")
	if cache == "" {
		if d, err := os.UserCacheDir(); err == nil {
			cache = filepath.Join(d, "go-build")
		}
	}
	fs := map[string]any{"denyWrite": deny}
	if cache != "" {
		fs["allowWrite"] = []any{cache}
	}
	return map[string]any{"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false,
		"autoAllowBashIfSandboxed": false, "filesystem": fs}
}

// accountDir is the Claude Code config folder the project's agents run on.
func accountDir(cfg *Config, project string) string {
	if env := cfg.ClaudeEnv(project); env != nil {
		return strings.TrimPrefix(env[0], "CLAUDE_CONFIG_DIR=")
	}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return expandHome("~/.claude")
}

// claudeMdFiles is the instruction files the project setting source loads, which a read-only
// turn skips: CLAUDE.md in each parent folder, the project's CLAUDE.md, .claude/CLAUDE.md,
// CLAUDE.local.md and .claude/rules, and the files they @import. Unless account is "", it
// starts with the account's CLAUDE.md and rules, which only the user source loads.
func claudeMdFiles(account, dir string) string {
	var files []string
	if account != "" {
		files = append([]string{filepath.Join(account, "CLAUDE.md")}, ruleFiles(filepath.Join(account, "rules"))...)
	}
	var parents []string
	for p := dir; p != filepath.Dir(p); {
		p = filepath.Dir(p)
		parents = append(parents, filepath.Join(p, "CLAUDE.md"))
	}
	slices.Reverse(parents) // from / down, as Claude Code loads them
	files = append(files, parents...)
	files = append(files, filepath.Join(dir, "CLAUDE.md"), filepath.Join(dir, ".claude", "CLAUDE.md"),
		filepath.Join(dir, "CLAUDE.local.md"))
	files = append(files, ruleFiles(filepath.Join(dir, ".claude", "rules"))...)

	var out strings.Builder
	seen := map[string]bool{}
	var add func(f string, depth int)
	add = func(f string, depth int) {
		if seen[f] {
			return
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			return
		}
		seen[f] = true
		out.WriteString("\n\nContents of " + f + ":\n\n" + string(raw))
		if depth < 5 { // Claude Code follows imports 5 deep
			for _, imp := range imports(f, string(raw)) {
				add(imp, depth+1)
			}
		}
	}
	for _, f := range files {
		add(f, 0)
	}
	return out.String()
}

// ruleFiles is the .md files under a rules folder that always load. A rule whose frontmatter
// has paths: loads only once Claude works on those paths, so it's left out.
func ruleFiles(dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		raw, err := os.ReadFile(p)
		front, ok := strings.CutPrefix(string(raw), "---\n")
		front, _, _ = strings.Cut("\n"+front, "\n---")
		if err == nil && !(ok && strings.Contains(front, "\npaths:")) {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// imports is the files that text, read from file f, @imports: each @path token at the start
// of a line or after whitespace, outside ``` fences, that names an existing file. A relative
// path starts at f's folder. A token that names no file, like an @mention, is no import.
func imports(f, text string) []string {
	var out []string
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		for _, token := range strings.Fields(line) {
			p, ok := strings.CutPrefix(token, "@")
			if !ok || p == "" {
				continue
			}
			if p = expandHome(p); !filepath.IsAbs(p) {
				p = filepath.Join(filepath.Dir(f), p)
			}
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				out = append(out, p)
			}
		}
	}
	return out
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) { // never start inside a character
		s = s[1:]
	}
	return "…" + s
}
