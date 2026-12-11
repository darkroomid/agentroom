package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Turn is one agent's turn in a room, for whichever provider runs it.
type Turn struct {
	Agent    *AgentConfig
	Project  string // "" for the workspace, see scope
	Session  string // the provider's session to resume; "" starts a new one
	Prompt   string
	ReadOnly bool // another agent started the turn, so it may change nothing
}

// Reply is what a turn answers.
type Reply struct {
	Text    string
	Session string // the session to resume next turn
	Context int    // how many tokens the session holds after the turn
}

// provider runs a turn with one AI provider's agent CLI. A read-only turn is the provider's to
// enforce: one that can't refuses the turn rather than run it with full permissions.
type provider func(ctx context.Context, cfg *Config, t Turn) (Reply, error)

var providers = map[string]provider{"claude": askClaude, "grok": askGrok}

func providerNames() []string {
	var names []string
	for n := range providers {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// errSessionGone means the provider no longer has the saved session.
var errSessionGone = errors.New("saved session no longer exists")

// The state saves a session as "<provider>:<id>"; a bare id is Claude's, as saved before agents
// had providers.
func savedSession(provider, id string) string {
	if id == "" || provider == "claude" {
		return id
	}
	return provider + ":" + id
}

// sessionOf is the id of saved if it is provider's session, else "".
func sessionOf(saved, provider string) string {
	p, id, ok := strings.Cut(saved, ":")
	if !ok {
		p, id = "claude", saved
	}
	if p != provider {
		return ""
	}
	return id
}

// system is the system prompt an agent's turn adds: its role prompt and where it works.
func (sc scope) system(a *AgentConfig) (string, error) {
	role, err := os.ReadFile(a.PromptFile)
	if err != nil {
		return "", fmt.Errorf("prompt file: %w", err)
	}
	return string(role) + "\n\n" + sc.about + memoryPrompt(sc.root, a.Name) + skillIndex(a.Skills), nil
}

// runAgent runs an agent CLI for one turn in sc, with agentroom's environment for its tools.
// ctxErr says whether the turn timed out or was stopped.
func runAgent(ctx context.Context, cfg *Config, a *AgentConfig, sc scope, bin string, args, env []string) (stdout, stderr []byte, ctxErr, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutMin)*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = sc.dir
	cmd.Env = withoutEnv(os.Environ(), "AGENTROOM_AGENT", "AGENTROOM_WORKSPACE", "AGENTROOM_READONLY")
	cmd.Env = append(cmd.Env, "AGENTROOM_AGENT="+a.Name, "AGENTROOM_WORKSPACE="+cfg.WorkspaceRoot)
	cmd.Env = append(cmd.Env, sc.env...)
	if self, err := os.Executable(); err == nil { // Product files items with "agentroom backlog new"
		cmd.Env = append(cmd.Env, "PATH="+filepath.Dir(self)+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	cmd.Env = append(cmd.Env, env...)
	// The agent runs tools as child processes. On timeout or shutdown, kill the whole group:
	// killing only the agent leaves its children running and holding the output pipe open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.Bytes(), errOut.Bytes(), ctx.Err(), err
}

// withoutEnv drops keys so a later value is the one the process sees. The first copy of a
// variable wins, so appending alone would leave a parent value in place.
func withoutEnv(env []string, keys ...string) []string {
	drop := map[string]bool{}
	for _, k := range keys {
		drop[k] = true
	}
	var out []string
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if !drop[k] {
			out = append(out, e)
		}
	}
	return out
}

// A resumed session keeps the system prompt it started with, on Claude and on Grok:
// --append-system-prompt and --rules change nothing then. So a session is saved as
// "<id>@<stamp>", the stamp of its prompt, and a turn under another prompt starts a new one.

// errPromptChanged is a saved session that started under another system prompt.
var errPromptChanged = fmt.Errorf("%w: its system prompt changed", errSessionGone)

// promptStamp tells a's system prompt from another. Memory is left out: the agent writes it
// as it works, and already knows what it wrote.
func (sc scope) promptStamp(a *AgentConfig, system string) string {
	sum := sha256.Sum256([]byte(strings.Replace(system, memoryPrompt(sc.root, a.Name), "", 1)))
	return hex.EncodeToString(sum[:6])
}

// resumable is the id of saved, a session to resume under a prompt stamped stamp, or "" for a
// new session. One saved under another prompt, or before prompts were stamped, can't resume.
func resumable(saved, stamp string) (string, error) {
	id, was, _ := strings.Cut(saved, "@")
	if id != "" && was != stamp {
		return "", errPromptChanged
	}
	return id, nil
}
