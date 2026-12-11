package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A resumed session keeps the system prompt it started with, on Claude and on Grok alike:
// --append-system-prompt and --rules change nothing then. So a change to the agent's prompt,
// skills or rules starts a fresh session. Its own memory, which changes as it works and which
// it already knows, doesn't. A session saved before the prompt was stamped starts fresh once.
func TestASessionStartsFreshWhenItsPromptChanges(t *testing.T) {
	for _, c := range []struct{ provider, resumes, id, legacy string }{
		{"claude", "resumes", "fresh-1", "fresh-1"},
		{"grok", "grok.resumes", "g-1", "grok:g-1"},
	} {
		t.Run(c.provider, func(t *testing.T) {
			h := newHarness(t)
			if c.provider == "grok" {
				h.onGrok(t)
			}
			turn := func() {
				h.room.state.Append(h.project, "@me", "next?")
				h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
			}
			turn()
			turn() // unchanged: resumes
			mem := memoryPath(h.room.cfg.WorkspaceRoot, "product")
			os.MkdirAll(filepath.Dir(mem), 0o755)
			os.WriteFile(mem, []byte("- a note it saved\n"), 0o644)
			turn() // memory changed: resumes
			os.WriteFile(h.room.cfg.Agents["product"].PromptFile, []byte("role, edited\n"), 0o644)
			turn()                                                  // prompt changed: fresh
			turn()                                                  // resumes the fresh one
			h.room.state.SetSession("product", h.project, c.legacy) // saved before stamps
			turn()
			id := c.id + "\n"
			if got, want := h.read(c.resumes), "\n"+id+id+"\n"+id+"\n"; got != want {
				t.Errorf("resumed %q, want %q", got, want)
			}
		})
	}
}
