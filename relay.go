package main

import (
	"context"
	"log"
	"strconv"
	"sync"
	"time"
)

// caller is who addressed an agent: a human (no agent) or another agent, hops handoffs deep.
// chain is the ID of the message that started the chain: a human's message or an outbox post.
type caller struct {
	agent   string
	hops    int
	chain   int
	task    string // a job agentroom gives the agent itself, such as writing a tech spec
	routine string // set when that job is a routine: the reply is prefixed, and a failure is one line
}

const (
	maxHops     = 2
	relayWindow = time.Minute
	relayLimit  = 6
)

// relay drops duplicate handoffs within a chain and caps handoffs per room per window.
type relay struct {
	mu   sync.Mutex
	seen map[string]time.Time   // chain, from, to and text, NUL-joined -> when it was handed off
	sent map[string][]time.Time // room -> when each handoff in the window was admitted
}

func (g *relay) admit(room string, chain int, from, to, text string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = map[string]time.Time{}
	}
	if g.sent == nil {
		g.sent = map[string][]time.Time{}
	}
	cutoff := now.Add(-relayWindow)
	for k, t := range g.seen {
		if t.Before(cutoff) {
			delete(g.seen, k)
		}
	}
	sent := g.sent[room]
	for len(sent) > 0 && sent[0].Before(cutoff) {
		sent = sent[1:]
	}
	k := strconv.Itoa(chain) + "\x00" + from + "\x00" + to + "\x00" + text
	if _, dup := g.seen[k]; dup || len(sent) >= relayLimit {
		g.sent[room] = sent
		return false
	}
	g.seen[k] = now
	g.sent[room] = append(sent, now)
	return true
}

// handOff runs each sibling agent in chat that an agent's posted reply @mentions. Telegram never
// delivers one bot's messages to another, so agentroom passes them on itself. The post is
// already in the transcript, so the target reads it as one of its pending messages.
func (r *Room) handOff(ctx context.Context, from string, chat Chat, text string, by caller, post int) {
	room := chat.Key()
	next := caller{agent: from, hops: by.hops + 1, chain: by.chain}
	if next.chain == 0 { // an outbox post starts its own chain
		next.chain = post
	}
	for name, a := range r.cfg.Agents {
		if name == from || !mentions(text, a) || !r.inChat(chat, name) {
			continue
		}
		switch {
		case next.hops > maxHops:
			log.Printf("%s@%s: not handing off to %s, the chain is already %d handoffs deep", from, room, name, by.hops)
		case !r.relay.admit(room, next.chain, from, name, text, time.Now()):
			log.Printf("%s@%s: not handing off to %s, a duplicate in its chain or over %d handoffs in %v", from, room, name, relayLimit, relayWindow)
		default:
			r.runs.Add(1)
			go func() {
				defer r.runs.Done()
				r.runAgent(ctx, name, chat, post, next) // answer under the post that asked
			}()
		}
	}
}
