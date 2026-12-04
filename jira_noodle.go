package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// A project can take its work straight from Jira instead of the workspace backlog: its
// .noodle.toml points Noodle's sync and done at the jira-sync and jira-done adapters
// (scripts/setup-project.sh --backlog jira). Order IDs are then issue keys, each order's plan
// is the issue's description, and agentroom's plan cards, Approve and TRD/TSD don't apply:
// Jira's own workflow approves. So the adapter lists only issues in approved_status (and done
// ones), and refuses to run without one: Noodle builds every open item it's given.

// syncJira prints project's issues for Noodle, as writeSync does for the workspace backlog.
// Each listed issue's description is written to planDir/<KEY>.md, the order's plan.
func syncJira(ctx context.Context, j *jiraSource, project, planDir string, w io.Writer) error {
	if j.cfg.ApprovedStatus == "" {
		return errors.New("jira-sync needs approved_status in sources.yaml: Noodle builds every open issue it's given, so only issues in that status may be")
	}
	issues, err := j.search(ctx, jiraFields+",description")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, is := range issues {
		r, why := j.remote(is)
		if why != "" || !contains(r.Projects, project) {
			continue
		}
		done := is.Fields.Status.StatusCategory.Key == "done"
		if !done && !r.Approved {
			continue
		}
		s := syncItem{ID: r.Key, Title: strings.Join(strings.Fields(r.Title), " "), Status: "open",
			Section: kindSections[r.Kind], Tags: append([]string{r.Kind}, is.Fields.Labels...)}
		if done {
			s.Status = "done"
		} else {
			plan := filepath.Join(planDir, r.Key+".md")
			body := "# " + r.Key + ": " + s.Title + "\n\n" + descriptionText(is.Fields.Description) + "\nJira: " + r.URL + "\n"
			if err := writeFileAtomic(plan, []byte(body)); err != nil {
				return err
			}
			s.Plan = plan
		}
		if err := enc.Encode(s); err != nil {
			return err
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// jiraDone tells Jira that issue key's build landed in project: a comment and the on_done
// transition, as sources.yaml says.
func jiraDone(ctx context.Context, j *jiraSource, key, project, commit string) error {
	note := "Built in " + project + " by agentroom's Noodle loop"
	if commit != "" {
		note += ", commit " + commit
	}
	return j.Done(ctx, key, note+".", true)
}

// descriptionText is an issue's description as Markdown.
func descriptionText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "(no description in Jira)\n"
	}
	md, err := adfToMarkdown(string(raw))
	if err != nil {
		return "(the description couldn't be read: " + err.Error() + ")\n"
	}
	return md
}

// issueKey is a whole Jira issue key, e.g. GJ-12.
var issueKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]+-[0-9]+$`)
