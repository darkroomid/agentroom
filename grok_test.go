package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeGrok stands in for the grok binary, with the output shapes xAI documents for
// `grok -p --output-format json`. Each run leaves its arguments, one per line, in "grok.args",
// its --rules in "grok.rules" and its folder in "grok.cwd", and adds the session it resumed
// ("" for none) to "grok.resumes". A "grok.mode" of "error" fails with Grok's error object; a
// --resume of session "dead" fails as a missing session does; otherwise it answers "grok here"
// as session "g-1".
const fakeGrok = `#!/bin/sh
dir=$(dirname "$0")
: > "$dir/grok.args"; resume=""
for a in "$@"; do printf '%s\n' "$a" >> "$dir/grok.args"; done
while [ $# -gt 0 ]; do
  case "$1" in --rules) printf '%s' "$2" > "$dir/grok.rules"; shift;; --resume) resume="$2"; shift;; esac
  shift
done
pwd -P > "$dir/grok.cwd"; printf '%s\n' "$resume" >> "$dir/grok.resumes"
if [ "$(cat "$dir/grok.mode" 2>/dev/null)" = error ]; then echo '{"type":"error","message":"Invalid API key"}'; exit 1; fi
if [ "$resume" = dead ]; then echo '{"type":"error","message":"Session not found: dead"}'; exit 1; fi
echo '{"text":"grok here","stopReason":"end_turn","sessionId":"g-1","num_turns":2,"usage":{"input_tokens":10,"cache_read_input_tokens":3990,"output_tokens":5}}'
`

// onGrok switches the harness's product agent to Grok, run by fakeGrok.
func (h *harness) onGrok(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.bin, "grok"), []byte(fakeGrok), 0o755); err != nil {
		t.Fatal(err)
	}
	h.room.cfg.GrokBin = filepath.Join(h.bin, "grok")
	h.room.cfg.Agents["product"].Provider = "grok"
}

func (h *harness) read(name string) string {
	raw, _ := os.ReadFile(filepath.Join(h.bin, name))
	return string(raw)
}

func TestGrokAgentAnswersAndKeepsItsSession(t *testing.T) {
	h := newHarness(t)
	h.onGrok(t)
	ctx := context.Background()
	h.room.state.Append(h.project, "@me", "status?")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	h.room.state.Append(h.project, "@me", "and now?")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})

	if msgs := h.tg.messages(); len(msgs) != 2 || msgs[0] != "[proj] grok here" {
		t.Errorf("group got %q, want Grok's answers", msgs)
	}
	if got := h.read("grok.resumes"); got != "\ng-1\n" {
		t.Errorf("resumed %q, want a new session, then g-1", got)
	}
	if got := h.room.state.Session("product", h.project); !strings.HasPrefix(got, "grok:g-1@") {
		t.Errorf("saved session %q, want grok:g-1 with its prompt's stamp", got)
	}
	proj := filepath.Join(h.room.cfg.WorkspaceRoot, "proj")
	if got := strings.TrimSpace(h.read("grok.cwd")); got != proj {
		t.Errorf("ran in %q, want %q", got, proj)
	}
	if rules := h.read("grok.rules"); !strings.HasPrefix(rules, "role") || !strings.Contains(rules, proj) {
		t.Errorf("--rules lacks the role prompt or the project folder: %q", rules)
	}
	args := h.read("grok.args")
	if strings.Contains(args, "--tools") {
		t.Errorf("a turn a person started has its tools cut:\n%s", args)
	}
	assertGrokHeadless(t, args)
}

// A session saved under one provider is never resumed by another.
func TestAnotherProvidersSessionIsNotResumed(t *testing.T) {
	h := newHarness(t)
	h.onGrok(t)
	h.room.state.SetSession("product", h.project, "fresh-1") // Claude's
	h.room.state.Append(h.project, "@me", "status?")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	if got := h.read("grok.resumes"); got != "\n" {
		t.Errorf("Grok resumed %q, want a new session", got)
	}

	h.room.cfg.Agents["product"].Provider = "" // back to Claude, with Grok's session saved
	h.room.state.Append(h.project, "@me", "and now?")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	if got := h.read("resumes"); got != "\n" {
		t.Errorf("Claude resumed %q, want a new session", got)
	}
	if got := h.room.state.Session("product", h.project); !strings.HasPrefix(got, "fresh-1@") {
		t.Errorf("saved session %q, want Claude's fresh-1", got)
	}
}

// A turn another agent started gets only Grok's read tools.
func TestReadOnlyGrokTurnGetsOnlyReadTools(t *testing.T) {
	h := newHarness(t)
	h.onGrok(t)
	h.addAgent(&AgentConfig{Name: "engineer"})
	h.room.state.Append(h.project, "engineer", "@pm_bot is the spec done?")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{agent: "engineer", hops: 1})
	raw := h.read("grok.args")
	args := strings.Split(raw, "\n")
	if i := slices.Index(args, "--tools"); i < 0 || args[i+1] != grokReadTools {
		t.Errorf("read-only turn ran with %q", args)
	}
	assertGrokHeadless(t, raw)
}

// assertGrokHeadless checks the flags that keep a headless turn from waiting on
// IDE background work. The value after --disallowed-tools is one argument.
func assertGrokHeadless(t *testing.T, raw string) {
	t.Helper()
	args := strings.Split(raw, "\n")
	if !slices.Contains(args, "--no-wait-for-background") {
		t.Errorf("headless turn missing --no-wait-for-background:\n%s", raw)
	}
	i := slices.Index(args, "--disallowed-tools")
	if i < 0 || i+1 >= len(args) || args[i+1] != grokSkipTools {
		t.Errorf("headless turn disallowed %q, want %s", args, grokSkipTools)
	}
}

func TestGrokErrorIsShown(t *testing.T) {
	h := newHarness(t)
	h.onGrok(t)
	os.WriteFile(filepath.Join(h.bin, "grok.mode"), []byte("error"), 0o644)
	h.room.state.Append(h.project, "@me", "status?")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	if msgs := h.tg.messages(); len(msgs) != 1 || !strings.Contains(msgs[0], "Grok failed: Invalid API key") {
		t.Errorf("group got %q, want Grok's error", msgs)
	}
}

func TestGrokMissingSessionStartsFresh(t *testing.T) {
	h := newHarness(t)
	h.onGrok(t)
	h.room.state.Append(h.project, "@me", "hello")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	_, stamp, _ := strings.Cut(h.room.state.Session("product", h.project), "@")
	h.room.state.SetSession("product", h.project, "grok:dead@"+stamp) // same prompt, session gone
	os.Remove(filepath.Join(h.bin, "grok.resumes"))
	h.room.state.Append(h.project, "@me", "status?")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	if got := h.read("grok.resumes"); got != "dead\n\n" {
		t.Errorf("resumed %q, want dead, then a new session", got)
	}
	if msgs := h.tg.messages(); len(msgs) != 2 || msgs[1] != "[proj] grok here" {
		t.Errorf("group got %q, want the answer from the new session", msgs)
	}
}

func TestGrokRulesFromClaudeToolLists(t *testing.T) {
	got := grokRules("Read, Bash(git log:*),Glob,Edit(docs/**),mcp__x__y")
	if want := []string{"Read", "Bash(git log*)", "Edit(docs/**)"}; !slices.Equal(got, want) {
		t.Errorf("grokRules = %q, want %q", got, want)
	}
}

func TestConfigChecksTheProvider(t *testing.T) {
	t.Setenv("TG_TEST_TOKEN", "1:x")
	load := func(provider string) error {
		p := filepath.Join(t.TempDir(), "config.yaml")
		os.WriteFile(p, []byte("chat_id: 1\nallowed_users: [7]\nworkspace_root: "+t.TempDir()+"\nlistener: product\n"+
			"agents:\n  product: {token_env: TG_TEST_TOKEN, provider: "+provider+"}\n"), 0o644)
		_, err := LoadConfig(p)
		return err
	}
	if err := load("grok"); err != nil {
		t.Errorf("provider grok: %v", err)
	}
	if err := load("nope"); err == nil || !strings.Contains(err.Error(), "agent product") || !strings.Contains(err.Error(), "nope") {
		t.Errorf("provider nope: %v", err)
	}
}

// A Grok turn reads the instructions a Claude turn reads: the CLAUDE.md and rules of the
// account claude_config_dir names. Grok finds ~/.claude's on its own, not that account's.
func TestGrokTurnGetsTheClaudeAccountsInstructions(t *testing.T) {
	h := newHarness(t)
	h.onGrok(t)
	account := t.TempDir()
	os.MkdirAll(filepath.Join(account, "rules"), 0o755)
	os.WriteFile(filepath.Join(account, "CLAUDE.md"), []byte("account-wide note"), 0o644)
	os.WriteFile(filepath.Join(account, "rules", "planning.md"), []byte("plan through poteto-mode"), 0o644)
	os.WriteFile(filepath.Join(account, "rules", "go-only.md"), []byte("---\npaths: [\"**/*.go\"]\n---\nscoped rule"), 0o644)
	h.room.cfg.ClaudeConfigDir = account

	h.room.state.Append(h.project, "@me", "plan item 3")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})

	rules := h.read("grok.rules")
	for _, want := range []string{"account-wide note", "plan through poteto-mode"} {
		if !strings.Contains(rules, want) {
			t.Errorf("--rules lacks %q:\n%s", want, rules)
		}
	}
	if strings.Contains(rules, "scoped rule") {
		t.Errorf("--rules has a paths: rule, which Claude loads only for matching files:\n%s", rules)
	}
}

// Grok reads ~/.claude's instructions itself, so a turn on that account doesn't get them twice.
func TestGrokTurnLeavesTheDefaultAccountToGrok(t *testing.T) {
	h := newHarness(t)
	h.onGrok(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.MkdirAll(filepath.Join(home, ".claude", "rules"), 0o755)
	os.WriteFile(filepath.Join(home, ".claude", "rules", "mine.md"), []byte("grok loads this itself"), 0o644)
	h.room.cfg.ClaudeConfigDir = ""

	h.room.state.Append(h.project, "@me", "hi")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})

	if rules := h.read("grok.rules"); strings.Contains(rules, "grok loads this itself") {
		t.Errorf("--rules repeats ~/.claude's rules, which Grok reads on its own:\n%s", rules)
	}
}
