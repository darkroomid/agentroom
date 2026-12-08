package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// /noodle start reads the provider from the project's .noodle.toml: the reply names it and
// its account, and the loop gets that account.
func TestNoodleStartNamesTheProviderInNoodleToml(t *testing.T) {
	h := newTUIHarness(t)
	dir, _ := h.room.cfg.ProjectDir("proj")
	h.room.cfg.NoodleCmd = []string{"sh", "-c",
		`printf '%s' "$CODEX_HOME" > .agentroom/codex; trap 'exit 0' INT; while :; do sleep 0.1; done`}
	t.Cleanup(func() {
		d, outbox, _ := h.room.loops.paths("proj")
		if pid := loopPID(d, outbox); pid != 0 {
			syscall.Kill(-pid, syscall.SIGKILL)
		}
	})
	stop := func() {
		h.sayAndNotice(t, "proj", "/noodle stop", "🛑 Stopping Noodle for proj.")
		waitFor(t, "the loop to stop", func() bool { return !h.room.loops.Running("proj") })
	}

	h.sayAndNotice(t, "proj", "/noodle start", "🍜 Noodle started for proj on agentroom's default Claude account. Log: ")
	stop()

	toml := filepath.Join(dir, ".noodle.toml")
	os.WriteFile(toml, []byte("[routing.defaults]\nprovider = \"codex\"\nmodel = \"gpt-5.5\"\n"), 0o644)
	h.room.cfg.ProjectCodexHome = map[string]string{"proj": "/accounts/codex-work"}
	h.sayAndNotice(t, "proj", "/noodle start", "🍜 Noodle started for proj on Codex account /accounts/codex-work. Log: ")
	waitFor(t, "the loop records CODEX_HOME", func() bool {
		raw, _ := os.ReadFile(filepath.Join(dir, ".agentroom", "codex"))
		return string(raw) == "/accounts/codex-work"
	})
	stop()

	os.WriteFile(toml, []byte("[routing.defaults\nprovider = codex\n"), 0o644)
	h.sayAndNotice(t, "proj", "/noodle start", "❌ "+toml+": ")
	if h.room.loops.Running("proj") {
		t.Error("a .noodle.toml that doesn't parse still started the loop")
	}
}

func TestConfigChecksCodexHomes(t *testing.T) {
	t.Setenv("TG_TEST_TOKEN", "1:x")
	load := func(extra string) (*Config, error) {
		p := filepath.Join(t.TempDir(), "config.yaml")
		os.WriteFile(p, []byte("chat_id: 1\nallowed_users: [7]\nworkspace_root: "+t.TempDir()+"\nlistener: product\n"+extra+
			"agents:\n  product: {token_env: TG_TEST_TOKEN}\n"), 0o644)
		return LoadConfig(p)
	}
	home := t.TempDir()
	cfg, err := load("codex_home: " + home + "\nproject_codex_home:\n  s3gate: " + home + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.CodexEnv("kebun"); len(got) != 1 || got[0] != "CODEX_HOME="+home {
		t.Errorf("CodexEnv = %q", got)
	}
	if _, err := load("codex_home: /no/such/folder\n"); err == nil || !strings.Contains(err.Error(), "codex_home") {
		t.Errorf("a missing codex_home folder: %v", err)
	}
	if _, err := load("project_codex_home:\n  ../x: " + home + "\n"); err == nil || !strings.Contains(err.Error(), "project_codex_home") {
		t.Errorf("a bad project name: %v", err)
	}
}
