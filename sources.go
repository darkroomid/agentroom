package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// A source is an issue tracker the workspace backlog takes items from and reports builds to.
// The backlog stays the item folders in .backlog/: a source only files and updates items there
// (pull), and hears when one is built (done). Turning a source off leaves its items as they
// are. Sources are set in .backlog/sources.yaml; credentials come from the environment only.
//
//	jira:
//	  url: https://example.atlassian.net
//	  jql: project = GJ AND statusCategory != Done AND labels = agentroom
//	  projects: {Onboarding: onboarding}   # component (or label) → agentroom project
//	  ...                                  # see JiraConfig

// Remote is an issue as its tracker shows it, mapped to the backlog's terms.
type Remote struct {
	Key, Title, Kind, URL string
	Projects              []string // agentroom projects, mapped from the issue
	Approved              bool     // its status says it's ready to build
}

type Source interface {
	// Pull lists the issues to have as items, and notes on issues it left out and why.
	Pull(ctx context.Context) (issues []Remote, skipped []string, err error)
	// Done reports a build of issue key: note says what landed where; finished is true once
	// every project's build of the item has landed.
	Done(ctx context.Context, key, note string, finished bool) error
}

// SourcesConfig is .backlog/sources.yaml.
type SourcesConfig struct {
	Jira *JiraConfig `yaml:"jira,omitempty"`
}

func (b Backlog) sourcesPath() string { return filepath.Join(b.Root, "sources.yaml") }

// readSources reads sources.yaml; without one, there are no sources.
func (b Backlog) readSources() (SourcesConfig, error) {
	var c SourcesConfig
	raw, err := os.ReadFile(b.sourcesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("%s: %w", b.sourcesPath(), err)
	}
	return c, nil
}

// jira is the Jira source when sources.yaml has one that's on, else nil.
func (b Backlog) jira() (*jiraSource, error) {
	c, err := b.readSources()
	if err != nil || c.Jira == nil || !c.Jira.on() {
		return nil, err
	}
	return newJiraSource(*c.Jira)
}

// setSourceOn turns a source on or off in sources.yaml, keeping the rest of the file and its
// comments, and commits it.
func (b Backlog) setSourceOn(name string, on bool) error {
	raw, err := os.ReadFile(b.sourcesPath())
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%s isn't a mapping", b.sourcesPath())
	}
	var src *yaml.Node
	top := doc.Content[0].Content
	for i := 0; i+1 < len(top); i += 2 {
		if top[i].Value == name && top[i+1].Kind == yaml.MappingNode {
			src = top[i+1]
		}
	}
	if src == nil {
		return fmt.Errorf("no %s source in %s", name, b.sourcesPath())
	}
	value := map[bool]string{true: "true", false: "false"}[on]
	set := false
	for i := 0; i+1 < len(src.Content); i += 2 {
		if src.Content[i].Value == "enabled" {
			src.Content[i+1].Value, src.Content[i+1].Tag, set = value, "!!bool", true
		}
	}
	if !set {
		src.Content = append([]*yaml.Node{{Kind: yaml.ScalarNode, Value: "enabled"},
			{Kind: yaml.ScalarNode, Tag: "!!bool", Value: value}}, src.Content...)
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(b.sourcesPath(), out); err != nil {
		return err
	}
	return b.Commit(fmt.Sprintf("backlog: %s source %s", name, map[bool]string{true: "on", false: "off"}[on]), b.sourcesPath())
}

// PullReport is what a pull changed: items filed and items updated, and the issues it left out.
// JustApproved is the updated items whose approval this pull turned on.
// Recovered is backlog paths a previous pull left untracked, committed by this one.
type PullReport struct {
	Added, Updated []Item
	Skipped        []string
	JustApproved   map[int]bool
	Recovered      []string
}

func (r PullReport) changed() bool {
	return len(r.Added)+len(r.Updated)+len(r.Recovered) > 0
}

// pull files each pulled issue as an item, or updates the item that has its key: its title,
// kind and projects follow the tracker, and an issue whose status approves it approves the
// item. It never touches an item's plan, TRD or TSD, never removes a project, and never takes
// an approval back. A new item gets a plan.md that only links the issue; Product writes the
// plan. It runs under the backlog's lock, so two pulls can't file an issue twice. With dryRun
// it reports what it would change and writes nothing.
func (b Backlog) pull(ctx context.Context, src Source, isProject func(string) bool, dryRun bool) (PullReport, error) {
	issues, skipped, err := src.Pull(ctx)
	rep := PullReport{Skipped: skipped}
	if err != nil {
		return rep, err
	}
	var changedPaths []string
	err = b.locked(func() error {
		items, err := b.List()
		if err != nil {
			return err
		}
		byKey := map[string]Item{}
		for _, it := range items {
			if it.Jira != "" {
				byKey[it.Jira] = it
			}
		}
		for _, r := range issues {
			var projects []string
			for _, p := range r.Projects {
				if isProject(p) {
					projects = append(projects, p)
				} else {
					rep.Skipped = append(rep.Skipped, r.Key+": "+p+" isn't a project in the workspace")
				}
			}
			title := r.Key + ": " + strings.Join(strings.Fields(r.Title), " ")
			it, known := byKey[r.Key]
			if !known {
				if len(projects) == 0 {
					continue
				}
				it = Item{Title: title, Kind: r.Kind, Approved: r.Approved, Jira: r.Key}
				for _, p := range projects {
					it.Projects = append(it.Projects, ItemProject{Name: p})
				}
				if !dryRun {
					if it.ID, err = b.nextID(); err != nil {
						return err
					}
					plan := "# " + title + "\n\nFrom Jira: [" + r.Key + "](" + r.URL + ")\n"
					if err := b.create(&it, plan); err != nil {
						return err
					}
					changedPaths = append(changedPaths, it.Dir)
				}
				rep.Added = append(rep.Added, it)
				byKey[r.Key] = it
				continue
			}
			before := fmt.Sprint(it)
			wasApproved := it.Approved
			it.Title, it.Approved = title, it.Approved || r.Approved
			if !wasApproved && it.Approved {
				if rep.JustApproved == nil {
					rep.JustApproved = map[int]bool{}
				}
				rep.JustApproved[it.ID] = true
			}
			if r.Kind != "" {
				it.Kind = r.Kind
			}
			for _, p := range projects {
				if !it.In(p) {
					it.Projects = append(it.Projects, ItemProject{Name: p})
				}
			}
			if fmt.Sprint(it) == before {
				continue
			}
			if !dryRun {
				if err := saveItem(it); err != nil {
					return err
				}
				changedPaths = append(changedPaths, it.Dir)
			}
			rep.Updated = append(rep.Updated, it)
		}
		return nil
	})
	if err != nil || dryRun {
		return rep, err
	}
	if len(changedPaths) == 0 {
		if left := b.untracked(); len(left) > 0 {
			rep.Recovered = left
			// next-id moved when the item was created. A failed commit leaves that
			// change staged on a tracked file, which untracked skips on purpose.
			changedPaths = append(append([]string{}, left...), filepath.Join(b.Root, "next-id"))
		}
	} else {
		changedPaths = append(changedPaths, b.untracked()...)
	}
	if len(changedPaths) == 0 {
		return rep, nil
	}
	if len(rep.Added) > 0 {
		changedPaths = append(changedPaths, filepath.Join(b.Root, "next-id"))
	}
	msg := fmt.Sprintf("backlog: pull from jira: %d new, %d updated", len(rep.Added), len(rep.Updated))
	if len(rep.Added)+len(rep.Updated) == 0 {
		msg = "backlog: pull from jira: commit files left uncommitted"
	}
	return rep, b.Commit(msg, changedPaths...)
}

// reportDone tells the item's source that its build landed in project. A failure is returned
// for the caller to report; it never undoes the build being marked done.
func (b Backlog) reportDone(ctx context.Context, it Item, project, commit string) error {
	if it.Jira == "" {
		return nil
	}
	src, err := b.jira()
	if err != nil || src == nil {
		return err
	}
	note := fmt.Sprintf("Built in %s by agentroom (item #%d)", project, it.ID)
	if commit != "" {
		note += ", commit " + commit
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return src.Done(ctx, it.Jira, note+".", it.Stage("") == stageDone)
}
