package main

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// Agents write Markdown. Telegram renders only a few HTML tags (b, i, s, code, pre, a,
// blockquote), so toTelegramHTML maps Markdown onto those: headings become bold lines, list
// items get "•" or their number, and tables become aligned monospace. HTML is used rather than
// Telegram's MarkdownV2, which rejects a message over one unescaped "." or "-".

var markdown = goldmark.New(goldmark.WithExtensions(extension.Strikethrough, extension.Table, extension.TaskList))

// toTelegramHTML renders Markdown as Telegram HTML.
func toTelegramHTML(md string) string {
	src := []byte(md)
	r := &tgRenderer{src: src}
	return strings.TrimSpace(r.blocks(markdown.Parser().Parse(text.NewReader(src)), "\n\n"))
}

type tgRenderer struct{ src []byte }

// esc escapes what Telegram's HTML needs escaped: & < > everywhere, and " inside an href.
var esc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace

// blocks renders n's children, separated by sep.
func (r *tgRenderer) blocks(n ast.Node, sep string) string {
	var parts []string
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if s := r.block(c); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, sep)
}

func (r *tgRenderer) block(n ast.Node) string {
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		return r.inlines(n)
	case *ast.Heading:
		return "<b>" + r.inlines(n) + "</b>"
	case *ast.ThematicBreak:
		return "──────────"
	case *ast.FencedCodeBlock:
		code := esc(strings.TrimRight(r.lines(n), "\n"))
		if lang := string(n.Language(r.src)); lang != "" {
			return `<pre><code class="language-` + esc(lang) + `">` + code + "</code></pre>"
		}
		return "<pre>" + code + "</pre>"
	case *ast.CodeBlock:
		return "<pre>" + esc(strings.TrimRight(r.lines(n), "\n")) + "</pre>"
	case *ast.HTMLBlock:
		return esc(strings.TrimRight(r.lines(n), "\n"))
	case *ast.Blockquote:
		return "<blockquote>" + r.blocks(n, "\n") + "</blockquote>"
	case *ast.List:
		return r.list(n)
	case *east.Table:
		return r.table(n)
	}
	return r.blocks(n, "\n\n")
}

// list renders items as "• item" or "3. item"; an item's further lines and nested lists are
// indented under its text.
func (r *tgRenderer) list(l *ast.List) string {
	var items []string
	num := l.Start
	for it := l.FirstChild(); it != nil; it = it.NextSibling() {
		mark := "• "
		if l.IsOrdered() {
			mark = strconv.Itoa(num) + ". "
			num++
		}
		sep := "\n"
		if !l.IsTight {
			sep = "\n\n"
		}
		body := r.blocks(it, sep)
		pad := strings.Repeat(" ", utf8.RuneCountInString(mark))
		items = append(items, mark+strings.ReplaceAll(body, "\n", "\n"+pad))
	}
	if l.IsTight {
		return strings.Join(items, "\n")
	}
	return strings.Join(items, "\n\n")
}

// table renders as monospace with padded columns: Telegram has no tables.
func (r *tgRenderer) table(t *east.Table) string {
	var rows [][]string
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		var cells []string
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			cells = append(cells, plainText(r.inlines(c)))
		}
		rows = append(rows, cells)
	}
	var width []int
	for _, row := range rows {
		for i, c := range row {
			if i >= len(width) {
				width = append(width, 0)
			}
			width[i] = max(width[i], utf8.RuneCountInString(c))
		}
	}
	var b strings.Builder
	for i, row := range rows {
		for j, c := range row {
			if j > 0 {
				b.WriteString(" │ ")
			}
			b.WriteString(c)
			if j < len(row)-1 {
				b.WriteString(strings.Repeat(" ", width[j]-utf8.RuneCountInString(c)))
			}
		}
		b.WriteString("\n")
		if i == 0 && len(rows) > 1 {
			for j, w := range width {
				if j > 0 {
					b.WriteString("─┼─")
				}
				b.WriteString(strings.Repeat("─", w))
			}
			b.WriteString("\n")
		}
	}
	return "<pre>" + esc(strings.TrimRight(b.String(), "\n")) + "</pre>"
}

var tag = regexp.MustCompile(`<[^>]*>`)

// plainText undoes rendering, for a table cell that must be monospace text.
func plainText(s string) string { return html.UnescapeString(tag.ReplaceAllString(s, "")) }

func (r *tgRenderer) lines(n ast.Node) string {
	var b strings.Builder
	for i := 0; i < n.Lines().Len(); i++ {
		seg := n.Lines().At(i)
		b.Write(seg.Value(r.src))
	}
	return b.String()
}

func (r *tgRenderer) inlines(n ast.Node) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		b.WriteString(r.inline(c))
	}
	return b.String()
}

func (r *tgRenderer) inline(n ast.Node) string {
	switch n := n.(type) {
	case *ast.Text:
		s := esc(string(n.Segment.Value(r.src)))
		if n.SoftLineBreak() || n.HardLineBreak() {
			s += "\n"
		}
		return s
	case *ast.String:
		return esc(string(n.Value))
	case *ast.CodeSpan:
		return "<code>" + esc(r.raw(n)) + "</code>"
	case *ast.Emphasis:
		if n.Level >= 2 {
			return "<b>" + r.inlines(n) + "</b>"
		}
		return "<i>" + r.inlines(n) + "</i>"
	case *east.Strikethrough:
		return "<s>" + r.inlines(n) + "</s>"
	case *ast.Link:
		return link(string(n.Destination), r.inlines(n))
	case *ast.AutoLink:
		u := string(n.URL(r.src))
		return link(u, esc(string(n.Label(r.src))))
	case *ast.Image:
		return link(string(n.Destination), r.inlines(n))
	case *ast.RawHTML:
		var b strings.Builder
		for i := 0; i < n.Segments.Len(); i++ {
			seg := n.Segments.At(i)
			b.Write(seg.Value(r.src))
		}
		return esc(b.String())
	case *east.TaskCheckBox:
		if n.IsChecked {
			return "☑ "
		}
		return "☐ "
	}
	return r.inlines(n)
}

// raw is the source text of n's children, unrendered (a code span's content).
func (r *tgRenderer) raw(n ast.Node) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			b.Write(t.Segment.Value(r.src))
		} else if s, ok := c.(*ast.String); ok {
			b.Write(s.Value)
		}
	}
	return b.String()
}

// link is an <a> for a web link. Telegram rejects other targets, and a relative one such as a
// feature doc's path means nothing in the chat, so those show as "label (target)".
func link(dest, label string) string {
	if strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "mailto:") {
		return `<a href="` + esc(dest) + `">` + label + "</a>"
	}
	if dest == "" || plainText(label) == dest {
		return label
	}
	return label + " (" + esc(dest) + ")"
}

// splitMarkdown splits Markdown into pieces of about n bytes at line breaks, like split, and
// keeps code fences whole: a piece that ends inside a fenced block closes it, and the next
// piece reopens it.
func splitMarkdown(s string, n int) []string {
	pieces := split(s, n)
	reopen := ""
	for i, p := range pieces {
		if reopen != "" {
			p = reopen + "\n" + p
		}
		open := ""
		for _, line := range strings.Split(p, "\n") {
			t := strings.TrimSpace(line)
			switch {
			case open == "" && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")):
				open = t
			case open != "" && strings.HasPrefix(t, open[:3]) && strings.Trim(t, open[:1]) == "":
				open = ""
			}
		}
		reopen = open
		if open != "" {
			p += "\n" + open[:3]
		}
		pieces[i] = p
	}
	return pieces
}
