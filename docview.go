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

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

// A feature doc with its TRD and TSD runs to pages, too long for chat messages. /plans detail
// sends it as one message: the whole doc as an HTML file to open, a caption with its header and
// the Confluence PRDs it cites, and a button per section that posts just that section here.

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

// sectionLabel is a section's button text: TRD and TSD for the engineer's sections, else the
// heading, cut to fit a button.
func sectionLabel(title string) string {
	switch strings.ToLower(title) {
	case "technical requirements":
		return "TRD"
	case "technical specification":
		return "TSD"
	}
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

// docButton is the callback data of a section button: "doc:<project>:<id>.<section>". The
// dot keeps the last part a plain ID, as onButton requires.
func docButton(project, id string, section int) string {
	return "doc:" + project + ":" + id + "." + strconv.Itoa(section)
}

// postPlanDetail sends p's feature doc as a file, with its sections as buttons and, while p
// awaits approval, Approve / Change.
func (r *Room) postPlanDetail(ctx context.Context, project, dir string, p itemPlan, replyTo int) {
	if p.Doc == "" {
		r.say(ctx, "Item #"+p.ID+" has no feature doc (its line has no link to a .md file).", replyTo)
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, p.Doc))
	if err != nil {
		r.say(ctx, "Item #"+p.ID+"'s feature doc "+p.Doc+" is missing.", replyTo)
		return
	}
	md := string(raw)
	meta := fmt.Sprintf("#%s %s · %s · %s", p.ID, p.Title, stageNames[p.Stage], p.Doc)
	file, err := docFile("#"+p.ID+" "+p.Title, project+" · "+meta, md)
	if err != nil {
		r.say(ctx, "❌ Couldn't render #"+p.ID+"'s doc: "+err.Error(), replyTo)
		return
	}

	var kb [][]models.InlineKeyboardButton
	var row []models.InlineKeyboardButton
	sections := docSections(md)
	for i, s := range sections {
		data := docButton(project, p.ID, i)
		if len(data) > 64 || i >= 18 { // Telegram's callback data limit; six rows of three stay readable
			break
		}
		row = append(row, models.InlineKeyboardButton{Text: sectionLabel(s.Title), CallbackData: data})
		if len(row) == 3 {
			kb, row = append(kb, row), nil
		}
	}
	if len(row) > 0 {
		kb = append(kb, row)
	}
	kb = append(kb, planButtons(project, p)...)

	thread := r.threadOf(replyTo)
	if replyTo == 0 {
		thread = r.projectTopic(ctx, project)
	}
	tag := "[" + project + "] "
	if thread != 0 && thread == r.state.Topic(project) {
		tag = ""
	}
	var caption strings.Builder
	fmt.Fprintf(&caption, "%s📄 <b>#%s %s</b> · %s\n%s", esc(tag), esc(p.ID), esc(p.Title), stageNames[p.Stage], esc(p.Doc))
	for i, l := range r.prdLinks(md) {
		if i == 3 {
			break
		}
		fmt.Fprintf(&caption, "\nPRD: <a href=\"%s\">%s</a>", esc(l.URL), esc(l.Title))
	}
	if len(sections) > 0 {
		caption.WriteString("\n\nOpen the file for the whole doc, or tap a section to read it here.")
	}

	b := r.bots["product"]
	if b == nil {
		b = r.bots[r.cfg.Listener]
	}
	params := &bot.SendDocumentParams{ChatID: r.cfg.ChatID, MessageThreadID: thread,
		Document: &models.InputFileUpload{Filename: strings.TrimSuffix(filepath.Base(p.Doc), ".md") + ".html", Data: bytes.NewReader(file)},
		Caption:  caption.String(), ParseMode: models.ParseModeHTML}
	if len(kb) > 0 {
		params.ReplyMarkup = &models.InlineKeyboardMarkup{InlineKeyboard: kb}
	}
	if replyTo != 0 {
		params.ReplyParameters = &models.ReplyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
	}
	msg, err := b.SendDocument(ctx, params)
	if err != nil {
		log.Printf("%s: send #%s's doc: %v", project, p.ID, err)
		r.say(ctx, "❌ Couldn't send #"+p.ID+"'s doc: "+tail(err.Error(), 200), replyTo)
		return
	}
	if thread != 0 {
		r.noteTopic(msg.ID, thread)
	}
}

// onDocButton posts the tapped section of an item's doc, as a reply to the doc. It reads the
// doc as it is now; a section that's gone says so to the tapper only.
func (r *Room) onDocButton(ctx context.Context, receiver *bot.Bot, q *models.CallbackQuery, project, dir, ref string) {
	answer := func(text string) {
		_, _ = receiver.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: text})
	}
	id, n, _ := strings.Cut(ref, ".")
	i, err := strconv.Atoi(n)
	p, found := findPlan(dir, id)
	var raw []byte
	if found && p.Doc != "" {
		raw, _ = os.ReadFile(filepath.Join(dir, p.Doc))
	}
	sections := docSections(string(raw))
	if err != nil || raw == nil || i < 0 || i >= len(sections) {
		answer("That section is gone. /plans detail " + id + " shows the doc as it is now.")
		return
	}
	answer("")
	s := sections[i]
	replyTo := 0
	if q.Message.Message != nil {
		replyTo = q.Message.Message.ID
	}
	pieces := splitMarkdown("📄 #"+p.ID+" · **"+s.Title+"**\n\n"+s.Body, detailPiece)
	if len(pieces) > detailMessages {
		pieces = pieces[:detailMessages]
		pieces[detailMessages-1] += "\n\n… the rest is in the doc's file above."
	}
	for _, piece := range pieces {
		if _, err := r.postIn(ctx, "product", project, piece, nil, replyTo); err != nil {
			return
		}
	}
}
