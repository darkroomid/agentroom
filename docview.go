package main

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

// An item's plan, TRD and TSD run to pages, too long for chat messages. /plans detail sends
// each as an HTML file to open, with a button per section that posts just that section here,
// and the plan's caption links the Confluence PRDs they cite.

// docSection is a doc's "## " section: its heading and the Markdown under it.
type docSection struct{ Title, Body string }

// docSections splits md at its "## " headings, ignoring any inside code blocks. The text before
// the first one (title and intro) isn't a section.
func docSections(md string) []docSection {
	var out []docSection
	fence := false
	for _, line := range strings.Split(md, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
		}
		if !fence && strings.HasPrefix(line, "## ") {
			out = append(out, docSection{Title: strings.TrimSpace(line[3:])})
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].Body += line + "\n"
		}
	}
	for i := range out {
		out[i].Body = strings.TrimSpace(out[i].Body)
	}
	return out
}

// sectionLabel is a section's button text: its heading, cut to fit a button.
func sectionLabel(title string) string {
	if utf8.RuneCountInString(title) > 22 {
		return string([]rune(title)[:21]) + "…"
	}
	return title
}

// prdLink is a Confluence PRD a doc cites.
type prdLink struct{ Title, URL string }

var citedPage = regexp.MustCompile(`https://[^\s)>\]"']+/pages/(?:edit-v2/)?([0-9]+)[^\s)>\]"']*|\.prds/([0-9]+)-[^\s)\]"']*\.md`)

// prdLinks lists the Confluence pages md cites, by URL or by mirrored file, titled from the
// workspace's .prds mirror where it has the page.
func (r *Room) prdLinks(md string) []prdLink {
	mirrored := map[string]prdFile{}
	files, _ := readPRDs(prdDir(r.cfg))
	for _, f := range files {
		mirrored[f.ID] = f
	}
	var out []prdLink
	seen := map[string]bool{}
	for _, m := range citedPage.FindAllStringSubmatch(md, -1) {
		id, url := m[1]+m[2], ""
		if m[1] != "" {
			url = m[0]
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		l := prdLink{Title: "Confluence page " + id, URL: url}
		if f, ok := mirrored[id]; ok {
			l.Title = f.Title
			if f.URL != "" {
				l.URL = f.URL
			}
		}
		if l.URL != "" {
			out = append(out, l)
		}
	}
	return out
}

var docPage = template.Must(template.New("doc").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<style>
body{font:16px/1.55 -apple-system,system-ui,"Segoe UI",Roboto,sans-serif;max-width:46rem;margin:2rem auto;padding:0 1rem;color:#1f2328;background:#fff}
.meta{color:#59636e;font-size:.9em}
h1,h2{border-bottom:1px solid #d0d7de;padding-bottom:.3em}
pre{background:#f6f8fa;padding:.8rem;overflow:auto;border-radius:6px}
code{font:.9em ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
table{border-collapse:collapse;display:block;overflow:auto}
th,td{border:1px solid #d0d7de;padding:.35rem .6rem}
th{background:#f6f8fa}
blockquote{margin:0;padding:0 1rem;color:#59636e;border-left:.25rem solid #d0d7de}
@media (prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}.meta,blockquote{color:#9198a1}
pre,th{background:#161b22}th,td,h1,h2{border-color:#30363d}blockquote{border-color:#30363d}a{color:#4493f8}}
</style></head><body>
<p class="meta">{{.Meta}}</p>
{{.Body}}
</body></html>
`))

var docMarkdown = goldmark.New(goldmark.WithExtensions(extension.GFM)) // raw HTML in a doc is left out

// docFile renders md as a standalone, readable HTML page.
func docFile(title, meta, md string) ([]byte, error) {
	var body bytes.Buffer
	if err := docMarkdown.Convert([]byte(md), &body); err != nil {
		return nil, err
	}
	var page bytes.Buffer
	err := docPage.Execute(&page, map[string]any{"Title": title, "Meta": meta, "Body": template.HTML(body.String())})
	return page.Bytes(), err
}

// itemDoc is one of an item's documents: its plan (the feature doc), its TRD or its TSD.
type itemDoc struct {
	key, label, icon string
	path             func(doc string) string // from the feature doc's path
}

var itemDocs = []itemDoc{
	{"plan", "Plan", "📄", func(doc string) string { return doc }},
	{"trd", "TRD", "📐", trdPath},
	{"tsd", "TSD", "📐", tsdPath},
}

// docButton is the callback data of a section button: "doc:<project>:<id>.<doc>.<section>",
// e.g. doc:s3gate:12.tsd.3. The dots keep the last part a plain ID, as onButton requires.
func docButton(project, id string, d itemDoc, section int) string {
	return "doc:" + project + ":" + id + "." + d.key + "." + strconv.Itoa(section)
}

// postPlanDetail sends p's plan, TRD and TSD, each as an HTML file with its sections as
// buttons. The plan's caption links the PRDs they cite; the last file carries Approve / Change
// while p awaits approval. A panel shows the three docs whole instead, so it needs no files or
// section buttons.
func (r *Room) postPlanDetail(ctx context.Context, ans answer, project string, p itemPlan, replyTo int) {
	type file struct {
		d        itemDoc
		path, md string
	}
	var files []file
	var all strings.Builder
	for _, d := range itemDocs {
		raw, err := os.ReadFile(d.path(p.Doc))
		if err != nil && d.key == "plan" {
			ans.say(ctx, "Item #"+p.ID+"'s plan "+r.rel(p.Doc)+" is missing.", replyTo)
			return
		}
		if err == nil && strings.TrimSpace(string(raw)) != "" {
			files = append(files, file{d, r.rel(d.path(p.Doc)), string(raw)})
			all.Write(raw)
		}
	}

	if ans.kind == inPanel {
		var b strings.Builder
		b.WriteString(r.planHead(p, r.rel(p.Doc), all.String()))
		for _, f := range files {
			fmt.Fprintf(&b, "\n\n---\n\n%s **%s** · %s\n\n%s", f.d.icon, f.d.label, f.path, strings.TrimSpace(f.md))
		}
		ans.about("plan #"+p.ID+" docs", false).post(ctx, Post{As: "product", Project: project, Text: b.String(),
			Markdown: true, Buttons: planButtons(project, p), ReplyTo: replyTo})
		return
	}
	for i, f := range files {
		var caption strings.Builder
		if f.d.key == "plan" {
			caption.WriteString(r.planHead(p, f.path, all.String()))
			caption.WriteString("\n\nOpen a file for the whole doc, or tap a section to read it here.")
		} else {
			fmt.Fprintf(&caption, "%s **#%s %s** · %s\n%s", f.d.icon, p.ID, f.d.label, p.Title, f.path)
		}
		kb := sectionButtons(project, p.ID, f.d, f.md)
		if i == len(files)-1 {
			kb = append(kb, planButtons(project, p)...)
		}
		meta := fmt.Sprintf("%s · #%s %s · %s · %s · %s", project, p.ID, p.Title, f.d.label, stageNames[p.Stage], f.path)
		if !r.sendDocFile(ctx, project, p, f.path, f.d.label, meta, f.md, caption.String(), kb, replyTo) {
			return
		}
	}
}

// planHead heads p's docs: its number, title and stage, where its plan is, the PRDs its docs
// cite, and while its spec is missing, how it's coming along.
func (r *Room) planHead(p itemPlan, path, docs string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "📄 **#%s %s** · %s\n%s", p.ID, p.Title, stageNames[p.Stage], path)
	for i, l := range r.prdLinks(docs) {
		if i == 3 {
			break
		}
		fmt.Fprintf(&b, "\nPRD: [%s](%s)", l.Title, l.URL)
	}
	if trd, tsd := specWritten(p); !trd || !tsd {
		if line := r.specLine(p); line != "" {
			b.WriteString("\n" + line)
		}
	}
	return b.String()
}

// sectionButtons are a doc's "## " sections as buttons, three to a row, at most 18 (and none
// whose data would pass Telegram's 64-byte limit).
func sectionButtons(project, id string, d itemDoc, md string) [][]Button {
	var kb [][]Button
	var row []Button
	for i, s := range docSections(md) {
		data := docButton(project, id, d, i)
		if len(data) > 64 || i >= 18 {
			break
		}
		row = append(row, Button{Label: sectionLabel(s.Title), Data: data})
		if len(row) == 3 {
			kb, row = append(kb, row), nil
		}
	}
	if len(row) > 0 {
		kb = append(kb, row)
	}
	return kb
}

// docFileName names an item doc's HTML file after its item folder: 0042-return-ids.tsd.html.
func docFileName(path string) string {
	name := filepath.Base(filepath.Dir(path))
	if doc := strings.TrimSuffix(filepath.Base(path), ".md"); doc != "plan" {
		name += "." + doc
	}
	return name + ".html"
}

// sendDocFile sends md, rendered as a standalone HTML page, as a file with caption (Markdown)
// under it. It reports whether the front end took it, having told the chat when it didn't.
func (r *Room) sendDocFile(ctx context.Context, project string, p itemPlan, path, label, meta, md, caption string,
	kb [][]Button, replyTo int) bool {
	page, err := docFile("#"+p.ID+" "+label+" · "+p.Title, meta, md)
	if err != nil {
		r.say(ctx, "❌ Couldn't render #"+p.ID+"'s "+label+": "+err.Error(), replyTo)
		return false
	}
	post := Post{As: "product", Project: project, Text: caption, Markdown: true, Buttons: kb, ReplyTo: replyTo}
	if _, err := r.ui.File(ctx, post, docFileName(path), page); err != nil {
		log.Printf("%s: send #%s's %s: %v", project, p.ID, label, err)
		r.say(ctx, "❌ Couldn't send #"+p.ID+"'s "+label+": "+tail(err.Error(), 200), replyTo)
		return false
	}
	return true
}

// onDocButton posts the tapped section of one of an item's docs, as a reply to its file. It
// reads the doc as it is now; a section that's gone says so to the tapper only.
func (r *Room) onDocButton(ctx context.Context, in Inbound, project, ref string) {
	answer := in.Answer
	parts := strings.Split(ref, ".")
	id := parts[0]
	var d itemDoc
	for _, k := range itemDocs {
		if len(parts) == 3 && k.key == parts[1] {
			d = k
		}
	}
	p, found := r.findPlan(id)
	var sections []docSection
	i := -1
	if found && p.Doc != "" && d.key != "" {
		raw, _ := os.ReadFile(d.path(p.Doc))
		sections = docSections(string(raw))
		i, _ = strconv.Atoi(parts[2])
	}
	if i < 0 || i >= len(sections) {
		answer("That section is gone. /plans detail " + id + " shows the docs as they are now.")
		return
	}
	answer("")
	s := sections[i]
	pieces := splitMarkdown(d.icon+" #"+p.ID+" "+d.label+" · **"+s.Title+"**\n\n"+s.Body, detailPiece)
	if len(pieces) > detailMessages {
		pieces = pieces[:detailMessages]
		pieces[detailMessages-1] += "\n\n… the rest is in the doc's file above."
	}
	for _, piece := range pieces {
		if _, err := r.ui.Post(ctx, Post{As: "product", Project: project, Text: piece, Markdown: true, ReplyTo: in.Msg}); err != nil {
			return
		}
	}
}
