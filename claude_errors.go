package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A failed turn's error is posted in the group as is, so it says what happened and what to do.
// Claude Code reports a failure in its JSON result on stdout (is_error, result,
// api_error_status) and exits 1; stderr holds at most an internal tag, or a CLI error such as
// a session busy elsewhere.

var (
	// "You've hit your 5-hour limit · resets 2:40pm (Asia/Jakarta)"
	usageLimit = regexp.MustCompile(`(?i)hit your\s+(.*?)\s*limit(?:\s*·\s*resets\s+(.+))?`)
	// Older CLIs: "Claude AI usage limit reached|1764835200"
	usageLimitAt = regexp.MustCompile(`(?i)usage limit reached\|(\d+)`)
	notLoggedIn  = regexp.MustCompile(`(?i)/login|not logged in|invalid api key|oauth token|authentication`)
)

const keptNote = "Your messages are kept: mention me again after that and I'll pick them up."

// claudeFailure is why a turn failed, said for the group. ctxErr is the turn's context error,
// timeout its limit in minutes, account the Claude Code config folder it ran on.
func claudeFailure(ctxErr error, timeout int, account string, runErr error, stdout, stderr []byte) error {
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return fmt.Errorf("Claude didn't finish within %d minutes (timeout_minutes in config.yaml), so I stopped the turn. "+
			"Ask again, maybe for a smaller step.", timeout)
	case errors.Is(ctxErr, context.Canceled):
		return errors.New("the turn was stopped: agentroom is shutting down")
	}
	var exit *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exit) {
		return fmt.Errorf("Claude Code couldn't start: %v\nSet claude_bin in config.yaml, or fix the service's PATH.", runErr)
	}
	var res struct {
		Result string `json:"result"`
		Status int    `json:"api_error_status"`
	}
	json.Unmarshal(stdout, &res) // no JSON: the reason is on stderr
	reason := strings.TrimSpace(res.Result)
	if reason == "" {
		reason = cliError(string(stderr))
	}
	if m := usageLimit.FindStringSubmatch(reason); m != nil {
		which := strings.TrimSpace(m[1] + " usage limit")
		if m[2] == "" {
			return fmt.Errorf("Claude's %s is reached (%q). %s", which, reason, keptNote)
		}
		return fmt.Errorf("Claude's %s is reached. It resets %s. %s", which, strings.TrimSpace(m[2]), keptNote)
	}
	if m := usageLimitAt.FindStringSubmatch(reason); m != nil {
		at, _ := strconv.ParseInt(m[1], 10, 64)
		return fmt.Errorf("Claude's usage limit is reached. It resets %s. %s", time.Unix(at, 0).Format("Mon 15:04 MST"), keptNote)
	}
	status := ""
	if res.Status != 0 {
		status = fmt.Sprintf(" (HTTP %d)", res.Status)
	}
	switch {
	case reason == "":
		return fmt.Errorf("Claude Code stopped (%v) without saying why. The service log may say more: journalctl --user -u agentroom", runErr)
	case res.Status == 401 || notLoggedIn.MatchString(reason):
		return fmt.Errorf("Claude can't log in%s: %s\nLog this project's account in again: CLAUDE_CONFIG_DIR=%s claude, then /login.", status, reason, account)
	case res.Status == 429:
		return fmt.Errorf("Claude's API is rate-limiting requests%s: %s\nTry again in a minute.", status, reason)
	case res.Status >= 500 || strings.Contains(strings.ToLower(reason), "overloaded"):
		return fmt.Errorf("Anthropic's API is having trouble%s: %s\nThat usually passes; try again in a few minutes.", status, reason)
	}
	return fmt.Errorf("Claude failed%s: %s", status, tail(reason, 600))
}

// cliError is what Claude Code wrote on stderr, without its internal [claude-code:…] tags and
// "Error: " prefix.
func cliError(stderr string) string {
	var lines []string
	for _, l := range strings.Split(stderr, "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "Error: "))
		if l != "" && !strings.HasPrefix(l, "[claude-code:") {
			lines = append(lines, l)
		}
	}
	return tail(strings.Join(lines, "\n"), 600)
}
