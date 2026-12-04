package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The jira-* adapters, run as Noodle runs them: from the project root, against a built agentroom.
func TestJiraAdaptersGiveNoodleTheProjectsApprovedIssues(t *testing.T) {
	ws, _, f := jiraWorkspace(t, testSources)
	bin := agentroomBinary(t)
	adapters := filepath.Join(ws, ".shared-adapters")
	os.Mkdir(adapters, 0o755)
	for _, a := range []string{"jira-sync", "jira-done"} {
		raw, _ := os.ReadFile(filepath.Join("adapters", a))
		os.WriteFile(filepath.Join(adapters, a), raw, 0o755)
	}
	gitIn(t, filepath.Join(ws, "onboarding"), "init", "-q") // projects are repos: the adapter takes its name from there
	outbox := t.TempDir()
	run := func(adapter string, args ...string) (string, error) {
		cmd := exec.Command(filepath.Join(adapters, adapter), args...)
		cmd.Dir = filepath.Join(ws, "onboarding")
		cmd.Env = append(os.Environ(), "AGENTROOM_BIN="+bin, "AGENTROOM_OUTBOX="+outbox)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	ready := issue("GJ-2", "Bug", "Ready for Dev", "Crash on  sign", "Onboarding")
	ready["fields"].(map[string]any)["description"] = json.RawMessage(`{"type":"doc","version":1,"content":[
		{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"Acceptance criteria"}]},
		{"type":"orderedList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"No crash"}]}]}]}]}`)
	done := issue("GJ-1", "Story", "Closed", "Login", "Onboarding")
	done["fields"].(map[string]any)["status"] = map[string]any{"name": "Closed", "statusCategory": map[string]string{"key": "done"}}
	f.set(func() {
		f.issues = []map[string]any{
			ready,
			issue("GJ-3", "Story", "To Do", "Not approved yet", "Onboarding"),
			issue("GJ-4", "Task", "Ready for Dev", "Another project's", "Doc Generator"),
			done,
		}
	})
	out, err := run("jira-sync")
	if err != nil {
		t.Fatalf("jira-sync: %v\n%s", err, out)
	}
	plan := filepath.Join(ws, "onboarding", ".agentroom", "jira", "GJ-2.md")
	want := `{"id":"GJ-2","title":"Crash on sign","status":"open","section":"Bugs","tags":["bug"],"plan":"` + plan + `"}` + "\n" +
		`{"id":"GJ-1","title":"Login","status":"done","section":"Features","tags":["feature"]}` + "\n"
	if out != want {
		t.Errorf("jira-sync:\n%s\nwant\n%s", out, want)
	}
	if raw, _ := os.ReadFile(plan); !strings.HasPrefix(string(raw), "# GJ-2: Crash on sign\n\n## Acceptance criteria\n\n1. No crash\n") ||
		!strings.HasSuffix(string(raw), "\nJira: "+os.Getenv("JIRA_URL")+"/browse/GJ-2\n") {
		t.Errorf("GJ-2's plan:\n%s", raw)
	}

	f.set(func() {
		f.trans = []map[string]any{{"id": "21", "name": "Start review", "to": map[string]string{"name": "In Review"}}}
	})
	if out, err := run("jira-done", "GJ-2"); err != nil {
		t.Fatalf("jira-done: %v\n%s", err, out)
	}
	if w := f.wrote(); len(w) != 2 || !strings.Contains(w[0], `"text":"Built in onboarding by agentroom's Noodle loop."`) ||
		w[1] != `POST /rest/api/3/issue/GJ-2/transitions {"transition":{"id":"21"}}` {
		t.Errorf("jira-done wrote %q", w)
	}
	// An order that isn't an issue is left alone; a Jira failure is posted, and done still exits 0.
	if out, err := run("jira-done", "infra-shared-types"); err != nil || !strings.Contains(out, "not a Jira issue key") || len(f.wrote()) != 2 {
		t.Errorf("a non-issue order: %v %s", err, out)
	}
	t.Setenv("JIRA_API_TOKEN", "wrong")
	if out, err := run("jira-done", "GJ-2"); err != nil {
		t.Errorf("a Jira failure failed done: %v %s", err, out)
	}
	if files, _ := filepath.Glob(filepath.Join(outbox, "*.json")); len(files) != 1 {
		t.Errorf("outbox has %d files, want the failure", len(files))
	}
	t.Setenv("JIRA_API_TOKEN", "tok")

	// Without approved_status it refuses: Noodle would build every open issue.
	os.WriteFile(filepath.Join(ws, ".backlog/sources.yaml"), []byte(strings.Replace(testSources, "  approved_status: Ready for Dev\n", "", 1)), 0o644)
	if out, err := run("jira-sync"); err == nil || !strings.Contains(out, "jira-sync needs approved_status") {
		t.Errorf("no approved_status: %v %s", err, out)
	}
	// Off: nothing from Jira, and no error that would stop the loop.
	os.WriteFile(filepath.Join(ws, ".backlog/sources.yaml"), []byte(strings.Replace(testSources, "jira:\n", "jira:\n  enabled: false\n", 1)), 0o644)
	if out, err := run("jira-sync"); err != nil || strings.Contains(out, "{") {
		t.Errorf("source off: %v %s", err, out)
	}
}

func TestSetupProjectSwitchesWhereNoodleTakesWork(t *testing.T) {
	e := newSetupEnv(t)
	e.run("setup-workspace.sh", e.ws)
	proj := filepath.Join(e.ws, "demo")
	toml := func() string { raw, _ := os.ReadFile(filepath.Join(proj, ".noodle.toml")); return string(raw) }
	if out, err := e.run("setup-project.sh", proj, "--backlog", "jira"); err != nil || !strings.Contains(toml(), e.ws+"/.shared-adapters/jira-sync") ||
		!strings.Contains(toml(), e.ws+"/.shared-adapters/jira-done") {
		t.Fatalf("--backlog jira: %v\n%s\n%s", err, out, toml())
	}
	// Rerun without --backlog keeps Jira; --backlog markdown switches back, and again changes nothing.
	if out, _ := e.run("setup-project.sh", proj); !strings.Contains(out, "takes its work from jira") || !strings.Contains(toml(), "jira-sync") {
		t.Errorf("rerun lost the jira pair:\n%s", out)
	}
	out, _ := e.run("setup-project.sh", proj, "--backlog", "markdown")
	if !strings.Contains(out, "work now from markdown") || strings.Contains(toml(), "jira-") || !strings.Contains(toml(), e.ws+"/.shared-adapters/backlog-done") {
		t.Errorf("switch to markdown:\n%s\n%s", out, toml())
	}
	if out, _ := e.run("setup-project.sh", proj, "--backlog", "markdown"); strings.Contains(out, "  + ") {
		t.Errorf("a second switch changed something:\n%s", out)
	}
	if out, err := e.run("setup-project.sh", proj, "--backlog", "trello"); err == nil || !strings.Contains(out, "--backlog needs markdown or jira") {
		t.Errorf("--backlog trello: %v %s", err, out)
	}
	if !exists(filepath.Join(e.ws, ".shared-adapters", "jira-sync")) {
		t.Error("setup-workspace.sh didn't install jira-sync")
	}
}
