package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var built struct {
	once     sync.Once
	bin, err string
}

// agentroomBinary builds this agentroom once per test run, for the adapters to call.
func agentroomBinary(t *testing.T) string {
	t.Helper()
	built.once.Do(func() {
		dir, err := os.MkdirTemp("", "agentroom-bin")
		if err != nil {
			built.err = err.Error()
			return
		}
		built.bin = filepath.Join(dir, "agentroom")
		if out, err := exec.Command("go", "build", "-o", built.bin, ".").CombinedOutput(); err != nil {
			built.err = err.Error() + "\n" + string(out)
		}
	})
	if built.err != "" {
		t.Fatalf("build agentroom: %s", built.err)
	}
	return built.bin
}

// cliWorkspace is a workspace with project proj (a git repo on main), an optional workspace
// repo, and items: #1 approved in proj, #2 awaiting approval, #3 approved in proj and other.
func cliWorkspace(t *testing.T, wsRepo bool) (ws, repo string, b Backlog) {
	t.Helper()
	ws, _ = filepath.EvalSymlinks(t.TempDir())
	gitIdentity(t)
	repo = filepath.Join(ws, "proj")
	os.Mkdir(repo, 0o755)
	gitIn(t, repo, "init", "-q", "-b", "main")
	writeFiles(t, repo, map[string]string{".gitignore": ".worktrees/\n", "app.txt": "v0\n"})
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "init")
	if wsRepo {
		gitIn(t, ws, "init", "-q", "-b", "main")
		writeFiles(t, ws, map[string]string{".gitignore": "/*/\n!/.backlog/\n"})
		gitIn(t, ws, "add", ".gitignore")
		gitIn(t, ws, "commit", "-q", "-m", "init")
	}
	b = workspaceBacklog(ws)
	one, _ := b.New("Presigned PUT", "feature", "medium", []string{"proj"})
	b.New("Export CSV", "feature", "small", []string{"proj"})
	three, _ := b.New("Crash on empty key", "bug", "", []string{"proj", "other"})
	for _, id := range []int{one.ID, three.ID} {
		b.Update(id, func(it *Item) error { it.Approved = true; return nil })
	}
	b.Update(three.ID, func(it *Item) error { it.Tags = []string{"risky"}; return nil })
	return ws, repo, b
}

// gitIdentity gives the git commands agentroom runs a fixed identity, and none of the
// machine's config (signing, hooks).
func gitIdentity(t *testing.T) {
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@t")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
}

func runCLI(t *testing.T, dir string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	var o, e bytes.Buffer
	code = backlogCLI(args, &o, &e)
	return o.String(), e.String(), code
}

func TestSyncShowsAProjectItsApprovedItems(t *testing.T) {
	ws, repo, b := cliWorkspace(t, false)
	out, stderr, code := runCLI(t, repo, "sync") // the workspace and project come from where it runs
	if code != 0 {
		t.Fatalf("sync: %d %s", code, stderr)
	}
	one, _ := b.Find("1")
	want := `{"id":"1","title":"Presigned PUT","status":"open","section":"Features","tags":["feature"],"estimate":"medium","plan":"` + one.Doc(planDoc) + `"}` + "\n" +
		`{"id":"3","title":"Crash on empty key","status":"open","section":"Bugs","tags":["bug","risky"]` + `,"plan":"` + filepath.Join(ws, ".backlog/items/0003-crash-on-empty-key/plan.md") + `"}` + "\n"
	if out != want {
		t.Errorf("sync:\n%s\nwant\n%s", out, want)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var v map[string]any
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Errorf("not JSON: %s", line)
		}
	}
	if out, _, _ := runCLI(t, ws, "sync", "--workspace", ws, "other"); !strings.Contains(out, `"id":"3"`) || strings.Contains(out, `"id":"1"`) {
		t.Errorf("other's sync:\n%s", out)
	}
}

func TestDoneMarksOneProjectsBuildAndCommitsOnlyThatItem(t *testing.T) {
	ws, repo, b := cliWorkspace(t, true)
	built := commitBuild(t, repo, "fix(3): Crash on empty key")
	before := gitIn(t, ws, "rev-list", "--count", "HEAD")
	for _, args := range [][]string{{"done", "3"}, {"done", "3"}, {"done", "schedule"}, {"done", "99"}, {"done"}} {
		if _, stderr, code := runCLI(t, repo, args...); code != 0 {
			t.Fatalf("%v exited %d: %s", args, code, stderr)
		}
	}
	it, _ := b.Find("3")
	if it.Stage("proj") != stageDone || it.Stage("other") != stageQueued || it.Projects[0].Commit != built {
		t.Errorf("after done in proj: %+v", it.Projects)
	}
	if n := gitIn(t, ws, "rev-list", "--count", "HEAD"); n != "2" || before != "1" {
		t.Errorf("workspace commits %s → %s, want one more (and none for the repeat)", before, n)
	}
	if files := gitIn(t, ws, "show", "--name-only", "--format=%s", "HEAD"); !strings.HasPrefix(files, "backlog: #3 Crash on empty key built in proj\n") ||
		strings.Contains(files, "0001-") {
		t.Errorf("commit:\n%s", files)
	}
	if out, _, _ := runCLI(t, repo, "sync"); !strings.Contains(out, `"id":"3","title":"Crash on empty key","status":"done"`) {
		t.Errorf("sync after done:\n%s", out)
	}
}

// commitBuild commits nothing in dir, a git repo it starts if there's none, under msg, and
// returns the commit's short hash: a build commit as far as done can tell.
func commitBuild(t *testing.T, dir, msg string) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		gitIn(t, dir, "init", "-q")
	}
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
	return gitIn(t, dir, "rev-parse", "--short", "HEAD")
}

// An order can finish with nothing built: its session stopped, or its worktree was cut from a
// branch without the code. done then leaves the item open and says why in the chat, instead of
// recording whatever the checkout's HEAD is. A bundled commit counts by its trailer too.
func TestDoneLeavesAnItemOpenWithoutItsBuildCommit(t *testing.T) {
	ws, repo, b := cliWorkspace(t, true)
	outbox := t.TempDir()
	t.Setenv("AGENTROOM_OUTBOX", outbox)
	commitBuild(t, repo, "feat: update docs")
	commitBuild(t, repo, "fix(13): another item")
	before := gitIn(t, ws, "rev-list", "--count", "HEAD")
	_, stderr, code := runCLI(t, repo, "done", "3")
	if code != 0 || !strings.Contains(stderr, "no commit for #3 in proj") {
		t.Errorf("done without a build: exit %d, %q", code, stderr)
	}
	if it, _ := b.Find("3"); it.Stage("proj") == stageDone {
		t.Errorf("marked done without a build: %+v", it.Projects)
	}
	if n := gitIn(t, ws, "rev-list", "--count", "HEAD"); n != before {
		t.Errorf("workspace commits %s → %s, want none", before, n)
	}
	files, _ := filepath.Glob(filepath.Join(outbox, "*.json"))
	if len(files) != 1 {
		t.Fatalf("outbox has %d files, want the warning", len(files))
	}
	if raw, _ := os.ReadFile(files[0]); !strings.Contains(string(raw), "⚠️ Noodle finished #3 Crash on empty key in proj, but no commit for it is on") {
		t.Errorf("outbox: %s", raw)
	}

	built := commitBuild(t, repo, "Squashed build\n\nAgentroom-Item: 3")
	commitBuild(t, repo, "chore: later work")
	if _, stderr, code := runCLI(t, repo, "done", "3"); code != 0 || stderr != "" {
		t.Errorf("done with a bundled build: exit %d, %q", code, stderr)
	}
	if it, _ := b.Find("3"); it.Stage("proj") != stageDone || it.Projects[0].Commit != built {
		t.Errorf("after the build landed: %+v, want commit %s", it.Projects, built)
	}
}

func TestBundleMakesOneCommitForTheItem(t *testing.T) {
	_, repo, b := cliWorkspace(t, false)
	wt := newItemWorktree(t, repo, "3-0-execute")
	trailer := "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
	commitStep(t, wt, "fix(store): reject empty keys", map[string]string{"app.txt": "v1\n"})
	commitStep(t, wt, "test(store): cover it\n\nRan go test.\n\n"+trailer, map[string]string{"app_test.txt": "t\n"})

	msg, err := bundle(b, 3, wt)
	if err != nil {
		t.Fatal(err)
	}
	if msg != "item 3 is one commit: fix(3): Crash on empty key" || gitIn(t, wt, "rev-list", "--count", "main..HEAD") != "1" {
		t.Fatalf("bundle: %s, %s commits", msg, gitIn(t, wt, "rev-list", "--count", "main..HEAD"))
	}
	want := "fix(3): Crash on empty key\n\n- fix(store): reject empty keys\n- test(store): cover it\n  Ran go test.\n\nAgentroom-Item: 3\n" + trailer
	if got := gitIn(t, wt, "log", "-1", "--format=%B"); got != want {
		t.Errorf("message:\n%s\nwant\n%s", got, want)
	}
	if got := gitIn(t, wt, "show", "--name-only", "--format=", "HEAD"); got != "app.txt\napp_test.txt" {
		t.Errorf("the commit holds %q: no docs go into the project", got)
	}
	head := gitIn(t, wt, "rev-parse", "HEAD")
	if msg, err := bundle(b, 3, wt); err != nil || msg != "item 3 is already one commit" || gitIn(t, wt, "rev-parse", "HEAD") != head {
		t.Errorf("second bundle: %q %v", msg, err)
	}

	// Unfinished work is refused and left as it was.
	wt2 := newItemWorktree(t, repo, "1-0-execute")
	if _, err := bundle(b, 1, wt2); err == nil || !strings.Contains(err.Error(), "no commits since main") {
		t.Errorf("no commits: %v", err)
	}
	commitStep(t, wt2, "feat: x", map[string]string{"x.txt": "x\n"})
	os.WriteFile(filepath.Join(wt2, "x.txt"), []byte("dirty\n"), 0o644)
	if _, err := bundle(b, 1, wt2); err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Errorf("dirty worktree: %v", err)
	}
	if _, err := bundle(b, 9, wt); err == nil {
		t.Error("bundled an item that doesn't exist")
	}
}

func TestNewFilesAnItemForProduct(t *testing.T) {
	ws, repo, b := cliWorkspace(t, true)
	out, stderr, code := runCLI(t, repo, "new", "--kind", "bug", "--size", "small", "--jira", "GJ-9", "Crash", "on", "start")
	if code != 0 {
		t.Fatalf("new: %d %s", code, stderr)
	}
	if want := "#4 Crash on start\nplan: " + filepath.Join(ws, ".backlog/items/0004-crash-on-start/plan.md") + "\n"; out != want {
		t.Errorf("new printed %q, want %q", out, want)
	}
	it, _ := b.Find("4")
	if it.Kind != "bug" || it.Jira != "GJ-9" || it.ProjectNames() != "proj" || it.Approved {
		t.Errorf("item 4: %+v", it)
	}
	if subject := gitIn(t, ws, "log", "-1", "--format=%s"); subject != "backlog: add #4 Crash on start" {
		t.Errorf("workspace commit %q (stderr %q)", subject, stderr)
	}
	if _, _, code := runCLI(t, repo, "new", "--kind", "epic", "X"); code == 0 {
		t.Error("new accepted kind epic")
	}
}

// Noodle cuts every worktree from the branch its project's checkout has, so an item that must
// be built on another branch is held from Noodle until that branch is checked out, and /todos
// says what it waits for.
func TestAnItemOnABranchWaitsUntilThatBranchIsCheckedOut(t *testing.T) {
	_, repo, b := cliWorkspace(t, true)
	if _, stderr, code := runCLI(t, repo, "new", "--branch", "feat/esign", "Sign it"); code != 0 {
		t.Fatalf("new --branch: %d %s", code, stderr)
	}
	it, _ := b.Find("4")
	if len(it.Projects) != 1 || it.Projects[0].Branch != "feat/esign" {
		t.Fatalf("item 4's projects: %+v", it.Projects)
	}
	b.Update(4, func(it *Item) error { it.Approved = true; return nil })

	out, stderr, code := runCLI(t, repo, "sync")
	if code != 0 || strings.Contains(out, `"id":"4"`) || !strings.Contains(out, `"id":"1"`) {
		t.Errorf("sync on main: %d\n%s", code, out)
	}
	if !strings.Contains(stderr, "#4 waits for branch feat/esign; proj has main checked out") {
		t.Errorf("sync's note: %q", stderr)
	}
	if got := formatBacklog("proj", mustList(t, b, "proj"), checkedOut(filepath.Dir(repo))); !strings.Contains(got, "4. Sign it #feature · ⏸ waits for feat/esign (proj is on main)") {
		t.Errorf("/todos on main:\n%s", got)
	}

	gitIn(t, repo, "checkout", "-q", "-b", "feat/esign")
	if out, _, _ := runCLI(t, repo, "sync"); !strings.Contains(out, `"id":"4"`) {
		t.Errorf("sync on feat/esign:\n%s", out)
	}
	if got := formatBacklog("proj", mustList(t, b, "proj"), checkedOut(filepath.Dir(repo))); !strings.Contains(got, "4. Sign it #feature · feat/esign\n") && !strings.HasSuffix(got, "4. Sign it #feature · feat/esign") {
		t.Errorf("/todos on feat/esign:\n%s", got)
	}
}

func mustList(t *testing.T, b Backlog, project string) []Item {
	t.Helper()
	items, err := b.ListFor(project)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// The adapters Noodle runs are wrappers: run them as Noodle does, against a built agentroom.
func TestTheNoodleAdaptersRunAgentroom(t *testing.T) {
	ws, repo, b := cliWorkspace(t, false)
	bin := agentroomBinary(t)
	adapters := filepath.Join(ws, ".shared-adapters")
	os.Mkdir(adapters, 0o755)
	for _, a := range []string{"backlog-sync", "backlog-done", "backlog-bundle"} {
		raw, _ := os.ReadFile(filepath.Join("adapters", a))
		os.WriteFile(filepath.Join(adapters, a), raw, 0o755)
	}
	run := func(dir, adapter string, args ...string) string {
		cmd := exec.Command(filepath.Join(adapters, adapter), args...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "AGENTROOM_BIN="+bin, "AGENTROOM_WORKSPACE=")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", adapter, args, err, out)
		}
		return string(out)
	}
	if out := run(repo, "backlog-sync"); strings.Count(out, "\n") != 2 || !strings.Contains(out, `"id":"1"`) {
		t.Errorf("backlog-sync:\n%s", out)
	}
	wt := newItemWorktree(t, repo, "1-0-execute")
	commitStep(t, wt, "feat: presign", map[string]string{"p.txt": "p\n"})
	if out := run(wt, "backlog-bundle", "1"); !strings.Contains(out, "item 1 is one commit: feat(1): Presigned PUT") {
		t.Errorf("backlog-bundle: %s", out)
	}
	gitIn(t, repo, "merge", "-q", "--ff-only", "noodle/1-0-execute") // Noodle merges the build, then calls done
	run(repo, "backlog-done", "1")
	if it, _ := b.Find("1"); it.Stage("proj") != stageDone {
		t.Errorf("backlog-done left item 1 at %v", it.Stage("proj"))
	}
}

// A project that keeps branches approves its build unmerged: done finds the build on the
// order's branches and records the last stage's branch. Without keep_branches the same build
// stays open, since only a merged one counts.
func TestBacklogDoneFindsAKeptBuild(t *testing.T) {
	_, repo, b := cliWorkspace(t, false)
	wt := filepath.Join(repo, ".worktrees", "1-0-execute")
	gitIn(t, repo, "worktree", "add", "-q", wt, "-b", "1-0-execute", "main")
	commitStep(t, wt, "feat: presign", map[string]string{"p.txt": "p\n"})
	if _, err := bundle(b, 1, wt); err != nil {
		t.Fatalf("bundle: %v", err)
	}
	gitIn(t, repo, "branch", "1-1-qa", "1-0-execute") // the qa stage starts from the build's branch

	if err := markDone(b, 1, "proj", repo); err == nil {
		t.Fatal("merge mode: an unmerged build was marked done")
	}
	writeFiles(t, repo, map[string]string{".noodle.toml": "[review]\nkeep_branches = true\n"})
	if err := markDone(b, 1, "proj", repo); err != nil {
		t.Fatalf("markDone: %v", err)
	}
	it, _ := b.Find("1")
	p := it.Projects[0]
	if it.Stage("proj") != stageDone || p.Kept != "1-1-qa" || p.Commit != gitIn(t, repo, "rev-parse", "--short", "1-1-qa") {
		t.Fatalf("item 1 = %+v, stage %v; want done, kept on 1-1-qa at its tip", p, it.Stage("proj"))
	}
}
