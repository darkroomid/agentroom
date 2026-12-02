package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// errSessionGone means the saved --resume session no longer exists in Claude Code.
var errSessionGone = errors.New("saved Claude session no longer exists")

type claudeResult struct {
	Result    string `json:"result"`
	SessionID string `json:"session_id"`
	IsError   bool   `json:"is_error"`
}

// AskClaude runs Claude Code headless inside one project as one agent.
// Sessions are kept per agent AND per project, so contexts never mix between repos.
func AskClaude(ctx context.Context, cfg *Config, a *AgentConfig, project, sessionID, prompt string) (claudeResult, error) {
	var out claudeResult
	dir, err := cfg.ProjectDir(project)
	if err != nil {
		return out, err
	}
	outbox, err := cfg.OutboxDir(project)
	if err != nil {
		return out, err
	}
	rolePrompt, err := os.ReadFile(a.PromptFile)
	if err != nil {
		return out, fmt.Errorf("prompt file: %w", err)
	}

	system := string(rolePrompt) +
		"\n\nYou are working in the project folder " + dir + " (project name: " + project + ")." +
		" Stay inside this folder; other projects in the workspace are off limits."
	var readOnly []string
	if a.ReadOnly {
		account := accountDir(cfg, project)
		settings, accountSafe, err := readOnlySettings(account, dir)
		if err != nil {
			return out, err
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
	if a.AllowedTools != "" {
		args = append(args, "--allowedTools", a.AllowedTools)
	}
	if a.DisallowedTools != "" {
		args = append(args, "--disallowedTools", a.DisallowedTools)
	}
	args = append(args, readOnly...)
	for _, d := range a.AddDirs {
		args = append(args, "--add-dir", expandHome(d))
	}
	if sessionID != "" {
		args = append(args, "--resume", sessionID)
	}

	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutMin)*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, cfg.ClaudeBin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"AGENTROOM_OUTBOX="+outbox, "AGENTROOM_AGENT="+a.Name, "AGENTROOM_PROJECT="+project)
	cmd.Env = append(cmd.Env, cfg.ClaudeEnv(project)...)
	// Claude runs tools as child processes. On timeout or shutdown, kill the whole group:
	// killing only claude leaves its children running and holding the output pipe open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	if err := cmd.Run(); err != nil {
		if sessionID != "" && strings.Contains(stderr.String(), "No conversation found") {
			return out, errSessionGone
		}
		return out, fmt.Errorf("claude: %v: %s", err, tail(stderr.String(), 500))
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return out, fmt.Errorf("parse claude output: %v", err)
	}
	if out.IsError {
		return out, fmt.Errorf("claude returned an error: %s", tail(out.Result, 500))
	}
	return out, nil
}

// readOnlySettings is the --settings JSON of a read-only turn, and whether the account's
// settings.json is safe for Claude Code to load: it has no allow rules and no permission mode,
// so it can't add tools. A missing file is safe. An unsafe one goes into the JSON without its
// allow rules and permission mode. The JSON also carries every deny rule and hook of the
// project's settings files, which the turn doesn't load, so --allowedTools alone decides what may run.
func readOnlySettings(account, dir string) (string, bool, error) {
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
			if accountSafe = len(allow) == 0 && !mode; accountSafe {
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
	if len(hooks) > 0 {
		settings["hooks"] = hooks
	}
	raw, err := json.Marshal(settings)
	return string(raw), accountSafe, err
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

// claudeMdFiles is the account's CLAUDE.md, unless account is "", and the project's CLAUDE.md,
// as Claude Code would load them. @imports inside them are not followed.
func claudeMdFiles(account, dir string) string {
	var out string
	files := []string{filepath.Join(dir, "CLAUDE.md"), filepath.Join(dir, ".claude", "CLAUDE.md")}
	if account != "" {
		files = append([]string{filepath.Join(account, "CLAUDE.md")}, files...)
	}
	for _, f := range files {
		if raw, err := os.ReadFile(f); err == nil {
			out += "\n\nContents of " + f + ":\n\n" + string(raw)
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
