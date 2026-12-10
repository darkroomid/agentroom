package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A PRD is a Confluence page mirrored as Markdown in <workspace_root>/.prds/<id>-<slug>.md.
// The files are the list of tracked pages: /prd add writes one, /prd rm deletes it, and
// /prd sync rewrites each whose Confluence version moved. The mirror is read-only; edit
// the page in Confluence.

func prdDir(cfg *Config) string { return filepath.Join(cfg.WorkspaceRoot, ".prds") }

// prdPage is a page as Confluence returns it, its body already Markdown.
type prdPage struct {
	ID, Title, URL string
	Version        int
	Body           string
}

// prdFile is a tracked page as its file's front matter records it.
type prdFile struct {
	Path, ID, Title, URL string
	Version              int
	Synced               string
}

type confluence struct {
	base, user, token string // base is CONFLUENCE_URL, e.g. https://yourco.atlassian.net/wiki
	http              *http.Client
}

// confluenceFromEnv reads the same variables the mcp-atlassian server uses.
func confluenceFromEnv() (*confluence, error) {
	c := &confluence{base: strings.TrimRight(os.Getenv("CONFLUENCE_URL"), "/"),
		user: os.Getenv("CONFLUENCE_USERNAME"), token: os.Getenv("CONFLUENCE_API_TOKEN"),
		http: &http.Client{Timeout: 30 * time.Second}}
	if c.base == "" || c.user == "" || c.token == "" {
		return nil, errors.New("set CONFLUENCE_URL, CONFLUENCE_USERNAME and CONFLUENCE_API_TOKEN where agentroom starts")
	}
	return c, nil
}

// page fetches a page with its body in Atlassian Document Format and converts it to Markdown.
func (c *confluence) page(ctx context.Context, id string) (prdPage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.base+"/api/v2/pages/"+id+"?body-format=atlas_doc_format", nil)
	if err != nil {
		return prdPage{}, err
	}
	req.SetBasicAuth(c.user, c.token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return prdPage{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return prdPage{}, errors.New("Confluence refused the credentials" + confluenceReason(resp) +
			". CONFLUENCE_USERNAME must be your Atlassian account email and CONFLUENCE_API_TOKEN a token" +
			" made with \"Create API token\", not \"Create API token with scopes\"")
	case http.StatusForbidden:
		return prdPage{}, errors.New("no permission to read this page" + confluenceReason(resp))
	case http.StatusNotFound:
		return prdPage{}, errors.New("not found (deleted, or no access)")
	default:
		return prdPage{}, fmt.Errorf("Confluence answered %s%s", resp.Status, confluenceReason(resp))
	}
	var p struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		Version struct {
			Number int `json:"number"`
		} `json:"version"`
		Body struct {
			ADF struct {
				Value string `json:"value"`
			} `json:"atlas_doc_format"`
		} `json:"body"`
		Links struct {
			Base  string `json:"base"`
			WebUI string `json:"webui"`
		} `json:"_links"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return prdPage{}, fmt.Errorf("unreadable answer: %v", err)
	}
	body, err := adfToMarkdown(p.Body.ADF.Value)
	if err != nil {
		return prdPage{}, err
	}
	base := p.Links.Base
	if base == "" {
		base = c.base
	}
	return prdPage{ID: p.ID, Title: p.Title, URL: base + p.Links.WebUI, Version: p.Version.Number, Body: body}, nil
}

// confluenceReason is the "message" of an error answer, e.g. ` ("Unauthorized; scope does not
// match")`, or "" when the answer has none (the site answers a bad login with an HTML page).
func confluenceReason(resp *http.Response) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e) != nil || e.Message == "" {
		return ""
	}
	return " (" + e.Message + ")"
}

var (
	pageIDInPath  = regexp.MustCompile(`/pages/(?:edit-v2/)?([0-9]+)`)
	pageIDInQuery = regexp.MustCompile(`[?&]pageId=([0-9]+)`)
	digitsOnly    = regexp.MustCompile(`^[0-9]+$`)
)

// pageID takes a page ID or any Confluence page URL that holds one.
func pageID(s string) (string, bool) {
	if digitsOnly.MatchString(s) {
		return s, true
	}
	for _, re := range []*regexp.Regexp{pageIDInPath, pageIDInQuery} {
		if m := re.FindStringSubmatch(s); m != nil {
			return m[1], true
		}
	}
	return "", false
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(title string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(s) > 60 {
		s = strings.TrimRight(s[:60], "-")
	}
	if s == "" {
		s = "page"
	}
	return s
}

// readPRDs lists the tracked pages, in file name order. A missing folder tracks none.
func readPRDs(dir string) ([]prdFile, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.md"))
	if err != nil {
		return nil, err
	}
	var files []prdFile
	for _, path := range matches {
		f, err := readPRDHeader(path)
		if err != nil {
			return nil, err
		}
		if f.ID != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// readPRDHeader reads a file's front matter. A file without confluence_id isn't a PRD.
func readPRDHeader(path string) (prdFile, error) {
	fh, err := os.Open(path)
	if err != nil {
		return prdFile{}, err
	}
	defer fh.Close()
	f := prdFile{Path: path}
	sc := bufio.NewScanner(fh)
	if !sc.Scan() || sc.Text() != "---" {
		return prdFile{}, nil
	}
	for sc.Scan() && sc.Text() != "---" {
		key, value, _ := strings.Cut(sc.Text(), ": ")
		switch key {
		case "confluence_id":
			f.ID = value
		case "title":
			f.Title, _ = strconv.Unquote(value)
		case "url":
			f.URL = value
		case "version":
			f.Version, _ = strconv.Atoi(value)
		case "synced":
			f.Synced = value
		}
	}
	return f, sc.Err()
}

// writePRD writes p's file, replacing any older file of the same page (its title may have
// changed). It writes a temporary file and renames it, so a crash never leaves half a PRD.
func writePRD(dir string, p prdPage, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, p.ID+"-"+slug(p.Title)+".md")
	content := fmt.Sprintf("---\nconfluence_id: %s\ntitle: %s\nurl: %s\nversion: %d\nsynced: %s\n---\n\n# %s\n\n%s",
		p.ID, strconv.Quote(p.Title), p.URL, p.Version, now.UTC().Format(time.RFC3339), p.Title, p.Body)
	tmp, err := os.CreateTemp(dir, ".prd-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	old, _ := filepath.Glob(filepath.Join(dir, p.ID+"-*.md"))
	for _, o := range old {
		if o != path {
			os.Remove(o)
		}
	}
	return path, nil
}

// prdCmd answers /prd, /prd add <page>, /prd sync [page] and /prd rm <page>.
func (r *Room) prdCmd(ctx context.Context, ans answer, arg string, replyTo int) {
	sub, rest, _ := strings.Cut(arg, " ")
	rest = strings.TrimSpace(rest)
	dir := prdDir(r.cfg)
	var reply string
	switch sub {
	case "":
		files, err := readPRDs(dir)
		if err != nil {
			ans.about("PRDs", false).say(ctx, "❌ "+err.Error(), replyTo)
			return
		}
		if len(files) == 0 {
			ans.about("PRDs", false).say(ctx, "📄 No PRDs yet. Add one: /prd add <Confluence page url>", replyTo)
			return
		}
		heading := "📄 PRDs in " + dir
		lines := []string{heading}
		parts := []PanelPart{{Text: heading}}
		var buttons []Button
		for _, f := range files {
			day, _, _ := strings.Cut(f.Synced, "T")
			line := fmt.Sprintf("%s %s (v%d, synced %s)", f.ID, f.Title, f.Version, day)
			label := sectionLabel(f.Title)
			var row []Button
			if b, ok := tap("🔄 "+label, "-", "prdsync."+f.ID); ok {
				row = append(row, b)
			}
			if b, ok := tap("🗑 "+label, "-", "prdrm."+f.ID); ok {
				row = append(row, b)
			}
			buttons = append(buttons, row...)
			lines = append(lines, line)
			parts = append(parts, PanelPart{Text: line, Buttons: row})
		}
		ans.about("PRDs", false).post(ctx, Post{
			Text: strings.Join(lines, "\n"), Buttons: tapRows(2, buttons...), Parts: parts, ReplyTo: replyTo,
		})
		return
	case "add":
		reply = r.addPRD(ctx, dir, rest)
	case "sync":
		reply = r.syncPRDs(ctx, dir, rest)
	case "rm":
		reply = removePRD(dir, rest)
	default:
		reply = "Usage: /prd · /prd add <page url or id> · /prd sync [page] · /prd rm <page>"
	}
	ans.say(ctx, reply, replyTo)
}

func (r *Room) addPRD(ctx context.Context, dir, arg string) string {
	id, ok := pageID(arg)
	if !ok {
		return "Usage: /prd add <Confluence page url or id>"
	}
	c, err := confluenceFromEnv()
	if err != nil {
		return "❌ " + err.Error()
	}
	p, err := c.page(ctx, id)
	if err != nil {
		return "❌ Page " + id + ": " + err.Error()
	}
	path, err := writePRD(dir, p, time.Now())
	if err != nil {
		return "❌ " + err.Error()
	}
	return fmt.Sprintf("📄 Added %s (v%d) → %s", p.Title, p.Version, path)
}

// syncPRDs refreshes every tracked page, or the one arg names. A page is rewritten only when
// its version moved, and one that fails keeps its last good file.
func (r *Room) syncPRDs(ctx context.Context, dir, arg string) string {
	files, err := readPRDs(dir)
	if err != nil {
		return "❌ " + err.Error()
	}
	if arg != "" {
		id, ok := pageID(arg)
		files = slices.DeleteFunc(files, func(f prdFile) bool { return !ok || f.ID != id })
		if len(files) == 0 {
			return "Not tracked: " + arg + ". Add it with /prd add " + arg
		}
	}
	if len(files) == 0 {
		return "📄 No PRDs yet. Add one: /prd add <Confluence page url>"
	}
	c, err := confluenceFromEnv()
	if err != nil {
		return "❌ " + err.Error()
	}
	var updated, failed []string
	unchanged := 0
	for _, f := range files {
		p, err := c.page(ctx, f.ID)
		switch {
		case err != nil:
			failed = append(failed, f.ID+" "+f.Title+": "+err.Error())
		case p.Version == f.Version:
			unchanged++
		default:
			if _, err := writePRD(dir, p, time.Now()); err != nil {
				failed = append(failed, f.ID+" "+f.Title+": "+err.Error())
				continue
			}
			updated = append(updated, fmt.Sprintf("%s (v%d→v%d)", p.Title, f.Version, p.Version))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "📄 %d updated · %d unchanged · %d failed", len(updated), unchanged, len(failed))
	for _, u := range updated {
		b.WriteString("\n✏️ " + u)
	}
	for _, f := range failed {
		b.WriteString("\n❌ " + f)
	}
	return b.String()
}

func removePRD(dir, arg string) string {
	id, ok := pageID(arg)
	if !ok {
		return "Usage: /prd rm <Confluence page url or id>"
	}
	files, err := readPRDs(dir)
	if err != nil {
		return "❌ " + err.Error()
	}
	for _, f := range files {
		if f.ID == id {
			if err := os.Remove(f.Path); err != nil {
				return "❌ " + err.Error()
			}
			return "🗑 Stopped tracking " + f.Title
		}
	}
	return "Not tracked: " + arg
}
