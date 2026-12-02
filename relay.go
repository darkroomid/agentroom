package main

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"
)

// caller is who addressed an agent: a human (zero value) or another agent, hops handoffs deep.
type caller struct {
	agent string
	hops  int
}

const (
	maxHops     = 2
	relayWindow = time.Minute
	relayLimit  = 6
)

// relay drops duplicate handoffs and caps handoffs per window. One chat, so the cap is per chat.
type relay struct {
	mu   sync.Mutex
	seen map[string]time.Time // from, to and text, NUL-joined -> when it was handed off
	sent []time.Time
}

func (g *relay) admit(from, to, text string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = map[string]time.Time{}
	}
	cutoff := now.Add(-relayWindow)
	for k, t := range g.seen {
		if t.Before(cutoff) {
			delete(g.seen, k)
		}
	}
	for len(g.sent) > 0 && g.sent[0].Before(cutoff) {
		g.sent = g.sent[1:]
	}
	k := from + "\x00" + to + "\x00" + text
	if _, dup := g.seen[k]; dup || len(g.sent) >= relayLimit {
		return false
	}
	g.seen[k] = now
	g.sent = append(g.sent, now)
	return true
}

// handOff runs each sibling agent that an agent's posted reply @mentions. Telegram never
// delivers one bot's messages to another, so agentroom passes them on itself. The post is
// already in the transcript, so the target reads it as one of its pending messages.
func (r *Room) handOff(ctx context.Context, from, project, text string, by caller, post int) {
	next := caller{agent: from, hops: by.hops + 1}
	for name, a := range r.cfg.Agents {
		if name == from || !mentions(text, a) {
			continue
		}
		switch {
		case next.hops > maxHops:
			log.Printf("%s@%s: not handing off to %s, the chain is already %d handoffs deep", from, project, name, by.hops)
		case !r.relay.admit(from, name, text, time.Now()):
			log.Printf("%s@%s: not handing off to %s, a duplicate or over %d handoffs in %v", from, project, name, relayLimit, relayWindow)
		default:
			r.runs.Add(1)
			go func() {
				defer r.runs.Done()
				r.runAgent(ctx, name, project, post, next) // answer under the post that asked
			}()
		}
	}
}

var readOnlyTools = []string{"Read", "Grep", "Glob", "Skill",
	"Bash(git log", "Bash(git diff", "Bash(git show", "Bash(git status",
	"Bash(noodle status", "Bash(noodle worktree list", "Bash(go test", "Bash(go vet"}

// readOnly is the agent's config for a turn another agent started. It keeps only the
// allowed tools that can't change anything, so an entry it doesn't know is dropped, denies
// edits outright, and marks the turn so Claude Code skips settings files and the allow rules in them.
func (a AgentConfig) readOnly() *AgentConfig {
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
	a.ReadOnly = true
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
