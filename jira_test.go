package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeJira serves the slice of Jira's REST API the source uses, from issues in memory, and
// records every write.
type fakeJira struct {
	t      *testing.T
	mu     sync.Mutex
	issues []map[string]any // search results, two per page
	status map[string]string
	trans  []map[string]any // transitions open from any status
	jql    string
	writes []string // "POST /path body"
}

func issue(key, typ, status, summary string, components ...string) map[string]any {
	var comps []map[string]string
	for _, c := range components {
		comps = append(comps, map[string]string{"name": c})
	}
	return map[string]any{"key": key, "fields": map[string]any{"summary": summary, "issuetype": map[string]string{"name": typ},
		"status": map[string]string{"name": status}, "components": comps, "labels": []string{}}}
}

func (f *fakeJira) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, p, ok := r.BasicAuth(); !ok || u != "me@example.com" || p != "tok" {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"errorMessages":["You are not authenticated."]}`)
		return
	}
	body, _ := io.ReadAll(r.Body)
	switch {
	case r.URL.Path == "/rest/api/3/search/jql":
		f.jql = r.URL.Query().Get("jql")
		start := 0
		if tok := r.URL.Query().Get("nextPageToken"); tok != "" {
			start = int(tok[0] - '0')
		}
		end := min(start+2, len(f.issues))
		res := map[string]any{"issues": f.issues[start:end], "isLast": end == len(f.issues)}
		if end < len(f.issues) {
			res["nextPageToken"] = string(rune('0' + end))
		}
		json.NewEncoder(w).Encode(res)
	case strings.HasSuffix(r.URL.Path, "/transitions") && r.Method == http.MethodGet:
		json.NewEncoder(w).Encode(map[string]any{"transitions": f.trans})
	case strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/") && r.Method == http.MethodGet:
		key := strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/")
		json.NewEncoder(w).Encode(map[string]any{"key": key, "fields": map[string]any{"status": map[string]string{"name": f.status[key]}}})
	case r.Method == http.MethodPost:
		f.writes = append(f.writes, "POST "+r.URL.Path+" "+string(body))
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

// set changes the fake's data under its lock: its requests may come from another process.
func (f *fakeJira) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeJira) wrote() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writes...)
}

// jiraWorkspace is a workspace repo with projects onboarding and docgen, a fake Jira, and a
// sources.yaml pointing at it.
func jiraWorkspace(t *testing.T, sources string) (string, Backlog, *fakeJira) {
	t.Helper()
	ws, _ := filepath.EvalSymlinks(t.TempDir())
	gitIdentity(t)
	for _, p := range []string{"onboarding", "docgen"} {
		os.Mkdir(filepath.Join(ws, p), 0o755)
	}
	gitIn(t, ws, "init", "-q")
	writeFiles(t, ws, map[string]string{".gitignore": "/*\n!/.backlog/\n!/.gitignore\n/.backlog/.lock\n"})
	gitIn(t, ws, "add", ".gitignore")
	gitIn(t, ws, "commit", "-q", "-m", "init")
	f := &fakeJira{t: t, status: map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("JIRA_URL", srv.URL)
	t.Setenv("JIRA_USERNAME", "me@example.com")
	t.Setenv("JIRA_API_TOKEN", "tok")
	b := workspaceBacklog(ws)
	writeFiles(t, ws, map[string]string{".backlog/sources.yaml": sources})
	gitIn(t, ws, "add", ".backlog/sources.yaml")
	gitIn(t, ws, "commit", "-q", "-m", "sources")
	return ws, b, f
}

const testSources = `# Items from Jira (kept by /backlog on|off)
jira:
  url: https://example.atlassian.net
  jql: project = GJ AND labels = agentroom
  projects: {Onboarding: onboarding, "Doc Generator": docgen, Ghost: ghost}
  kinds: {Task: chore}
  approved_status: Ready for Dev
  on_done: {transition: In Review, comment: true}
`

func TestPullFilesAndUpdatesItemsFromJira(t *testing.T) {
	ws, b, f := jiraWorkspace(t, testSources)
	// Product filed GJ-1 by hand before the source was on, and wrote its plan.
	one, _ := b.New("GJ-1: Old title", "feature", "medium", []string{"onboarding"})
	b.Update(one.ID, func(it *Item) error { it.Jira = "GJ-1"; return nil })
	os.WriteFile(one.Doc(planDoc), []byte("# Product's plan\n\n## Plan\n1. Do it.\n"), 0o644)
	f.issues = []map[string]any{
		issue("GJ-1", "Story", "To Do", "New title", "Onboarding"),
		issue("GJ-2", "Bug", "Ready for Dev", "Crash on  sign", "Onboarding", "Doc Generator"),
		issue("GJ-3", "Task", "To Do", "Not ours", "Payments"),
		issue("GJ-4", "Task", "To Do", "Gone project", "Ghost"),
		issue("GJ-5", "Task", "To Do", "Cleanup", "Doc Generator"),
	}
	isProject := isWorkspaceProject(ws)

	// A dry run says what it would do and writes nothing.
	rep, err := b.pull(context.Background(), mustJira(t, b), isProject, true)
	if err != nil || len(rep.Added) != 2 || len(rep.Updated) != 1 {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	if items, _ := b.List(); len(items) != 1 {
		t.Fatalf("the dry run filed items: %d", len(items))
	}
	if f.jql != "project = GJ AND labels = agentroom" {
		t.Errorf("searched %q", f.jql)
	}

	rep, err = b.pull(context.Background(), mustJira(t, b), isProject, false)
	if err != nil {
		t.Fatal(err)
	}
	got := formatPull(rep, false)
	want := "Filed #2: GJ-2: Crash on sign · onboarding, docgen (approved in Jira)\n" +
		"Filed #3: GJ-5: Cleanup · docgen\n" +
		"Updated #1: GJ-1: New title · onboarding\n" +
		"Left out GJ-3: none of its components [Payments] is mapped to a project\n" +
		"Left out GJ-4: ghost isn't a project in the workspace\n"
	if got != want {
		t.Errorf("pull said:\n%s\nwant\n%s", got, want)
	}
	two, _ := b.Find("2")
	three, _ := b.Find("3")
	if two.Kind != "bug" || !two.Approved || two.Jira != "GJ-2" || three.Kind != "chore" || three.Approved {
		t.Errorf("filed %+v and %+v", two, three)
	}
	if plan, _ := os.ReadFile(two.Doc(planDoc)); !strings.Contains(string(plan), "From Jira: [GJ-2]("+os.Getenv("JIRA_URL")+"/browse/GJ-2)") {
		t.Errorf("#2's plan: %s", plan)
	}
	if plan, _ := os.ReadFile(one.Doc(planDoc)); string(plan) != "# Product's plan\n\n## Plan\n1. Do it.\n" {
		t.Errorf("the pull touched #1's plan: %s", plan)
	}
	if one, _ := b.Find("1"); one.Size != "medium" || one.Approved {
		t.Errorf("#1 lost its size or was approved: %+v", one)
	}
	if s := gitIn(t, ws, "log", "-1", "--format=%s"); s != "backlog: pull from jira: 2 new, 1 updated" {
		t.Errorf("commit %q", s)
	}
	if st := gitIn(t, ws, "status", "--porcelain"); st != "" {
		t.Errorf("left uncommitted:\n%s", st)
	}

	// Again: nothing changes and nothing is committed.
	head := gitIn(t, ws, "rev-parse", "HEAD")
	if rep, err := b.pull(context.Background(), mustJira(t, b), isProject, false); err != nil || rep.changed() {
		t.Errorf("second pull changed %+v (%v)", rep, err)
	}
	if gitIn(t, ws, "rev-parse", "HEAD") != head {
		t.Error("second pull committed")
	}

	// Jira's status approves; it never takes an approval back, nor removes a project.
	f.issues = []map[string]any{issue("GJ-5", "Task", "Ready for Dev", "Cleanup", "Onboarding")}
	rep, err = b.pull(context.Background(), mustJira(t, b), isProject, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := formatPull(rep, false); !strings.Contains(got, "Updated #3:") || !strings.Contains(got, "(approved in Jira)") {
		t.Errorf("an approval of an existing item said:\n%s", got)
	}
	if it, _ := b.Find("3"); !it.Approved || it.ProjectNames() != "docgen, onboarding" {
		t.Errorf("#3 after Jira moved it: %+v", it)
	}
	f.issues = []map[string]any{issue("GJ-5", "Task", "To Do", "Cleanup", "Onboarding")}
	b.pull(context.Background(), mustJira(t, b), isProject, false)
	if it, _ := b.Find("3"); !it.Approved {
		t.Error("a pull took the approval back")
	}
}

func mustJira(t *testing.T, b Backlog) *jiraSource {
	t.Helper()
	src, err := b.jira()
	if err != nil || src == nil {
		t.Fatalf("jira source: %v", err)
	}
	return src
}

func TestAFailedPullCommitIsRetried(t *testing.T) {
	ws, b, f := jiraWorkspace(t, testSources)
	hook := filepath.Join(ws, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.issues = []map[string]any{issue("GJ-9", "Task", "To Do", "Left behind", "Doc Generator")}
	rep, err := b.pull(context.Background(), mustJira(t, b), isWorkspaceProject(ws), false)
	if err == nil || len(rep.Added) != 1 || !strings.Contains(formatPull(rep, false), "Filed #") {
		t.Fatalf("a commit failure hid the filed item: %+v %v\n%s", rep, err, formatPull(rep, false))
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	rep, err = b.pull(context.Background(), mustJira(t, b), isWorkspaceProject(ws), false)
	if err != nil || len(rep.Recovered) == 0 {
		t.Fatalf("the retry left the files uncommitted: %+v %v", rep, err)
	}
	if got := formatPull(rep, false); !strings.Contains(got, "Committed ") {
		t.Errorf("the retry said:\n%s", got)
	}
	if st := gitIn(t, ws, "status", "--porcelain"); st != "" {
		t.Errorf("still uncommitted:\n%s", st)
	}
}

func TestJiraSourceRefusesWhatItCantUse(t *testing.T) {
	_, b, _ := jiraWorkspace(t, testSources)
	t.Setenv("JIRA_API_TOKEN", "")
	if _, err := b.jira(); err == nil || !strings.Contains(err.Error(), "JIRA_API_TOKEN") {
		t.Errorf("no token: %v", err)
	}
	t.Setenv("JIRA_API_TOKEN", "wrong")
	if _, _, err := mustJira(t, b).Pull(context.Background()); err == nil || !strings.Contains(err.Error(), "401 Unauthorized: You are not authenticated.") {
		t.Errorf("bad token: %v", err)
	}
	os.WriteFile(b.sourcesPath(), []byte("jira:\n  url: x\n  jql: y\n  projects: {A: a}\n  kinds: {Story: epic}\n"), 0o644)
	if _, err := b.jira(); err == nil || !strings.Contains(err.Error(), `kinds: Story → "epic"`) {
		t.Errorf("bad kind: %v", err)
	}
	os.WriteFile(b.sourcesPath(), []byte("jira:\n  enabled: false\n  url: x\n  jql: y\n  projects: {A: a}\n"), 0o644)
	if src, err := b.jira(); src != nil || err != nil {
		t.Errorf("an off source: %v %v", src, err)
	}
}

func TestDoneTellsJiraOnceEveryProjectsBuildLanded(t *testing.T) {
	_, b, f := jiraWorkspace(t, testSources)
	f.trans = []map[string]any{{"id": "21", "name": "Start review", "to": map[string]string{"name": "In Review"}},
		{"id": "31", "name": "Done", "to": map[string]string{"name": "Done"}}}
	it, _ := b.New("GJ-2: Crash", "bug", "", []string{"onboarding", "docgen"})
	b.Update(it.ID, func(it *Item) error { it.Jira, it.Approved = "GJ-2", true; return nil })

	onboarding := filepath.Join(filepath.Dir(b.Root), "onboarding")
	built := commitBuild(t, onboarding, "fix(1): GJ-2: Crash")
	if err := markDone(b, it.ID, "onboarding", onboarding); err != nil {
		t.Fatal(err)
	}
	if w := f.wrote(); len(w) != 1 || !strings.Contains(w[0], "POST /rest/api/3/issue/GJ-2/comment") ||
		!strings.Contains(w[0], `"text":"Built in onboarding by agentroom (item #1), commit `+built+`."`) {
		t.Errorf("after one project: %q", w)
	}
	docgen := filepath.Join(filepath.Dir(b.Root), "docgen")
	commitBuild(t, docgen, "fix(1): GJ-2: Crash")
	if err := markDone(b, it.ID, "docgen", docgen); err != nil {
		t.Fatal(err)
	}
	if w := f.wrote(); len(w) != 3 || w[2] != `POST /rest/api/3/issue/GJ-2/transitions {"transition":{"id":"21"}}` {
		t.Errorf("after both projects: %q", w)
	}
	if err := markDone(b, it.ID, "docgen", docgen); err != nil || len(f.wrote()) != 3 {
		t.Errorf("a repeated done told Jira again: %v %q", err, f.wrote())
	}

	// No such transition: say which there are; already there: fine.
	src := mustJira(t, b)
	src.cfg.OnDone.Transition = "Shipped"
	if err := src.Done(context.Background(), "GJ-2", "x", true); err == nil ||
		!strings.Contains(err.Error(), `GJ-2 has no transition "Shipped" from its status (open to you: Start review, Done)`) {
		t.Errorf("missing transition: %v", err)
	}
	f.status["GJ-2"] = "Shipped"
	if err := src.Done(context.Background(), "GJ-2", "x", true); err != nil {
		t.Errorf("already in the status: %v", err)
	}

	// A failure reaches the group through the loop's outbox, and done still succeeds for Noodle.
	outbox := t.TempDir()
	t.Setenv("AGENTROOM_OUTBOX", outbox)
	t.Setenv("JIRA_API_TOKEN", "wrong")
	two, _ := b.New("GJ-9: Other", "bug", "", []string{"onboarding"})
	b.Update(two.ID, func(it *Item) error { it.Jira, it.Approved = "GJ-9", true; return nil })
	ws := filepath.Dir(b.Root)
	commitBuild(t, ws, "fix(2): GJ-9: Other")
	if out, _, code := runCLI(t, ws, "done", "--workspace", ws, "--project", "onboarding", "2"); code != 0 {
		t.Errorf("done exited %d: %s", code, out)
	}
	files, _ := filepath.Glob(filepath.Join(outbox, "*.json"))
	if len(files) != 1 {
		t.Fatalf("outbox has %d files", len(files))
	}
	raw, _ := os.ReadFile(files[0])
	if !strings.Contains(string(raw), "#2 GJ-9: Other is built in onboarding, but telling Jira failed") {
		t.Errorf("outbox: %s", raw)
	}
	if it, _ := b.Find("2"); it.Stage("onboarding") != stageDone {
		t.Error("a Jira failure undid the build")
	}
}

func TestBacklogCommandShowsAndSwitchesTheSource(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	ws := h.room.cfg.WorkspaceRoot
	os.Mkdir(filepath.Join(ws, "onboarding"), 0o755)
	f := &fakeJira{t: t, status: map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("JIRA_URL", srv.URL)
	t.Setenv("JIRA_USERNAME", "me@example.com")
	t.Setenv("JIRA_API_TOKEN", "tok")
	say := func(text string) (string, string) {
		h.typeText(text)
		msgs := h.tg.messages()
		return msgs[len(msgs)-1], h.tg.markups[len(h.tg.markups)-1]
	}

	if got, _ := say("/backlog"); !strings.HasPrefix(got, "🔌 No sources: the backlog is only its own items.") {
		t.Errorf("no sources: %q", got)
	}
	writeFiles(t, ws, map[string]string{".backlog/sources.yaml": testSources})
	got, markup := say("/backlog")
	if want := "🔌 Jira · on\nJQL: project = GJ AND labels = agentroom\nProjects (by components): Doc Generator → docgen, Ghost → ghost, Onboarding → onboarding\nPulls on /backlog pull only"; got != want {
		t.Errorf("/backlog:\n%s\nwant\n%s", got, want)
	}
	if !strings.Contains(markup, `"callback_data":"run:-:pull"`) || !strings.Contains(markup, `"text":"⏸ Turn off","callback_data":"run:-:source.off"`) {
		t.Errorf("buttons: %s", markup)
	}

	f.issues = []map[string]any{issue("GJ-7", "Story", "To Do", "Export CSV", "Onboarding")}
	h.tapOn("run:-:pull", 500)
	msgs := h.tg.messages()
	if last := msgs[len(msgs)-1]; !strings.HasPrefix(last, "📥 Jira: Filed #1: GJ-7: Export CSV · onboarding\n\nEach new item waits for its plan: ") ||
		!strings.Contains(last, "write the plans for #1 from their Jira issues") {
		t.Errorf("pull said %q", last)
	}
	// A pulled item gets no plan card until Product writes its plan.
	before := len(h.tg.messages())
	h.room.announcePlans(context.Background())
	if len(h.tg.messages()) != before {
		t.Errorf("a card went up for a plan nobody wrote: %q", h.tg.messages()[before:])
	}
	if got, _ := say("/backlog"); !strings.Contains(got, ": 1 new, 0 updated") {
		t.Errorf("/backlog after a pull: %q", got)
	}

	h.tapOn("run:-:source.off", 501)
	raw, _ := os.ReadFile(filepath.Join(ws, ".backlog/sources.yaml"))
	if !strings.Contains(string(raw), "# Items from Jira (kept by /backlog on|off)") || !strings.Contains(string(raw), "enabled: false") {
		t.Errorf("sources.yaml after off:\n%s", raw)
	}
	got, markup = say("/backlog")
	if !strings.HasPrefix(got, "🔌 Jira · off") || strings.Contains(markup, "pull") || !strings.Contains(markup, "run:-:source.on") {
		t.Errorf("/backlog when off: %q %s", got, markup)
	}
	if got, _ := say("/backlog pull"); got != "The Jira source is off, or there is none. /backlog shows it." {
		t.Errorf("pull when off: %q", got)
	}
	h.tapOn("run:-:source.on", 502)
	if got, _ := say("/backlog"); !strings.HasPrefix(got, "🔌 Jira · on") {
		t.Errorf("back on: %q", got)
	}
	if items, _ := h.room.backlog().List(); len(items) != 1 {
		t.Errorf("turning the source off and on changed the items: %d", len(items))
	}
	if h.prompts() != "" {
		t.Errorf("/backlog called Claude:\n%s", h.prompts())
	}
}
