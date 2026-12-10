package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// agentroom backlog <command>: the workspace backlog from the shell. Noodle's backlog adapters
// (adapters/backlog-*) are one-line wrappers around sync, done and bundle; Product files new
// items with new. The workspace is --workspace, else $AGENTROOM_WORKSPACE, else the folder
// holding the current git repo's main checkout; the project is that checkout's folder name.
func backlogCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: agentroom backlog new|sync|done|bundle|pull|migrate …")
		return 2
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet("backlog "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	workspace := fs.String("workspace", os.Getenv("AGENTROOM_WORKSPACE"), "the workspace folder")
	project := fs.String("project", "", "the project, comma-separated for new")
	kind := fs.String("kind", "feature", "new: feature, bug or chore")
	size := fs.String("size", "", "new: small, medium or large")
	prd := fs.String("prd", "", "new: the Confluence page ID of its PRD")
	jira := fs.String("jira", "", "new: its Jira issue key")
	branch := fs.String("branch", "", "new: the branch it must be built on; Noodle gets it only while that branch is checked out")
	source := fs.String("source", "", "sync, done: jira to take the project's work straight from Jira (the jira-sync and jira-done adapters)")
	dryRun := fs.Bool("dry-run", false, "pull: only say what it would change; migrate: write into --out, not the workspace")
	out := fs.String("out", "", "migrate --dry-run: the folder to write into")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	main := mainCheckout(".")
	if *workspace == "" && main != "" {
		*workspace = filepath.Dir(main)
	}
	if *project == "" && main != "" && filepath.Dir(main) == filepath.Clean(*workspace) {
		*project = filepath.Base(main)
	}
	if *workspace == "" {
		fmt.Fprintln(stderr, "agentroom backlog: no workspace; pass --workspace")
		return 2
	}
	b := workspaceBacklog(*workspace)
	note := func(format string, a ...any) { fmt.Fprintf(stderr, "backlog "+cmd+": "+format+"\n", a...) }

	switch cmd {
	case "new":
		if *project == "" {
			note("which project? pass --project")
			return 2
		}
		it, err := b.New(strings.Join(fs.Args(), " "), *kind, *size, strings.Split(*project, ","))
		if err == nil && (*prd != "" || *jira != "" || *branch != "") {
			it, err = b.Update(it.ID, func(it *Item) error {
				it.PRD, it.Jira = *prd, *jira
				for i := range it.Projects {
					it.Projects[i].Branch = *branch
				}
				return nil
			})
		}
		if err != nil {
			note("%v", err)
			return 1
		}
		if err := b.Commit(fmt.Sprintf("backlog: add #%d %s", it.ID, it.Title), it.Dir, filepath.Join(b.Root, "next-id")); err != nil {
			note("%v", err)
		}
		fmt.Fprintf(stdout, "#%d %s\nplan: %s\n", it.ID, it.Title, it.Doc(planDoc))
	case "sync":
		if *project == "" && fs.NArg() > 0 {
			*project = fs.Arg(0)
		}
		if *project == "" {
			note("which project? pass --project")
			return 2
		}
		if *source == "jira" {
			src, err := b.jira()
			if err == nil && src == nil {
				note("the jira source is off or missing in %s: no work from Jira", b.sourcesPath())
				return 0
			}
			if err == nil {
				err = syncJira(context.Background(), src, *project, filepath.Join(*workspace, *project, ".agentroom", "jira"), stdout)
			}
			if err != nil {
				note("%v", err)
				return 1
			}
			return 0
		}
		if err := writeSync(b, *project, branchOf(main), stdout, stderr); err != nil {
			note("%v", err)
			return 1
		}
	case "done":
		// Noodle calls it for every finished order, and a failing done command fails the order:
		// so it always exits 0, with a note for anything that isn't a pending item here.
		if *source == "jira" {
			key := fs.Arg(0)
			src, err := b.jira()
			switch {
			case !issueKey.MatchString(key):
				note("%q is not a Jira issue key; nothing to do", key)
			case err != nil:
				note("%v", err)
			case src == nil:
				note("the jira source is off or missing: Jira isn't told %s is built", key)
			default:
				head := ""
				if main != "" {
					if out, err := exec.Command("git", "-C", main, "rev-parse", "--short", "HEAD").Output(); err == nil {
						head = strings.TrimSpace(string(out))
					}
				}
				if err := jiraDone(context.Background(), src, key, *project, head); err != nil {
					postOutbox("engineer", fmt.Sprintf("⚠️ %s is built in %s, but telling Jira failed: %v", key, *project, err))
					note("%v", err)
				}
			}
			return 0
		}
		id, err := strconv.Atoi(fs.Arg(0))
		if err != nil {
			note("%q is not a backlog item number; nothing to do", fs.Arg(0))
			return 0
		}
		if err := markDone(b, id, *project, main); err != nil {
			note("%v", err)
		}
	case "pull":
		src, err := b.jira()
		if err == nil && src == nil {
			err = errors.New("no source is on in " + b.sourcesPath())
		}
		if err != nil {
			note("%v", err)
			return 1
		}
		rep, err := b.pull(context.Background(), src, isWorkspaceProject(*workspace), *dryRun)
		fmt.Fprint(stdout, formatPull(rep, *dryRun))
		if err != nil {
			note("%v", err)
			return 1
		}
	case "bundle":
		id, err := strconv.Atoi(fs.Arg(0))
		if err != nil {
			note("%q is not a backlog item number; nothing to bundle", fs.Arg(0))
			return 0
		}
		msg, err := bundle(b, id, ".")
		if err != nil {
			note("%v", err)
			return 1
		}
		note("%s", msg)
	case "migrate":
		target := *workspace
		if *dryRun {
			if *out == "" {
				note("--dry-run needs --out <folder>")
				return 2
			}
			target = *out
		}
		report, err := migrateBacklog(*workspace, target, !*dryRun)
		fmt.Fprint(stdout, report)
		if err != nil {
			note("%v", err)
			return 1
		}
	default:
		fmt.Fprintln(stderr, "usage: agentroom backlog new|sync|done|bundle|pull|migrate …")
		return 2
	}
	return 0
}

// mainCheckout is the main checkout of the git repo dir is in (a worktree's too), or "" outside
// one.
func mainCheckout(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ""
	}
	return filepath.Dir(strings.TrimSpace(string(out)))
}

// syncItem is one line of Noodle's backlog sync: an item of one project.
type syncItem struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Status   string   `json:"status"` // open | done
	Section  string   `json:"section,omitempty"`
	Tags     []string `json:"tags"`
	Estimate string   `json:"estimate,omitempty"`
	Plan     string   `json:"plan,omitempty"` // absolute path to plan.md
}

var kindSections = map[string]string{"feature": "Features", "bug": "Bugs", "chore": "Chores"}

// writeSync prints project's items for Noodle, one JSON object per line. Items whose plan
// isn't approved, and cancelled ones, are left out, so Noodle can't schedule them, and so are items that must be
// built on a branch other than on, the project's checked-out one: held says why.
func writeSync(b Backlog, project, on string, w, held io.Writer) error {
	items, err := b.ListFor(project)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, it := range items {
		stage := it.Stage(project)
		if stage == stageAwaiting || stage == stageCancelled {
			continue
		}
		if p := it.entry(project); p.waits(on) {
			fmt.Fprintf(held, "backlog sync: #%d waits for branch %s; %s has %s checked out\n", it.ID, p.Branch, project, cmp(on, "no branch"))
			continue
		}
		s := syncItem{ID: strconv.Itoa(it.ID), Title: it.Title, Status: "open", Section: kindSections[it.Kind],
			Tags: []string{}, Estimate: it.Size}
		if stage == stageDone {
			s.Status = "done"
		}
		if it.Kind != "" {
			s.Tags = append(s.Tags, it.Kind)
		}
		s.Tags = append(s.Tags, it.Tags...)
		if _, err := os.Stat(it.Doc(planDoc)); err == nil {
			s.Plan = it.Doc(planDoc)
		}
		if err := enc.Encode(s); err != nil {
			return err
		}
	}
	return nil
}

// buildCommit is the newest commit reachable from checkout's HEAD that builds item id: one with
// bundle's "Agentroom-Item: <id>" trailer, or a "feat(<id>): " (fix, chore) subject. "" for none.
func buildCommit(checkout string, id int) string {
	return findBuild(checkout, id, "HEAD")
}

// keptBuild is item id's build when Noodle kept it on the order's branches instead of merging
// it ([review] keep_branches): the newest build commit on any local branch, and the branch
// of the order's last stage that holds it ("<id>-<stage>-<task>"), or else the first that does.
func keptBuild(checkout string, id int) (commit, branch string) {
	commit = findBuild(checkout, id, "--branches")
	if commit == "" {
		return "", ""
	}
	out, _ := exec.Command("git", "-C", checkout, "branch", "--format=%(refname:short)", "--contains", commit).Output()
	names := strings.Fields(string(out))
	if len(names) == 0 {
		return commit, ""
	}
	branch = names[0]
	for _, name := range names { // sorted by name, so the last match is the latest stage
		if strings.HasPrefix(name, strconv.Itoa(id)+"-") {
			branch = name
		}
	}
	return commit, branch
}

func findBuild(checkout string, id int, rev string) string {
	if checkout == "" {
		return ""
	}
	n := strconv.Itoa(id)
	out, err := exec.Command("git", "-C", checkout, "log", "-1", "--format=%h", "-E",
		"--grep=^Agentroom-Item: "+n+"$", "--grep=^(feat|fix|chore)\\("+n+"\\): ", rev).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// markDone records that item id's build for project landed (its build commit in checkout), and
// commits it in the workspace repo. Run again, it changes nothing. An order that finished with
// no build commit on checkout's branch leaves the item open, and the chat hears why.
func markDone(b Backlog, id int, project, checkout string) error {
	head, kept := buildCommit(checkout, id), ""
	if head == "" && keepsBranches(checkout) {
		head, kept = keptBuild(checkout, id)
	}
	if head == "" {
		if it, ok := b.Find(strconv.Itoa(id)); ok && it.Stage(project) != stageDone {
			postOutbox("engineer", fmt.Sprintf("⚠️ Noodle finished #%d %s in %s, but no commit for it is on %s, so it stays open. "+
				"Check the order's worktree was cut from the branch the plan names.", id, it.Title, project, cmp(branchOf(checkout), "its checkout")))
		}
		return fmt.Errorf("no commit for #%d in %s: none on %q's HEAD has an Agentroom-Item: %d trailer or a feat(%d)/fix(%d) subject; left open",
			id, project, checkout, id, id, id)
	}
	changed := false
	it, err := b.Update(id, func(it *Item) error {
		for i := range it.Projects {
			if p := &it.Projects[i]; p.Name == project && !p.Done {
				p.Done, p.Commit, p.Kept, changed = true, head, kept, true
				return nil
			} else if p.Name == project {
				return nil
			}
		}
		return fmt.Errorf("item #%d isn't built in %s", id, project)
	})
	if err != nil || !changed {
		return err
	}
	paths := []string{it.Dir}
	if _, err := os.Stat(b.SpecPath(project)); err == nil {
		paths = append(paths, b.SpecPath(project)) // the build's "## Spec changes" (skills/execute)
	}
	if err := b.Commit(fmt.Sprintf("backlog: #%d %s built in %s", id, it.Title, project), paths...); err != nil {
		return err
	}
	if err := b.reportDone(context.Background(), it, project, head); err != nil {
		postOutbox("engineer", fmt.Sprintf("⚠️ #%d %s is built in %s, but telling Jira failed: %v", id, it.Title, project, err))
		return err
	}
	return nil
}

// postOutbox posts text to the group as agent, through the outbox of the Noodle loop this runs
// under (AGENTROOM_OUTBOX); outside one there is nobody to tell, and stderr has it.
func postOutbox(agent, text string) {
	dir := os.Getenv("AGENTROOM_OUTBOX")
	if dir == "" {
		return
	}
	raw, _ := json.Marshal(OutboxMessage{Agent: agent, Text: text})
	f := filepath.Join(dir, fmt.Sprintf("%d-done.json", time.Now().UnixMilli()))
	_ = writeFileAtomic(f, raw)
}

// isWorkspaceProject reports whether name is a project folder of the workspace.
func isWorkspaceProject(workspace string) func(string) bool {
	return func(name string) bool {
		if !projectName.MatchString(name) {
			return false
		}
		st, err := os.Stat(filepath.Join(workspace, name))
		return err == nil && st.IsDir()
	}
}

// formatPull says what a pull did, or would do.
func formatPull(rep PullReport, dryRun bool) string {
	var b strings.Builder
	verb := map[bool][2]string{false: {"Filed", "Updated"}, true: {"Would file", "Would update"}}[dryRun]
	for _, it := range rep.Added {
		id := "#" + strconv.Itoa(it.ID)
		if it.ID == 0 {
			id = "a new item"
		}
		fmt.Fprintf(&b, "%s %s: %s · %s%s\n", verb[0], id, it.Title, it.ProjectNames(), map[bool]string{true: " (approved in Jira)"}[it.Approved])
	}
	for _, it := range rep.Updated {
		note := ""
		if rep.JustApproved[it.ID] {
			note = " (approved in Jira)"
		}
		fmt.Fprintf(&b, "%s #%d: %s · %s%s\n", verb[1], it.ID, it.Title, it.ProjectNames(), note)
	}
	for _, s := range rep.Skipped {
		fmt.Fprintf(&b, "Left out %s\n", s)
	}
	if len(rep.Recovered) > 0 && len(rep.Added)+len(rep.Updated) == 0 {
		fmt.Fprintf(&b, "Committed %d backlog paths left uncommitted.\n", len(rep.Recovered))
	}
	if b.Len() == 0 {
		return "Nothing new from Jira.\n"
	}
	return b.String()
}

var commitTypes = map[string]string{"bug": "fix", "chore": "chore"}

// bundle squashes the branch checked out in dir, an item's worktree, since the main checkout's branch into one
// commit for item id: "feat(42): <title>", each step's subject and body below, trailers once,
// and an "Agentroom-Item: 42" trailer. Run again, it leaves a bundled branch alone. It
// refuses a worktree with uncommitted changes or a branch with no commits.
func bundle(b Backlog, id int, dir string) (string, error) {
	git := func(args ...string) (string, error) {
		if args[0] != "-C" {
			args = append([]string{"-C", dir}, args...)
		}
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(out)))
		}
		return strings.TrimRight(string(out), "\n"), nil
	}
	main := mainCheckout(dir)
	if main == "" {
		return "", errors.New("run it inside the item's git worktree")
	}
	source, err := git("-C", main, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return "", fmt.Errorf("no branch is checked out in the main checkout %s", main)
	}
	if st, _ := git("status", "--porcelain", "--untracked-files=no"); st != "" {
		return "", errors.New("the worktree has uncommitted changes; commit or discard them first")
	}
	base, err := git("merge-base", "HEAD", source)
	if err != nil {
		return "", fmt.Errorf("HEAD shares no history with %s", source)
	}
	commits, _ := git("rev-list", "--reverse", base+"..HEAD")
	if commits == "" {
		return "", fmt.Errorf("no commits since %s; commit the item's work first", source)
	}
	trailer := "Agentroom-Item: " + strconv.Itoa(id)
	list := strings.Fields(commits)
	if last, _ := git("log", "-1", "--format=%B"); len(list) == 1 && strings.Contains(last, "\n"+trailer) {
		return fmt.Sprintf("item %d is already one commit", id), nil
	}
	it, ok := b.Find(strconv.Itoa(id))
	if !ok {
		return "", fmt.Errorf("no item #%d in %s", id, b.Root)
	}

	typ := commitTypes[it.Kind]
	if typ == "" {
		typ = "feat"
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "%s(%d): %s\n\n", typ, id, it.Title)
	var trailers []string
	seen := map[string]bool{}
	for _, c := range list {
		subject, _ := git("log", "-1", "--format=%s", c)
		body, _ := git("log", "-1", "--format=%b", c)
		msg.WriteString("- " + subject + "\n")
		blank, printed := false, false
		for _, line := range strings.Split(body, "\n") {
			line = strings.TrimRight(line, " \t\r")
			switch {
			case strings.HasPrefix(strings.ToLower(line), "co-authored-by:"):
				if !seen[strings.ToLower(line)] {
					seen[strings.ToLower(line)] = true
					trailers = append(trailers, line)
				}
			case line == "":
				blank = true
			default:
				if blank && printed {
					msg.WriteString("\n")
				}
				msg.WriteString("  " + line + "\n")
				blank, printed = false, true
			}
		}
	}
	msg.WriteString("\n" + trailer + "\n")
	for _, t := range trailers {
		msg.WriteString(t + "\n")
	}

	head, _ := git("rev-parse", "HEAD")
	if _, err := git("reset", "-q", "--soft", base); err != nil {
		return "", err
	}
	commit := exec.Command("git", "-C", dir, "commit", "-q", "-F", "-")
	commit.Stdin = strings.NewReader(msg.String())
	if out, err := commit.CombinedOutput(); err != nil {
		_, _ = git("reset", "-q", "--hard", head) // only this run's changes: the worktree was clean
		return "", fmt.Errorf("git commit failed (%s); the branch is back as it was", strings.TrimSpace(string(out)))
	}
	subject, _ := git("log", "-1", "--format=%s")
	return fmt.Sprintf("item %d is one commit: %s", id, subject), nil
}
