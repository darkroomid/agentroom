package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two projects with the old per-project backlogs move into one workspace backlog.
func TestMigrateMovesEveryProjectsBacklogIntoTheWorkspace(t *testing.T) {
	ws, _ := filepath.EvalSymlinks(t.TempDir())
	gitIdentity(t)
	gitIn(t, ws, "init", "-q")
	writeFiles(t, ws, map[string]string{".gitignore": "/*\n!/.backlog/\n!/.gitignore\n/.backlog/.lock\n"})
	gitIn(t, ws, "add", ".gitignore")
	gitIn(t, ws, "commit", "-q", "-m", "init")
	writeFiles(t, ws, map[string]string{
		// "web" sorts after "api", so api's items come first.
		"web/docs/todos.md":            "# Todos\n\n## Features\n1. [x] [Login](features/1-login.md) #feature ~small\n",
		"web/docs/features/1-login.md": "# Login\n",
		"web/docs/spec.md":             "# web spec\n",
		"api/docs/todos.md": "# Todos\n\n## Features\n" +
			"1. [x] [Presign](features/1-presign.md) #feature ~medium\n" +
			"```\n9. [ ] not an item\n```\n",
		"api/docs/features/1-presign.md":      "# Presign\n\nSee [the agreement](GJ-9-agreement.md).\n",
		"api/docs/features/GJ-9-agreement.md": "# GJ-9 reference copy\n",
		"api/.agentroom/backlog/todos.md": "# Todos\n\n<!-- next-id: 4 -->\n\n## Features\n" +
			"2. [ ] [Presign PUT (GJ-12, retry of #1)](features/2-put.md) #feature ~large #risky\n" +
			"3. [ ] Export CSV #feature #awaiting-approval\n\n## Bugs\n" +
			"1. [ ] [Presign](features/1-presign.md) #feature\n", // merged, not yet removed: done
		"api/.agentroom/backlog/features/2-put.md":     "# Presign PUT\n\n## Plan\n1. Do it. After [presign](1-presign.md).\n",
		"api/.agentroom/backlog/features/2-put.trd.md": "# TRD\n",
		"api/.agentroom/backlog/features/2-put.tsd.md": "# TSD\n",
		"api/.agentroom/plans-announced":               "2\n3\n",
		"api/.agentroom/specs-requested":               "2\n",
	})

	// A dry run writes elsewhere and leaves the workspace alone.
	out := t.TempDir()
	report, err := migrateBacklog(ws, out, false)
	if err != nil || !strings.Contains(report, "4 items (3 with a plan, 2 TRD/TSD files), 1 specs, 1 references") {
		t.Fatalf("dry run: %v\n%s", err, report)
	}
	if exists(filepath.Join(ws, ".backlog")) {
		t.Fatal("the dry run wrote into the workspace")
	}

	report, err = migrateBacklog(ws, ws, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, report)
	}
	b := workspaceBacklog(ws)
	items, _ := b.List()
	var got []string
	for _, it := range items {
		got = append(got, it.Title+" | "+it.Kind+" "+it.Size+" "+strings.Join(it.Tags, ",")+" | "+it.ProjectNames()+" "+
			strings.Join(it.Legacy, ",")+" | "+stageNames[it.Stage("")]+" "+it.Jira)
	}
	// Numbered across the workspace; "#1" in a title is item 1's new number; "#1)" in the link
	// text isn't a tag; the Jira key comes from the title.
	want := []string{
		"Presign | feature medium  | api api#1 | done ",
		"Presign PUT (GJ-12, retry of #1) | feature large risky | api api#2 | approved GJ-12",
		"Export CSV | feature   | api api#3 | waiting for approval ",
		"Login | feature small  | web web#1 | done ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("items:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	read := func(path string) string { raw, _ := os.ReadFile(path); return string(raw) }
	two := items[1]
	if read(two.Doc(trdDoc)) != "# TRD\n" || read(two.Doc(tsdDoc)) != "# TSD\n" {
		t.Error("item 2's TRD and TSD didn't move")
	}
	if plan := read(two.Doc(planDoc)); !strings.Contains(plan, "](../"+filepath.Base(items[0].Dir)+"/plan.md)") {
		t.Errorf("item 2's link to item 1 isn't rewritten:\n%s", plan)
	}
	if plan := read(items[0].Doc(planDoc)); !strings.Contains(plan, "](../../refs/GJ-9-agreement.md)") ||
		read(filepath.Join(b.Root, "refs", "GJ-9-agreement.md")) != "# GJ-9 reference copy\n" {
		t.Errorf("the unlinked doc isn't in refs/, or item 1 doesn't link it:\n%s", plan)
	}
	if read(b.SpecPath("web")) != "# web spec\n" {
		t.Error("web's spec didn't move")
	}
	if read(filepath.Join(b.Root, "announced")) != "2\n3\n" || read(filepath.Join(b.Root, "specs-requested")) != "2\n" {
		t.Error("plan-card notes weren't carried over under the new numbers")
	}
	if it, ok := b.Find("api#2"); !ok || it.ID != 2 {
		t.Error("the old number api#2 doesn't find item 2")
	}
	if subject := gitIn(t, ws, "log", "-1", "--format=%s"); subject != "backlog: move every project's backlog into the workspace" {
		t.Errorf("workspace commit %q", subject)
	}
	if st := gitIn(t, ws, "status", "--porcelain"); st != "" {
		t.Errorf("left uncommitted: %s", st)
	}
	if read(filepath.Join(ws, "api/docs/todos.md")) == "" {
		t.Error("the project's old files were touched")
	}
	if _, err := migrateBacklog(ws, ws, true); err == nil {
		t.Error("a second migration ran over the first")
	}
	if it, _ := b.New("Next", "chore", "", []string{"web"}); it.ID != 5 {
		t.Errorf("the next item is #%d, want #5", it.ID)
	}
}
