package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

// JiraConfig is the jira source in .backlog/sources.yaml. The account is JIRA_USERNAME (its
// email) with JIRA_API_TOKEN, from the environment; JIRA_URL overrides url.
type JiraConfig struct {
	Enabled *bool  `yaml:"enabled,omitempty"` // default on
	URL     string `yaml:"url"`
	JQL     string `yaml:"jql"` // the issues to have as items
	// ProjectsFrom is the field that says which agentroom projects an issue is built in:
	// components (default) or labels. Projects maps its values to project folders; an issue
	// none of whose values is mapped is left out.
	ProjectsFrom string            `yaml:"projects_from,omitempty"`
	Projects     map[string]string `yaml:"projects"`
	// Kinds maps issue types to feature, bug or chore. Unmapped: Bug is a bug, the rest features.
	Kinds map[string]string `yaml:"kinds,omitempty"`
	// ApprovedStatus, if set, is a status that approves an item's plan, as Approve does.
	ApprovedStatus string `yaml:"approved_status,omitempty"`
	OnDone         struct {
		Transition string `yaml:"transition,omitempty"` // once every project's build landed
		Comment    bool   `yaml:"comment,omitempty"`    // after each project's build
	} `yaml:"on_done,omitempty"`
	// PullEvery is how often agentroom pulls on its own, e.g. 15m; empty means only /backlog pull.
	PullEvery string `yaml:"pull_every,omitempty"`
}

func (c JiraConfig) on() bool { return c.Enabled == nil || *c.Enabled }

// every is PullEvery, 0 when unset or not a duration of at least a minute.
func (c JiraConfig) every() time.Duration {
	d, err := time.ParseDuration(c.PullEvery)
	if err != nil || d < time.Minute {
		return 0
	}
	return d
}

type jiraSource struct {
	cfg              JiraConfig
	base, user, auth string
	http             *http.Client
}

func newJiraSource(c JiraConfig) (*jiraSource, error) {
	base := strings.TrimRight(c.URL, "/")
	if u := os.Getenv("JIRA_URL"); u != "" {
		base = strings.TrimRight(u, "/")
	}
	user, token := os.Getenv("JIRA_USERNAME"), os.Getenv("JIRA_API_TOKEN")
	switch {
	case base == "":
		return nil, errors.New("jira: no url in sources.yaml")
	case c.JQL == "":
		return nil, errors.New("jira: no jql in sources.yaml")
	case len(c.Projects) == 0:
		return nil, errors.New("jira: no projects in sources.yaml (which component or label is which project)")
	case user == "" || token == "":
		return nil, errors.New("jira: set JIRA_USERNAME and JIRA_API_TOKEN in agentroom's environment")
	}
	if c.ProjectsFrom != "" && c.ProjectsFrom != "components" && c.ProjectsFrom != "labels" {
		return nil, fmt.Errorf("jira: projects_from %q: want components or labels", c.ProjectsFrom)
	}
	for typ, kind := range c.Kinds {
		if !itemKinds[kind] {
			return nil, fmt.Errorf("jira: kinds: %s → %q: want feature, bug or chore", typ, kind)
		}
	}
	return &jiraSource{cfg: c, base: base, user: user, auth: token, http: &http.Client{Timeout: 30 * time.Second}}, nil
}

// call sends one request and decodes a JSON answer into out (when not nil).
func (j *jiraSource) call(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, j.base+path, rd)
	if err != nil {
		return err
	}
	req.SetBasicAuth(j.user, j.auth)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := j.http.Do(req)
	if err != nil {
		return fmt.Errorf("jira: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			ErrorMessages []string          `json:"errorMessages"`
			Errors        map[string]string `json:"errors"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := strings.Join(e.ErrorMessages, "; ")
		for k, v := range e.Errors {
			msg += "; " + k + ": " + v
		}
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
			if len(msg) > 200 {
				msg = msg[:200] + "…"
			}
		}
		return fmt.Errorf("jira: %s %s: %s: %s", method, strings.SplitN(path, "?", 2)[0], resp.Status, strings.TrimPrefix(msg, "; "))
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

type jiraIssue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary   string `json:"summary"`
		IssueType struct {
			Name string `json:"name"`
		} `json:"issuetype"`
		Status struct {
			Name           string `json:"name"`
			StatusCategory struct {
				Key string `json:"key"` // new | indeterminate | done
			} `json:"statusCategory"`
		} `json:"status"`
		Components []struct {
			Name string `json:"name"`
		} `json:"components"`
		Labels      []string        `json:"labels"`
		Description json.RawMessage `json:"description"` // ADF; asked for only by the Noodle adapter
	} `json:"fields"`
}

const jiraFields = "summary,issuetype,status,components,labels"

// search runs the JQL, page by page, asking for fields.
func (j *jiraSource) search(ctx context.Context, fields string) ([]jiraIssue, error) {
	var all []jiraIssue
	token := ""
	for page := 0; page < 50; page++ { // 50 pages of 100: a JQL that big is a mistake
		q := url.Values{"jql": {j.cfg.JQL}, "fields": {fields}, "maxResults": {"100"}}
		if token != "" {
			q.Set("nextPageToken", token)
		}
		var res struct {
			Issues        []jiraIssue `json:"issues"`
			NextPageToken string      `json:"nextPageToken"`
			IsLast        bool        `json:"isLast"`
		}
		if err := j.call(ctx, http.MethodGet, "/rest/api/3/search/jql?"+q.Encode(), nil, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Issues...)
		if res.IsLast || res.NextPageToken == "" {
			return all, nil
		}
		token = res.NextPageToken
	}
	return nil, errors.New("jira: the jql matches more than 5000 issues; narrow it")
}

// Pull runs the JQL and maps each issue.
func (j *jiraSource) Pull(ctx context.Context) ([]Remote, []string, error) {
	found, err := j.search(ctx, jiraFields)
	if err != nil {
		return nil, nil, err
	}
	var issues []Remote
	var skipped []string
	for _, is := range found {
		r, why := j.remote(is)
		if why != "" {
			skipped = append(skipped, is.Key+": "+why)
			continue
		}
		issues = append(issues, r)
	}
	return issues, skipped, nil
}

// remote maps an issue, or says why it's left out.
func (j *jiraSource) remote(is jiraIssue) (Remote, string) {
	f := is.Fields
	values := f.Labels
	if j.cfg.ProjectsFrom != "labels" {
		values = nil
		for _, c := range f.Components {
			values = append(values, c.Name)
		}
	}
	r := Remote{Key: is.Key, Title: f.Summary, URL: j.base + "/browse/" + is.Key,
		Approved: j.cfg.ApprovedStatus != "" && strings.EqualFold(f.Status.Name, j.cfg.ApprovedStatus)}
	seen := map[string]bool{}
	for _, v := range values {
		if p, ok := j.cfg.Projects[v]; ok && !seen[p] {
			r.Projects, seen[p] = append(r.Projects, p), true
		}
	}
	if len(r.Projects) == 0 {
		field := "components"
		if j.cfg.ProjectsFrom == "labels" {
			field = "labels"
		}
		sort.Strings(values)
		return r, fmt.Sprintf("none of its %s %v is mapped to a project", field, values)
	}
	switch kind, ok := j.cfg.Kinds[f.IssueType.Name]; {
	case ok:
		r.Kind = kind
	case strings.EqualFold(f.IssueType.Name, "bug"):
		r.Kind = "bug"
	default:
		r.Kind = "feature"
	}
	return r, ""
}

// Done comments the build on the issue, and once the item is finished moves it through the
// transition on_done names (by its name or its target status's name).
func (j *jiraSource) Done(ctx context.Context, key, note string, finished bool) error {
	path := "/rest/api/3/issue/" + url.PathEscape(key)
	if j.cfg.OnDone.Comment {
		body := map[string]any{"body": map[string]any{"type": "doc", "version": 1, "content": []any{
			map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": note}}}}}}
		if err := j.call(ctx, http.MethodPost, path+"/comment", body, nil); err != nil {
			return err
		}
	}
	want := j.cfg.OnDone.Transition
	if !finished || want == "" {
		return nil
	}
	var res struct {
		Transitions []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			To   struct {
				Name string `json:"name"`
			} `json:"to"`
		} `json:"transitions"`
	}
	if err := j.call(ctx, http.MethodGet, path+"/transitions", nil, &res); err != nil {
		return err
	}
	var open []string
	for _, t := range res.Transitions {
		if strings.EqualFold(t.Name, want) || strings.EqualFold(t.To.Name, want) {
			return j.call(ctx, http.MethodPost, path+"/transitions", map[string]any{"transition": map[string]string{"id": t.ID}}, nil)
		}
		open = append(open, t.Name)
	}
	var cur jiraIssue
	if err := j.call(ctx, http.MethodGet, path+"?fields=status", nil, &cur); err == nil && strings.EqualFold(cur.Fields.Status.Name, want) {
		return nil // there already
	}
	return fmt.Errorf("jira: %s has no transition %q from its status (open to you: %s)", key, want, strings.Join(open, ", "))
}
