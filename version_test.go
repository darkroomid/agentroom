package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// --version prints the version the build stamped, and needs no config.
func TestVersionFlagPrintsTheStampedVersion(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "agentroom")
	if out, err := exec.Command("go", "build", "-ldflags", "-X main.version=v0.0.0-feat-x.abc1234", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "--version")
	cmd.Dir = t.TempDir() // no config.yaml here
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "agentroom v0.0.0-feat-x.abc1234" {
		t.Fatalf("--version = %q, %v", out, err)
	}
}

// --help lists the commands, and needs no config either.
func TestHelpFlagListsTheCommands(t *testing.T) {
	for _, flag := range []string{"--help", "-h"} {
		cmd := exec.Command(agentroomBinary(t), flag)
		cmd.Dir = t.TempDir()
		out, err := cmd.CombinedOutput()
		for _, want := range []string{"agentroom serve", "agentroom backlog", "agentroom --version"} {
			if err != nil || !strings.Contains(string(out), want) {
				t.Fatalf("%s: lacks %q (%v):\n%s", flag, want, err, out)
			}
		}
	}
}
