package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

// grokResult is what `grok -p --output-format json` prints: the answer, or on failure
// {"type":"error","message":…}.
type grokResult struct {
	Type      string   `json:"type"`
	Message   string   `json:"message"`
	Text      string   `json:"text"`
	SessionID string   `json:"sessionId"`
	NumTurns  int      `json:"num_turns"`
	Usage     struct { // totals over every model call of the turn
		Input         int `json:"input_tokens"`
		CacheRead     int `json:"cache_read_input_tokens"`
		CacheCreation int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

// grokReadTools are the only tools a read-only Grok turn gets: no shell, no edits.
const grokReadTools = "read_file,grep,list_dir"

// grokSkipTools are the ids `grok --disallowed-tools` removes. They are the calls
// that open another round after the answer (background await, MCP, a subagent, the
// JS cell). The names in a daemon log, such as AwaitShell, are not these ids.
const grokSkipTools = "Task,Execute,Await,GetMcpTools,CallMcpTool"

// askGrok runs xAI's Grok CLI headless as one agent. It reads XAI_API_KEY, or the login of
// `grok login`, from agentroom's environment.
func askGrok(ctx context.Context, cfg *Config, t Turn) (Reply, error) {
	a := t.Agent
	sc, err := cfg.scope(t.Project)
	if err != nil {
		return Reply{}, err
	}
	system, err := sc.system(a)
	if err != nil {
		return Reply{}, err
	}
	for _, d := range a.AddDirs {
		system += "\nYou may also work in " + expandHome(d) + "."
	}
	// The Claude account's instructions, then the project's, as a Claude turn reads them. Grok
	// reads ~/.claude's itself, but not those of another account claude_config_dir names.
	account := accountDir(cfg, t.Project)
	if account == expandHome("~/.claude") {
		account = ""
	}
	system += claudeMdFiles(account, sc.dir)
	stamp := sc.promptStamp(a, system)
	session, err := resumable(t.Session, stamp)
	if err != nil {
		return Reply{}, err
	}
	// Exit when the first turn ends. A background shell and the follow-up turn it
	// starts otherwise hold the process, and the room posts nothing until it exits.
	args := []string{"--no-auto-update", "--no-wait-for-background",
		"-p", t.Prompt, "--output-format", "json", "--rules", system, "--cwd", sc.dir,
		"--disallowed-tools", grokSkipTools}
	if a.Model != "" {
		args = append(args, "--model", a.Model)
	}
	if t.ReadOnly {
		args = append(args, "--tools", grokReadTools)
	}
	allowed := a.AllowedTools
	if !t.ReadOnly {
		allowed = withMemoryTool(allowed)
	}
	for _, r := range grokRules(allowed) {
		args = append(args, "--allow", r)
	}
	for _, r := range grokRules(a.DisallowedTools) {
		args = append(args, "--deny", r)
	}
	if session != "" {
		args = append(args, "--resume", session)
	}

	var turnEnv []string
	if t.ReadOnly {
		turnEnv = []string{"AGENTROOM_READONLY=1"}
	}
	stdout, stderr, ctxErr, runErr := runAgent(ctx, cfg, a, sc, cfg.GrokBin, args, turnEnv)
	var res grokResult
	parseErr := json.Unmarshal(stdout, &res)
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return Reply{}, fmt.Errorf("Grok didn't finish within %d minutes (timeout_minutes in config.yaml), so I stopped the turn. "+
			"Ask again, maybe for a smaller step.", cfg.TimeoutMin)
	case errors.Is(ctxErr, context.Canceled):
		return Reply{}, errors.New("the turn was stopped: agentroom is shutting down")
	}
	var exit *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exit) {
		return Reply{}, fmt.Errorf("the Grok CLI couldn't start: %v\nInstall it, or set grok_bin in config.yaml.", runErr)
	}
	if runErr != nil || res.Type == "error" {
		reason := strings.TrimSpace(res.Message)
		if reason == "" {
			reason = cliError(string(stderr))
		}
		if session != "" && grokNoSession.MatchString(reason) {
			return Reply{}, errSessionGone
		}
		return Reply{}, fmt.Errorf("Grok failed: %s", reason)
	}
	if parseErr != nil {
		return Reply{}, fmt.Errorf("Grok's answer couldn't be read (%v): %s", parseErr, tail(string(stdout), 300))
	}
	u := res.Usage
	// The usage adds up every call of the turn, so its average call stands in for the last one.
	size := (u.Input + u.CacheRead + u.CacheCreation) / max(res.NumTurns, 1)
	return Reply{Text: res.Text, Session: res.SessionID + "@" + stamp, Context: size}, nil
}

// grokNoSession is how the CLI says the session to --resume doesn't exist.
var grokNoSession = regexp.MustCompile(`(?i)session.*(not found|no such|does not exist|doesn't exist)|no (such )?session`)

// grokRules turns a Claude Code tool list into Grok's --allow/--deny rules. Both write
// Tool(glob); Claude's "Bash(git log:*)" prefix is Grok's "Bash(git log*)". Grok has no rule
// for the other tools, which are left out.
func grokRules(tools string) []string {
	var rules []string
	for _, t := range strings.Split(tools, ",") {
		t = strings.TrimSpace(t)
		name, _, _ := strings.Cut(t, "(")
		switch name {
		case "Bash", "Edit", "Write", "Read", "Grep", "WebFetch":
			rules = append(rules, strings.Replace(t, ":*)", "*)", 1))
		}
	}
	return rules
}
