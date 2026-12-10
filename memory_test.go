package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runMemory(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := memoryCLI(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestMemoryAddForgetAndTheCap(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AGENTROOM_AGENT", "product")
	t.Setenv("AGENTROOM_READONLY", "")
	add := func(fact string) (int, string, string) {
		return runMemory(t, "add", "--workspace", root, fact)
	}

	code, out, errOut := add("always write numbered lists")
	if code != 0 || !strings.Contains(out, "saved: always write numbered lists") || errOut != "" {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	code, out, errOut = add("run the tests")
	if code != 0 || !strings.Contains(out, "saved: run the tests") {
		t.Fatalf("second add: %d %q %q", code, out, errOut)
	}
	body := readMemory(root, "product")
	if body != "always write numbered lists\nrun the tests\n" {
		t.Fatalf("file:\n%s", body)
	}

	code, out, errOut = runMemory(t, "forget", "--workspace", root, "numbered")
	if code != 0 || !strings.Contains(out, "forgot: always write numbered lists") {
		t.Fatalf("forget: %d %q %q", code, out, errOut)
	}
	if readMemory(root, "product") != "run the tests\n" {
		t.Fatalf("after forget:\n%s", readMemory(root, "product"))
	}
	code, _, errOut = runMemory(t, "forget", "--workspace", root, "missing")
	if code == 0 || readMemory(root, "product") != "run the tests\n" {
		t.Fatalf("a miss forgot something: %d %q\n%s", code, errOut, readMemory(root, "product"))
	}

	kept := readMemory(root, "product")
	args := []string{"replace", "--workspace", root}
	for i := range memoryCap + 1 {
		args = append(args, fmt.Sprintf("line %d", i))
	}
	code, _, errOut = runMemory(t, args...)
	if code == 0 || readMemory(root, "product") != kept {
		t.Fatalf("replace over the cap wrote the file: %d %q\n%s", code, errOut, readMemory(root, "product"))
	}
	code, out, errOut = runMemory(t, "replace", "--workspace", root, "one", "two")
	if code != 0 || !strings.Contains(out, "rewrote 2 lines") || readMemory(root, "product") != "one\ntwo\n" {
		t.Fatalf("replace: %d %q %q\n%s", code, out, errOut, readMemory(root, "product"))
	}
	if code, _, errOut = runMemory(t, "replace", "--workspace", root); code != 0 {
		t.Fatalf("replace empty: %d %q", code, errOut)
	}

	for i := range memoryCap {
		if code, _, errOut := add(fmt.Sprintf("fact %d", i)); code != 0 {
			t.Fatalf("add %d: %d %q", i, code, errOut)
		}
	}
	before := readMemory(root, "product")
	code, _, errOut = add("one too many")
	if code == 0 || !strings.Contains(errOut, "200") || readMemory(root, "product") != before {
		t.Fatalf("the 201st add: %d %q\nfile changed: %v", code, errOut, readMemory(root, "product") != before)
	}

	t.Run("read-only", func(t *testing.T) {
		t.Setenv("AGENTROOM_READONLY", "1")
		before := readMemory(root, "product")
		code, _, errOut := add("nope")
		if code == 0 || !strings.Contains(errOut, "read-only") || readMemory(root, "product") != before {
			t.Fatalf("read-only add: %d %q", code, errOut)
		}
	})
	t.Run("no agent", func(t *testing.T) {
		t.Setenv("AGENTROOM_AGENT", "")
		before := readMemory(root, "product")
		code, _, errOut := add("nope")
		if code == 0 || !strings.Contains(errOut, "AGENTROOM_AGENT") || readMemory(root, "product") != before {
			t.Fatalf("nameless add: %d %q", code, errOut)
		}
	})
	t.Run("no workspace", func(t *testing.T) {
		t.Setenv("AGENTROOM_WORKSPACE", "")
		t.Chdir(t.TempDir())
		code, _, errOut := runMemory(t, "add", "nope")
		if code == 0 || !strings.Contains(errOut, "no workspace") {
			t.Fatalf("no workspace: %d %q", code, errOut)
		}
	})
}

func TestMemoryIsInTheSystemPrompt(t *testing.T) {
	h := newHarness(t)
	h.room.state.Append(h.project, "@me", "hi")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	system := string(mustRead(t, filepath.Join(h.bin, "system.txt")))
	if !strings.Contains(system, "agentroom memory add") || !strings.Contains(system, "none yet") {
		t.Fatalf("an empty memory left the prompt as:\n%s", system)
	}
	if !strings.Contains(h.prompts(), memoryBash) {
		t.Fatalf("a writable turn's tools:\n%s", h.prompts())
	}
	env := string(mustRead(t, filepath.Join(h.bin, "env")))
	if !strings.Contains(env, "AGENTROOM_WORKSPACE="+h.room.cfg.WorkspaceRoot) || strings.Contains(env, "AGENTROOM_READONLY") {
		t.Fatalf("env:\n%s", env)
	}

	path := memoryPath(h.room.cfg.WorkspaceRoot, "product")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("numbered lists\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.room.state.Append(h.project, "engineer", "@pm_bot status?")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{agent: "engineer", hops: 1})
	system = string(mustRead(t, filepath.Join(h.bin, "system.txt")))
	if !strings.Contains(system, "numbered lists") || !strings.Contains(system, "agentroom memory add") {
		t.Fatalf("read-only prompt:\n%s", system)
	}
	turns := h.turns()
	if last := turns[len(turns)-1]; strings.Contains(last, "agentroom memory") {
		t.Fatalf("a read-only turn was allowed to write memory:\n%s", last)
	}
	env = string(mustRead(t, filepath.Join(h.bin, "env")))
	if !strings.Contains(env, "AGENTROOM_READONLY=1") {
		t.Fatalf("read-only env:\n%s", env)
	}
}

func TestASavedMemoryIsPostedAndResetKeepsIt(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.setMode("wait")
	os.Remove(filepath.Join(h.bin, "go"))
	done := make(chan struct{})
	go func() {
		h.room.state.Append(h.project, "@me", "remember this")
		h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
		close(done)
	}()
	waitFor(t, "the turn to reach claude", func() bool {
		_, err := os.Stat(filepath.Join(h.bin, "resumes"))
		return err == nil
	})
	path := memoryPath(h.room.cfg.WorkspaceRoot, "product")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("numbered lists\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.bin, "go"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	<-done
	if !strings.Contains(h.said(), "🧠 product saved: numbered lists") {
		t.Fatalf("the room said:\n%s", h.said())
	}

	h.setMode("wait")
	os.Remove(filepath.Join(h.bin, "go"))
	os.Remove(filepath.Join(h.bin, "resumes"))
	done = make(chan struct{})
	go func() {
		h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{agent: "engineer", hops: 1})
		close(done)
	}()
	waitFor(t, "the read-only turn to reach claude", func() bool {
		_, err := os.Stat(filepath.Join(h.bin, "resumes"))
		return err == nil
	})
	if err := os.WriteFile(path, []byte("numbered lists\nrun the tests\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.bin, "go"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	<-done
	if n := strings.Count(h.said(), "🧠"); n != 1 {
		t.Fatalf("a read-only turn announced a save, room said:\n%s", h.said())
	}

	raw := readMemory(h.room.cfg.WorkspaceRoot, "product")
	h.room.state.SetActive(h.project)
	h.room.state.SetSession("product", h.project, "sess-1")
	h.typeText("/reset product")
	if got := readMemory(h.room.cfg.WorkspaceRoot, "product"); got != raw {
		t.Fatalf("reset changed the memory:\n%s", got)
	}
	if got := h.room.state.Session("product", h.project); got != "" {
		t.Fatalf("session after reset = %q", got)
	}
}

func TestMemoryCommandShowsTheFile(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	writeFact(t, h, "product", "numbered lists")
	writeFact(t, h, "engineer", "run the tests")

	h.typeText("/memory")
	got := h.said()
	for _, want := range []string{"product", "numbered lists", "engineer", "run the tests"} {
		if !strings.Contains(got, want) {
			t.Fatalf("/memory missed %q:\n%s", want, got)
		}
	}

	h.typeText("/memory product")
	last := lastMessage(h)
	if !strings.Contains(last, "numbered lists") || strings.Contains(last, "run the tests") {
		t.Fatalf("/memory product:\n%s", last)
	}

	h.room.command(context.Background(), "/memory", Chat{Kind: DMChat, Name: "product"}, 0, "me")
	last = lastMessage(h)
	if !strings.Contains(last, "numbered lists") || strings.Contains(last, "run the tests") {
		t.Fatalf("a DM's /memory:\n%s", last)
	}

	h.typeText("/memory nope")
	if !strings.Contains(h.said(), "No agent nope") {
		t.Fatalf("/memory nope:\n%s", h.said())
	}
	writeFact(t, h, "gone", "left behind")
	h.typeText("/memory gone")
	last = lastMessage(h)
	if !strings.Contains(last, "not in config") || !strings.Contains(last, "left behind") {
		t.Fatalf("/memory gone:\n%s", last)
	}
}

func TestTUIMemoryShowsInThePanel(t *testing.T) {
	h := newTUIHarness(t)
	writeFact(t, h.harness, "product", "numbered lists")
	h.goTo(t, "proj")
	h.sayAndShow(t, "proj", "/memory product", "memory · product", "numbered lists")
}

func writeFact(t *testing.T, h *harness, agent, fact string) {
	t.Helper()
	path := memoryPath(h.room.cfg.WorkspaceRoot, agent)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fact+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func lastMessage(h *harness) string {
	msgs := h.tg.messages()
	if len(msgs) == 0 {
		return ""
	}
	return msgs[len(msgs)-1]
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
