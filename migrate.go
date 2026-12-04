package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// migrateBacklog copies every project's backlog into the workspace backlog under target:
// each item of <project>/docs/todos.md (built) and <project>/.agentroom/backlog/todos.md
// (pending) becomes an item folder with a new number, its feature doc as plan.md and its TRD
// and TSD beside it. Each project's docs/spec.md becomes .backlog/specs/<project>.md, and the
// announced and spec-requested records follow their items' new numbers. It reads the projects
// and never changes them; it refuses a target whose backlog already has items. commit records
// the result in target's git repo. It returns a report: each old number with its new one.
func migrateBacklog(workspace, target string, commit bool) (string, error) {
	b := workspaceBacklog(target)
	if items, _ := b.List(); len(items) > 0 {
		return "", fmt.Errorf("%s already has %d items; migrate into an empty backlog", b.Root, len(items))
	}
	entries, err := os.ReadDir(workspace)
	if err != nil {
		return "", err
	}
	var report strings.Builder
	var announced, requested []string
	files, plans, specs, refs := 0, 0, 0, 0
	// Number every item first, so a title's "#7" can name item 7's new number.
	type project struct {
		name, dir string
		olds      []oldItem
		ids       map[string]int
	}
	var projects []project
	next := 1
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := project{name: e.Name(), dir: filepath.Join(workspace, e.Name()), ids: map[string]int{}}
		p.olds = oldItems(p.dir)
		for _, o := range p.olds {
			p.ids[o.id] = next
			next++
		}
		projects = append(projects, p)
	}
	err = b.locked(func() error {
		for _, p := range projects {
			project, dir := p.name, p.dir
			if raw, err := os.ReadFile(filepath.Join(dir, "docs", "spec.md")); err == nil {
				if err := os.MkdirAll(filepath.Dir(b.SpecPath(project)), 0o755); err != nil {
					return err
				}
				if err := writeFileAtomic(b.SpecPath(project), raw); err != nil {
					return err
				}
				specs++
				fmt.Fprintf(&report, "%s: docs/spec.md → %s\n", project, b.SpecPath(project))
			}
			// linkTo maps a feature doc's file name to where it is now, seen from an item folder,
			// so links between docs keep working; written lists the docs to fix up.
			linkTo := map[string]string{}
			var written []string
			wasAnnounced := readLines(filepath.Join(dir, ".agentroom", "plans-announced"))
			wasRequested := readLines(filepath.Join(dir, ".agentroom", "specs-requested"))
			for _, o := range p.olds {
				it := o.item(project, p.ids)
				it.ID = p.ids[o.id]
				plan := "# " + it.Title + "\n"
				if o.doc != "" {
					if raw, err := os.ReadFile(o.doc); err == nil {
						plan = string(raw)
						plans++
					}
				}
				if err := b.create(&it, plan); err != nil {
					return err
				}
				written = append(written, it.Doc(planDoc))
				if o.doc != "" {
					stem := strings.TrimSuffix(filepath.Base(o.doc), ".md")
					rel := "../" + filepath.Base(it.Dir) + "/"
					linkTo[stem+".md"], linkTo[stem+".trd.md"], linkTo[stem+".tsd.md"] = rel+planDoc, rel+trdDoc, rel+tsdDoc
				}
				got := []string{"item"}
				if o.doc != "" && plan != "# "+it.Title+"\n" {
					got = append(got, "plan")
				}
				for suffix, name := range map[string]string{".trd.md": trdDoc, ".tsd.md": tsdDoc} {
					if raw, err := os.ReadFile(strings.TrimSuffix(o.doc, ".md") + suffix); o.doc != "" && err == nil {
						if err := writeFileAtomic(it.Doc(name), raw); err != nil {
							return err
						}
						written = append(written, it.Doc(name))
						files++
						got = append(got, strings.TrimSuffix(name, ".md"))
					}
				}
				sort.Strings(got[1:])
				if wasAnnounced[o.id] {
					announced = append(announced, strconv.Itoa(it.ID))
				}
				if wasRequested[o.id] {
					requested = append(requested, strconv.Itoa(it.ID))
				}
				fmt.Fprintf(&report, "%s#%s → #%d %s [%s] (%s)\n", project, o.id, it.ID, it.Title,
					stageNames[it.Stage("")], strings.Join(got, "+"))
			}
			// A feature doc no item links (a Jira story's reference copy, say) goes to refs/,
			// the pending backlog's copy if it has one.
			for _, folder := range []string{filepath.Join(dir, ".agentroom", "backlog", "features"), filepath.Join(dir, "docs", "features")} {
				docs, _ := filepath.Glob(filepath.Join(folder, "*.md"))
				for _, d := range docs {
					name := filepath.Base(d)
					if _, ok := linkTo[name]; ok {
						continue
					}
					ref := filepath.Join(b.Root, "refs", name)
					if _, err := os.Stat(ref); err == nil {
						ref = filepath.Join(b.Root, "refs", project+"-"+name)
					}
					raw, err := os.ReadFile(d)
					if err != nil {
						return err
					}
					if err := os.MkdirAll(filepath.Dir(ref), 0o755); err != nil {
						return err
					}
					if err := writeFileAtomic(ref, raw); err != nil {
						return err
					}
					linkTo[name] = "../../refs/" + filepath.Base(ref)
					written = append(written, ref)
					refs++
					fmt.Fprintf(&report, "%s: %s → %s\n", project, strings.TrimPrefix(d, dir+"/"), ref)
				}
			}
			for _, path := range written {
				if err := relink(path, linkTo); err != nil {
					return err
				}
			}
		}
		for name, ids := range map[string][]string{"announced": announced, "specs-requested": requested} {
			if len(ids) > 0 {
				if err := writeFileAtomic(filepath.Join(b.Root, name), []byte(strings.Join(ids, "\n")+"\n")); err != nil {
					return err
				}
			}
		}
		return nil
	})
	items, _ := b.List()
	fmt.Fprintf(&report, "\n%d items (%d with a plan, %d TRD/TSD files), %d specs, %d references, into %s\n",
		len(items), plans, files, specs, refs, b.Root)
	if err == nil && commit {
		err = b.Commit("backlog: move every project's backlog into the workspace", b.Root)
	}
	return report.String(), err
}

var docLink = regexp.MustCompile(`\]\(([^)/#:]+\.md)(#[^)]*)?\)`)

// relink points path's links to sibling feature docs ("](12-x.md)") where those docs are now.
// A ref sits in refs/, one folder above an item's, so its links climb one more.
func relink(path string, linkTo map[string]string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	inRefs := filepath.Base(filepath.Dir(path)) == "refs"
	out := docLink.ReplaceAllStringFunc(string(raw), func(l string) string {
		m := docLink.FindStringSubmatch(l)
		to, ok := linkTo[m[1]]
		if !ok {
			return l
		}
		if inRefs {
			to = strings.TrimPrefix(to, "../")
			if !strings.HasPrefix(to, "../") {
				to = "../items/" + to
			}
		}
		return "](" + to + m[2] + ")"
	})
	if out == string(raw) {
		return nil
	}
	return writeFileAtomic(path, []byte(out))
}

// The old per-project backlog: todos files of numbered checkbox lines, "12. [ ] <Text>",
// with links, #tags and ~estimates in the text. Only migrateBacklog reads them now.
const awaitingTag = "#awaiting-approval"

var (
	backlogLine = regexp.MustCompile(`^([0-9]+)\. \[([ xX])\] (.*)$`)
	mdLink      = regexp.MustCompile(`\[([^\]]*)\]\(([^)]*)\)`)
	tagWord     = regexp.MustCompile(`(^|\s)[#~][A-Za-z0-9_-]+`)
	oldTag      = regexp.MustCompile(`^#[A-Za-z][A-Za-z0-9_-]*$`)
)

type todoLine struct {
	ID, Text string
	Done     bool
}

// readTodos parses a todos file: numbered checkbox lines, skipping anything inside ``` fences.
func readTodos(path string) ([]todoLine, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var lines []todoLine
	fence := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "```") {
			fence = !fence
			continue
		}
		m := backlogLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if fence || m == nil {
			continue
		}
		lines = append(lines, todoLine{ID: m[1], Text: m[3], Done: m[2] != " "})
	}
	return lines, nil
}

func hasAwaitingTag(text string) bool {
	for _, f := range strings.Fields(text) {
		if f == awaitingTag {
			return true
		}
	}
	return false
}

// itemTitle is an item's text with links reduced to their text and #tags and ~estimates removed.
func itemTitle(text string) string {
	text = mdLink.ReplaceAllString(text, "$1")
	return strings.Join(strings.Fields(tagWord.ReplaceAllString(text, " ")), " ")
}

// oldItem is an item of a project's old todos files.
type oldItem struct {
	id, text string
	done     bool
	doc      string // absolute path of its feature doc, "" without one
}

var jiraKey = regexp.MustCompile(`\b([A-Z][A-Z0-9]+-[0-9]+)\b`)

var itemNumberRef = regexp.MustCompile(`(^|[\s(])#([0-9]+)\b`)

// item is o as a workspace item of project, without its number. A "#7" in its text names
// another item of the project, and becomes that item's new number (ids).
func (o oldItem) item(project string, ids map[string]int) Item {
	title := itemNumberRef.ReplaceAllStringFunc(o.text, func(ref string) string {
		m := itemNumberRef.FindStringSubmatch(ref)
		if n, ok := ids[m[2]]; ok {
			return m[1] + "@@" + strconv.Itoa(n)
		}
		return m[1] + "@@" + project + "-" + m[2]
	})
	title = strings.ReplaceAll(itemTitle(title), "@@", "#")
	it := Item{Title: title, Approved: o.done || !hasAwaitingTag(o.text),
		Projects: []ItemProject{{Name: project, Done: o.done}}, Legacy: []string{project + "#" + o.id}}
	// Tags are #words outside the link; "#7" is a reference to item 7, not a tag.
	for _, f := range strings.Fields(mdLink.ReplaceAllString(o.text, " ")) {
		switch {
		case f == "#feature" || f == "#bug" || f == "#chore":
			it.Kind = f[1:]
		case f == awaitingTag:
		case oldTag.MatchString(f):
			it.Tags = append(it.Tags, f[1:])
		case f == "~small" || f == "~medium" || f == "~large":
			it.Size = f[1:]
		}
	}
	if m := jiraKey.FindStringSubmatch(o.text); m != nil {
		it.Jira = m[1]
	}
	if it.Title == "" {
		it.Title = "Item " + o.id
	}
	return it
}

// oldItems reads a project's built and pending todos, by old number. An item ticked in
// docs/todos.md is done even if the pending file still lists it. A doc is read from the
// pending backlog if it's there, else from docs/.
func oldItems(dir string) []oldItem {
	byID := map[string]oldItem{}
	for _, src := range []struct{ file, base string }{
		{filepath.Join(dir, "docs", "todos.md"), filepath.Join(dir, "docs")},
		{filepath.Join(dir, ".agentroom", "backlog", "todos.md"), filepath.Join(dir, ".agentroom", "backlog")},
	} {
		lines, _ := readTodos(src.file)
		for _, l := range lines {
			prev, seen := byID[l.ID]
			if seen && prev.done {
				continue
			}
			if !seen && !l.Done && src.base == filepath.Join(dir, "docs") {
				continue // left over from before the pending backlog
			}
			o := oldItem{id: l.ID, text: l.Text, done: l.Done}
			if m := mdLink.FindStringSubmatch(l.Text); m != nil && strings.HasSuffix(m[2], ".md") {
				o.doc = filepath.Join(src.base, m[2])
				if _, err := os.Stat(o.doc); err != nil {
					if alt := filepath.Join(dir, "docs", m[2]); src.base != filepath.Join(dir, "docs") {
						if _, err := os.Stat(alt); err == nil {
							o.doc = alt
						}
					}
				}
			}
			if seen && o.doc == "" {
				o.doc = prev.doc
			}
			byID[l.ID] = o
		}
	}
	var out []oldItem
	for _, o := range byID {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := strconv.Atoi(out[i].id)
		c, _ := strconv.Atoi(out[j].id)
		return a < c
	})
	return out
}
