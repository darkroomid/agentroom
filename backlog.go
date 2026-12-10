package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

// The workspace's backlog: every project's items, in <workspace>/.backlog/ (hidden, so it isn't
// taken for a project). Each item is a folder:
//
//	.backlog/items/0042-return-ids/
//	  item.yaml  what agentroom tracks: id, title, kind, size, approval, its projects, links
//	  plan.md    goal, acceptance criteria and "## Plan" (Product)
//	  trd.md     technical requirements, tsd.md technical specification (the engineer)
//	  qa/<project>.md  QA's report per project
//	.backlog/specs/<project>.md  a project's stack, rules and commands
//	.backlog/next-id             the next item's number
//
// item.yaml is written only through this file's functions, under the backlog's lock, so an
// agent rewriting plan.md can't lose it and two writers can't take the same number.

// Item is one backlog item, as item.yaml holds it.
type Item struct {
	ID        int           `yaml:"id"`
	Title     string        `yaml:"title"`
	Kind      string        `yaml:"kind,omitempty"`      // feature | bug | chore
	Size      string        `yaml:"size,omitempty"`      // small | medium | large
	Approved  bool          `yaml:"approved"`            // its plan is approved: Noodle may build it
	Cancelled bool          `yaml:"cancelled,omitempty"` // dropped: no approval needed, never built
	Projects  []ItemProject `yaml:"projects"`
	PRD       string        `yaml:"prd,omitempty"`  // Confluence page ID
	Jira      string        `yaml:"jira,omitempty"` // issue key
	Tags      []string      `yaml:"tags,omitempty"` // more #tags, e.g. risky
	Legacy    []string      `yaml:"legacy,omitempty"`
	Dir       string        `yaml:"-"` // its folder
}

// ItemProject is one project an item is built in. Each project's build lands on its own.
type ItemProject struct {
	Name   string `yaml:"name"`
	Done   bool   `yaml:"done"`
	Commit string `yaml:"commit,omitempty"` // the build's commit, once done
	Branch string `yaml:"branch,omitempty"` // the branch it must be built on, "" for any
	Kept   string `yaml:"kept,omitempty"`   // the branch holding the build, when it was approved unmerged
}

// waits reports whether this build is held from Noodle: it needs a branch other than on, the
// one its project's checkout has, and Noodle cuts every worktree from that checkout's branch.
func (p ItemProject) waits(on string) bool { return !p.Done && p.Branch != "" && p.Branch != on }

// entry is the item's build in project, the zero ItemProject if it has none there.
func (it Item) entry(project string) ItemProject {
	for _, p := range it.Projects {
		if p.Name == project {
			return p
		}
	}
	return ItemProject{}
}

// branchOf is the branch the git checkout dir has, "" for none (no repo, a detached HEAD).
func branchOf(dir string) string {
	if dir == "" {
		return ""
	}
	out, err := exec.Command("git", "-C", dir, "symbolic-ref", "-q", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// checkedOut is the branch each project of workspace has checked out, "" for none.
func checkedOut(workspace string) func(project string) string {
	return func(project string) string { return branchOf(filepath.Join(workspace, project)) }
}

// An item's documents, in its folder.
const (
	planDoc = "plan.md"
	trdDoc  = "trd.md"
	tsdDoc  = "tsd.md"
)

// Doc is the path of one of the item's documents.
func (it Item) Doc(name string) string { return filepath.Join(it.Dir, name) }

// In reports whether the item is built in project.
func (it Item) In(project string) bool {
	for _, p := range it.Projects {
		if p.Name == project {
			return true
		}
	}
	return false
}

// Stage is where the item stands: done once every project's build landed, else cancelled if
// it was dropped. project, if not "", narrows it to that project's build.
func (it Item) Stage(project string) backlogStage {
	done := len(it.Projects) > 0
	for _, p := range it.Projects {
		if project == "" || p.Name == project {
			done = done && p.Done
		}
	}
	switch {
	case done:
		return stageDone
	case it.Cancelled:
		return stageCancelled
	case it.Approved:
		return stageQueued
	}
	return stageAwaiting
}

// ProjectNames are the item's projects, comma-separated.
func (it Item) ProjectNames() string {
	var names []string
	for _, p := range it.Projects {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}

// Backlog is a workspace's .backlog folder.
type Backlog struct{ Root string }

func workspaceBacklog(workspace string) Backlog {
	return Backlog{Root: filepath.Join(workspace, ".backlog")}
}

func (b Backlog) itemsDir() string { return filepath.Join(b.Root, "items") }

// SpecPath is a project's spec: its stack, rules, and build, lint and test commands.
func (b Backlog) SpecPath(project string) string {
	return filepath.Join(b.Root, "specs", project+".md")
}

// List reads every item, by number.
func (b Backlog) List() ([]Item, error) {
	files, err := filepath.Glob(filepath.Join(b.itemsDir(), "*", "item.yaml"))
	if err != nil {
		return nil, err
	}
	var items []Item
	for _, f := range files {
		it, err := readItem(filepath.Dir(f))
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items, nil
}

// ListFor reads the items built in project ("" for all), by number.
func (b Backlog) ListFor(project string) ([]Item, error) {
	items, err := b.List()
	if project == "" || err != nil {
		return items, err
	}
	var mine []Item
	for _, it := range items {
		if it.In(project) {
			mine = append(mine, it)
		}
	}
	return mine, nil
}

func readItem(dir string) (Item, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "item.yaml"))
	if err != nil {
		return Item{}, err
	}
	var it Item
	if err := yaml.Unmarshal(raw, &it); err != nil {
		return Item{}, fmt.Errorf("%s: %w", filepath.Join(dir, "item.yaml"), err)
	}
	it.Dir = dir
	return it, nil
}

var itemRef = regexp.MustCompile(`^#?([0-9]+)$`)

// Find looks an item up by number ("42", "#42") or by the number it had in its project
// before the backlog moved to the workspace ("onboarding#11").
func (b Backlog) Find(ref string) (Item, bool) {
	items, err := b.List()
	if err != nil {
		return Item{}, false
	}
	m := itemRef.FindStringSubmatch(ref)
	for _, it := range items {
		if m != nil && strconv.Itoa(it.ID) == strings.TrimLeft(m[1], "0") {
			return it, true
		}
		for _, l := range it.Legacy {
			if m == nil && l == ref {
				return it, true
			}
		}
	}
	return Item{}, false
}

var itemKinds = map[string]bool{"feature": true, "bug": true, "chore": true}
var itemSizes = map[string]bool{"small": true, "medium": true, "large": true}

// New adds an item awaiting approval, with plan.md holding just its title, and returns it.
func (b Backlog) New(title, kind, size string, projects []string) (Item, error) {
	title = strings.Join(strings.Fields(title), " ")
	switch {
	case title == "":
		return Item{}, errors.New("an item needs a title")
	case len(projects) == 0:
		return Item{}, errors.New("an item needs at least one project")
	case kind != "" && !itemKinds[kind]:
		return Item{}, fmt.Errorf("kind %q: want feature, bug or chore", kind)
	case size != "" && !itemSizes[size]:
		return Item{}, fmt.Errorf("size %q: want small, medium or large", size)
	}
	it := Item{Title: title, Kind: kind, Size: size}
	for _, p := range projects {
		it.Projects = append(it.Projects, ItemProject{Name: p})
	}
	err := b.locked(func() error {
		id, err := b.nextID()
		if err != nil {
			return err
		}
		it.ID = id
		return b.create(&it, "# "+title+"\n")
	})
	return it, err
}

// create writes a new item's folder, with plan as its plan.md, and moves next-id past it.
// The caller holds the lock.
func (b Backlog) create(it *Item, plan string) error {
	it.Dir = filepath.Join(b.itemsDir(), fmt.Sprintf("%04d-%s", it.ID, slug(it.Title)))
	if err := os.MkdirAll(it.Dir, 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(it.Doc(planDoc), []byte(plan)); err != nil {
		return err
	}
	if err := saveItem(*it); err != nil {
		return err
	}
	path := filepath.Join(b.Root, "next-id")
	if raw, err := os.ReadFile(path); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && n > it.ID {
			return nil // already past it (a migration numbers items ahead)
		}
	}
	return writeFileAtomic(path, []byte(strconv.Itoa(it.ID+1)+"\n"))
}

// nextID is the number the next item gets: next-id, or one past the highest item.
func (b Backlog) nextID() (int, error) {
	raw, err := os.ReadFile(filepath.Join(b.Root, "next-id"))
	if err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && n > 0 {
			return n, nil
		}
	}
	items, err := b.List()
	if err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return 1, nil
	}
	return items[len(items)-1].ID + 1, nil
}

// Update applies change to item id's item.yaml, read and written under the lock, and returns
// the item as saved.
func (b Backlog) Update(id int, change func(*Item) error) (Item, error) {
	var it Item
	err := b.locked(func() error {
		found, ok := b.Find(strconv.Itoa(id))
		if !ok {
			return fmt.Errorf("no item #%d", id)
		}
		it = found
		if err := change(&it); err != nil {
			return err
		}
		return saveItem(it)
	})
	return it, err
}

func saveItem(it Item) error {
	raw, err := yaml.Marshal(it)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(it.Dir, "item.yaml"), raw)
}

// locked runs f holding the backlog's lock, which every process writing item.yaml or next-id
// takes: agentroom, and each project's Noodle through its adapters.
func (b Backlog) locked(f func() error) error {
	if err := os.MkdirAll(b.Root, 0o755); err != nil {
		return err
	}
	fh, err := os.OpenFile(filepath.Join(b.Root, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer fh.Close()
	if err := syscall.Flock(int(fh.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(fh.Fd()), syscall.LOCK_UN)
	return f()
}

// Commit records paths (relative to the workspace, or absolute) in the workspace's git repo,
// if it is one, with msg. Only those paths: anything else staged or changed stays as it is.
// Another git command holding the index is waited for, a few times.
// untracked is backlog paths a failed commit left behind: still untracked, or staged as a
// new file. git add runs before commit, so a hook failure leaves the new item folders
// staged rather than untracked. A modification of a tracked file stays out. That can be
// a person's edit of plan.md.
func (b Backlog) untracked() []string {
	ws := filepath.Dir(b.Root)
	if out, err := exec.Command("git", "-C", ws, "rev-parse", "--show-toplevel").Output(); err != nil ||
		filepath.Clean(strings.TrimSpace(string(out))) != filepath.Clean(ws) {
		return nil
	}
	out, err := exec.Command("git", "-C", ws, "status", "--porcelain", "--untracked-files=all", "--", b.Root).Output()
	if err != nil {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		// "?? path" is untracked. "A  path" (and "AM") is a new file already staged.
		if len(line) < 4 || line[2] != ' ' {
			continue
		}
		if line[0] != 'A' && !(line[0] == '?' && line[1] == '?') {
			continue
		}
		p := strings.Trim(strings.TrimSpace(line[3:]), `"`)
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

func (b Backlog) Commit(msg string, paths ...string) error {
	ws := filepath.Dir(b.Root)
	if out, err := exec.Command("git", "-C", ws, "rev-parse", "--show-toplevel").Output(); err != nil ||
		filepath.Clean(strings.TrimSpace(string(out))) != filepath.Clean(ws) {
		return nil // not a repo of its own: nothing to record
	}
	args := append([]string{"--"}, paths...)
	var last []byte
	for try := 0; try < 5; try++ {
		add := exec.Command("git", append([]string{"-C", ws, "add", "-A"}, args...)...)
		if out, err := add.CombinedOutput(); err != nil {
			last = out
		} else if exec.Command("git", append([]string{"-C", ws, "diff", "--cached", "--quiet"}, args...)...).Run() == nil {
			return nil // the paths are as committed already
		} else {
			commit := exec.Command("git", append([]string{"-C", ws, "commit", "-q", "--only", "-m", msg}, args...)...)
			out, err := commit.CombinedOutput()
			if err == nil {
				return nil
			}
			last = out
		}
		if !strings.Contains(string(last), "index.lock") {
			break
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("git commit in %s: %s", ws, strings.TrimSpace(string(last)))
}
