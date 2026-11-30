package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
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

	args := []string{"-p", prompt,
		"--output-format", "json",
		"--append-system-prompt", string(rolePrompt) +
			"\n\nYou are working in the project folder " + dir + " (project name: " + project + ")." +
			" Stay inside this folder; other projects in the workspace are off limits.",
	}
	if a.AllowedTools != "" {
		args = append(args, "--allowedTools", a.AllowedTools)
	}
	if a.DisallowedTools != "" {
		args = append(args, "--disallowedTools", a.DisallowedTools)
	}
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
