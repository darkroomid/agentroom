package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AlexanderGrooff/mermaid-ascii/pkg/diagram"
	"github.com/AlexanderGrooff/mermaid-ascii/pkg/render"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// An agent's Markdown draws in parts. Prose goes through glamour, which keeps a chat's line
// breaks. Code keeps its lines as written: coloured, after a bar, a line too wide for the
// bubble going on in the rows under it after a "↪". A mermaid diagram draws as a picture in text. Lines of prose laid
// out in columns, like git's diffstat, draw as code so their columns hold.

// tuiPart is a piece of a message's Markdown that draws its own way.
type tuiPart struct {
	kind tuiPartKind
	lang string // a code block's language
	text string // the prose's Markdown, the code, or the diagram's source
}

type tuiPartKind int

const (
	prosePart tuiPartKind = iota
	codePart
	diagramPart
)

// splitParts cuts md at its top-level code blocks and at runs of two or more lines laid out in
// columns in its top-level paragraphs. Code inside a list or a quote stays in the prose. Raw
// HTML in the prose shows as text, as in Telegram: an agent's "/use <name>" means a
// placeholder, which glamour would drop.
func splitParts(md string) []tuiPart {
	src := []byte(md)
	doc := markdown.Parser().Parse(text.NewReader(src))
	tags := htmlTags(doc, src)
	var parts []tuiPart
	from := 0 // where the prose not yet in parts starts
	prose := func(to int) {
		if strings.TrimSpace(md[from:to]) == "" {
			return
		}
		var b strings.Builder
		for _, i := range tags {
			if i >= from && i < to {
				b.WriteString(md[from:i] + "&lt;")
				from = i + 1
			}
		}
		parts = append(parts, tuiPart{kind: prosePart, text: b.String() + md[from:to]})
	}
	cut := func(start, end int, p tuiPart) {
		prose(start)
		parts, from = append(parts, p), end
	}
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		switch n := n.(type) {
		case *ast.FencedCodeBlock:
			p := tuiPart{kind: codePart, lang: string(n.Language(src)), text: string(n.Lines().Value(src))}
			if strings.EqualFold(p.lang, "mermaid") {
				p.kind = diagramPart
			}
			cut(lineStart(src, n.Pos()), fenceEnd(src, n), p)
		case *ast.CodeBlock:
			l := n.Lines()
			cut(lineStart(src, l.At(0).Start), lineEnd(src, l.At(l.Len()-1).Start),
				tuiPart{kind: codePart, text: string(l.Value(src))})
		case *ast.Paragraph:
			for _, run := range columnRuns(n, src) {
				cut(run[0], run[1], tuiPart{kind: codePart, text: dedent(md[run[0]:run[1]])})
			}
		}
	}
	prose(len(md))
	return parts
}

// htmlTags are where the tags of doc's raw HTML start in src, in order.
func htmlTags(doc ast.Node, src []byte) []int {
	var at []int
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		var segs *text.Segments
		switch n := n.(type) {
		case *ast.RawHTML:
			segs = n.Segments
		case *ast.HTMLBlock:
			segs = n.Lines()
		}
		for i := 0; entering && segs != nil && i < segs.Len(); i++ {
			for j := segs.At(i).Start; j < segs.At(i).Stop; j++ {
				if src[j] == '<' {
					at = append(at, j)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	slices.Sort(at)
	return at
}

// lineStart is where the line holding src[i] starts.
func lineStart(src []byte, i int) int {
	for i > 0 && src[i-1] != '\n' {
		i--
	}
	return i
}

// lineEnd is past the end of the line holding src[i], its newline included.
func lineEnd(src []byte, i int) int {
	for i < len(src) && src[i] != '\n' {
		i++
	}
	return min(i+1, len(src))
}

// fenceEnd is past the line of n's closing fence, or past its last line when it has none.
func fenceEnd(src []byte, n *ast.FencedCodeBlock) int {
	open := strings.TrimLeft(string(src[lineStart(src, n.Pos()):lineEnd(src, n.Pos())]), " ")
	fence := open[:len(open)-len(strings.TrimLeft(open, "`~"))] // ``` or ~~~, as long as it opened
	end := lineEnd(src, n.Pos())
	if l := n.Lines(); l.Len() > 0 {
		end = lineEnd(src, l.At(l.Len()-1).Start)
	}
	if next := lineEnd(src, end); end < len(src) && strings.HasPrefix(strings.TrimLeft(string(src[end:next]), " "), fence) {
		return next
	}
	return end
}

// A diffstat's "name | count" line is laid out in columns. Any other line may be when it has a
// gap of two spaces or a tab inside it, but only a run whose gaps line up is: two spaces after
// a sentence's full stop make a gap too.
var (
	diffstat = regexp.MustCompile(` \| +(\d+|Bin)\b`)
	gapped   = regexp.MustCompile(`\S( {2,}|\t)[ \t]*\S`)
	gapEnd   = regexp.MustCompile(`\S(?: {2,}|\t)[ \t]*`)
)

// columnRuns are p's runs of two or more lines laid out in columns, each as the span of src
// from its first line's start to past its last line.
func columnRuns(p *ast.Paragraph, src []byte) [][2]int {
	var runs [][2]int
	lines := p.Lines()
	var run []string // the lines before line i that may be in columns
	for i := 0; i <= lines.Len(); i++ {
		if i < lines.Len() {
			start := lineStart(src, lines.At(i).Start)
			if l := string(src[start:lineEnd(src, start)]); diffstat.MatchString(l) || gapped.MatchString(l) {
				run = append(run, l)
				continue
			}
		}
		if len(run) >= 2 && inColumns(run) {
			runs = append(runs, [2]int{lineStart(src, lines.At(i-len(run)).Start), lineEnd(src, lines.At(i-1).Start)})
		}
		run = nil
	}
	return runs
}

// inColumns reports whether lines are a diffstat, or have a gap that ends in the same column in
// every one of them.
func inColumns(lines []string) bool {
	if !slices.ContainsFunc(lines, func(l string) bool { return !diffstat.MatchString(l) }) {
		return true
	}
	shared := gapCols(lines[0])
	for _, l := range lines[1:] {
		cols := gapCols(l)
		shared = slices.DeleteFunc(shared, func(c int) bool { return !slices.Contains(cols, c) })
	}
	return len(shared) > 0
}

// gapCols are the columns where l's text resumes after each gap inside it.
func gapCols(l string) []int {
	l = expandTabs(l)
	var cols []int
	for _, m := range gapEnd.FindAllStringIndex(l, -1) {
		cols = append(cols, lipgloss.Width(l[:m[1]]))
	}
	return cols
}

// dedent takes from each line of s as much of its indent as the least indented line that has
// one. A line with none keeps its place: output whose surrounding spaces were trimmed, like the
// diffstat in a review's message, lost its first line's indent and only that one's.
func dedent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	least := -1
	for _, l := range lines {
		if in := len(l) - len(strings.TrimLeft(l, " \t")); in > 0 && (least < 0 || in < least) {
			least = in
		}
	}
	for i, l := range lines {
		lines[i] = l[min(max(least, 0), len(l)-len(strings.TrimLeft(l, " \t"))):]
	}
	return strings.Join(lines, "\n")
}

// body draws a message's text w wide: Markdown in its parts, a blank line between them, or
// plain text wrapped.
func (m *tuiModel) body(msg tuiMsg, w int) []string {
	if !msg.md {
		return plainLines(msg.text, w)
	}
	var out []string
	for _, p := range splitParts(msg.text) {
		var lines []string
		switch p.kind {
		case prosePart:
			lines = m.prose(p.text, w)
		case codePart:
			lines = codeLines(p.text, p.lang, w)
		case diagramPart:
			lines = diagramLines(p.text, w)
		}
		if len(out) > 0 && len(lines) > 0 {
			out = append(out, "")
		}
		out = append(out, lines...)
	}
	return out
}

// plainLines wraps s w wide.
func plainLines(s string, w int) []string {
	lines := strings.Split(lipgloss.NewStyle().Width(w).Render(s), "\n")
	for i, l := range lines {
		lines[i] = trimEnd(l)
	}
	return lines
}

// inlineCode is a single-backtick span. Fences are already split out of the prose this draws.
var inlineCode = regexp.MustCompile("`([^`\n]+)`")

// keepTicks escapes a single-backtick span so glamour draws the backticks as text.
func keepTicks(md string) string {
	return inlineCode.ReplaceAllString(md, "\\`$1\\`")
}

// prose draws Markdown w wide through glamour. A single newline breaks the line, as in a chat;
// a word wider than w breaks where it passes it.
func (m *tuiModel) prose(md string, w int) []string {
	r := m.renderers[w]
	if r == nil {
		style, none := styles.DarkStyleConfig, uint(0)
		style.Document.Margin = &none // the bubble has its own
		// glamour lets a line end one past its width when the last word ends in "," or ".".
		r, _ = glamour.NewTermRenderer(glamour.WithStyles(style), glamour.WithWordWrap(w-1), glamour.WithPreservedNewLines())
		m.renderers[w] = r
	}
	if r == nil {
		return plainLines(md, w)
	}
	out, err := r.Render(keepTicks(md))
	if err != nil {
		return plainLines(md, w)
	}
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		lines = append(lines, strings.Split(ansi.Hardwrap(trimEnd(l), w, true), "\n")...)
	}
	return trimBlank(lines)
}

// trimEnd drops the spaces glamour pads a line with, so a bubble fits its text.
func trimEnd(line string) string {
	return ansi.Truncate(line, lipgloss.Width(strings.TrimRight(ansi.Strip(line), " ")), "")
}

// trimBlank drops the blank lines around lines.
func trimBlank(lines []string) []string {
	blank := func(l string) bool { return strings.TrimSpace(ansi.Strip(l)) == "" }
	for len(lines) > 0 && blank(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	return lines
}

var (
	codeBar   = fg("240").Render("▎") + " "
	codeMore  = dim.Render("↪")
	codeStyle = chromastyles.Get("monokai")
)

// codeLines draws code w wide: its language dim on top, then each line after a bar, coloured
// when chroma knows the language. A line wider than w goes on in the rows under it, each
// after a dim "↪". A row that broke at a space starts with that space, so "↪ " continues
// after a space and "↪" straight on, and selText can join the rows back into the line.
func codeLines(code, lang string, w int) []string {
	var out []string
	if lang != "" {
		out = append(out, codeBar+dim.Render(lang))
	}
	first := max(1, w-lipgloss.Width(codeBar))
	more := max(1, first-lipgloss.Width(codeMore))
	for _, line := range colourCode(expandTabs(strings.TrimRight(code, "\n")), lang) {
		for i, row := range wrapRuns(line, first, more) {
			out = append(out, codeBar+map[bool]string{true: codeMore}[i > 0]+row)
		}
	}
	return out
}

// codeRun is a piece of a line of code in one style.
type codeRun struct {
	style lipgloss.Style
	text  string
}

// wrapRuns draws line's runs in rows, the first at most first cells wide and the rest at most
// more. A row that runs past its width breaks at the last space whose text before it fits,
// and that space starts the next row. A row with no space breaks at the width.
func wrapRuns(line []codeRun, first, more int) []string {
	if len(line) == 0 {
		return []string{""}
	}
	var rows []string
	room := first
	for {
		head, tail := fitRuns(line, room)
		rows = append(rows, renderRuns(head))
		if len(tail) == 0 {
			return rows
		}
		line, room = tail, more
	}
}

// fitRuns takes the prefix of line that fits in room cells. The rest is tail, which starts
// with the space it breaks on. A space in the first cell is no place to break.
func fitRuns(line []codeRun, room int) (head, tail []codeRun) {
	width := 0
	spaceRun, spaceAt := 0, 0
	found := false
	for i, run := range line {
		for j, r := range run.text {
			if r == ' ' && width > 0 && width <= room {
				spaceRun, spaceAt, found = i, j, true
			}
			w := lipgloss.Width(string(r))
			if width+w > room {
				if found {
					return splitRun(line, spaceRun, spaceAt)
				}
				return cutRuns(line, room)
			}
			width += w
		}
	}
	return line, nil
}

// splitRun breaks line at byte at of run idx.
func splitRun(line []codeRun, idx, at int) (head, tail []codeRun) {
	for i, run := range line {
		switch {
		case i < idx:
			head = append(head, run)
		case i == idx:
			if pre := run.text[:at]; pre != "" {
				head = append(head, codeRun{run.style, pre})
			}
			if post := run.text[at:]; post != "" {
				tail = append(tail, codeRun{run.style, post})
			}
		default:
			tail = append(tail, run)
		}
	}
	return head, tail
}

// cutRuns breaks line at width cells. A first rune wider than width is taken whole, so the
// row still advances.
func cutRuns(line []codeRun, width int) (head, tail []codeRun) {
	left := width
	for i, run := range line {
		if run.text == "" {
			continue
		}
		if w := lipgloss.Width(run.text); w <= left {
			head = append(head, run)
			left -= w
			if left == 0 {
				return head, append([]codeRun(nil), line[i+1:]...)
			}
			continue
		}
		piece := ansi.Truncate(run.text, max(left, 0), "")
		if piece == "" {
			if len(head) > 0 {
				return head, append([]codeRun{{run.style, run.text}}, line[i+1:]...)
			}
			piece = string([]rune(run.text)[:1])
		}
		head = append(head, codeRun{run.style, piece})
		rest := run.text[len(piece):]
		tail = append([]codeRun(nil), line[i+1:]...)
		if rest != "" {
			tail = append([]codeRun{{run.style, rest}}, tail...)
		}
		return head, tail
	}
	return head, nil
}

func renderRuns(line []codeRun) string {
	var b strings.Builder
	for _, run := range line {
		if run.text != "" {
			b.WriteString(run.style.Render(run.text))
		}
	}
	return b.String()
}

// colourCode cuts code into lines of runs coloured as lang, or plain when chroma doesn't know
// it.
func colourCode(code, lang string) [][]codeRun {
	plain := func() [][]codeRun {
		var out [][]codeRun
		for _, l := range strings.Split(code, "\n") {
			out = append(out, []codeRun{{lipgloss.NewStyle(), l}})
		}
		return out
	}
	lexer := lexers.Get(lang)
	if lang == "" || lexer == nil {
		return plain()
	}
	tokens, err := chroma.Coalesce(lexer).Tokenise(nil, code)
	if err != nil {
		return plain()
	}
	var out [][]codeRun
	for _, line := range chroma.SplitTokensIntoLines(tokens.Tokens()) {
		var runs []codeRun
		for _, t := range line {
			e, s := codeStyle.Get(t.Type), lipgloss.NewStyle()
			if e.Colour.IsSet() {
				s = s.Foreground(lipgloss.Color(e.Colour.String()))
			}
			runs = append(runs, codeRun{s.Bold(e.Bold == chroma.Yes).Italic(e.Italic == chroma.Yes), strings.TrimRight(t.Value, "\n")})
		}
		out = append(out, runs)
	}
	blank := func(runs []codeRun) bool {
		return !slices.ContainsFunc(runs, func(r codeRun) bool { return r.text != "" })
	}
	for len(out) > 1 && blank(out[len(out)-1]) && !strings.HasSuffix(code, "\n") {
		out = out[:len(out)-1] // a lexer may end the code with a newline of its own
	}
	return out
}

// expandTabs puts spaces for s's tabs, to the next column of four: a tab has no width a box can
// count.
func expandTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		switch r {
		case '\t':
			b.WriteString(strings.Repeat(" ", 4-col%4))
			col += 4 - col%4
		case '\n':
			b.WriteRune(r)
			col = 0
		default:
			b.WriteRune(r)
			col++
		}
	}
	return b.String()
}

// drawable are the mermaid diagrams mermaid-ascii draws, by their first word. It reads any
// other source as a flowchart, so the rest show as source.
var drawable = []string{"graph", "flowchart", "sequenceDiagram", "erDiagram"}

// diagramLines draws a mermaid diagram, as narrow as it can be when it's wider than w; one it
// can't draw shows as its source, with a note saying so. The bubble cuts a line of the picture
// wider than it.
func diagramLines(src string, w int) []string {
	pic, ok := drawDiagram(src, w)
	if !ok {
		return append([]string{dim.Render("mermaid: shown as source")}, codeLines(src, "", w)...)
	}
	lines := strings.Split(pic, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return trimBlank(lines)
}

// drawDiagram draws src with mermaid-ascii, tightly so it fits a bubble, no wider than w when it
// can. ok is false for a kind it doesn't draw, a source it can't read, or a draw that fails.
// The library writes to stdout and stderr on some errors, which would land on the screen, and
// its path search has no bound, so it runs in a child ("agentroom mermaid <w>") that gets
// mermaidTimeout to answer. The screen keeps only what the child printed.
func drawDiagram(src string, w int) (pic string, ok bool) {
	body, _ := diagram.StripFrontmatter(src)
	first := ""
	for _, l := range strings.Split(body, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "%%") {
			first = l
			break
		}
	}
	if kind := strings.Fields(first); len(kind) == 0 || !slices.Contains(drawable, kind[0]) {
		return "", false
	}
	self, err := os.Executable()
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), mermaidTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "mermaid", strconv.Itoa(w))
	cmd.Stdin = strings.NewReader(src)
	out, err := cmd.Output()
	return string(out), err == nil && strings.TrimSpace(string(out)) != ""
}

// mermaidTimeout is how long a diagram may take to draw before it shows as its source.
var mermaidTimeout = 2 * time.Second

// mermaidCLI is "agentroom mermaid <width>": it draws the mermaid source on stdin to stdout,
// and exits 1 when it can't. Only drawDiagram runs it.
func mermaidCLI(args []string, stdin io.Reader, stdout io.Writer) int {
	w, err := strconv.Atoi(strings.Join(args, ""))
	src, rerr := io.ReadAll(stdin)
	if err != nil || rerr != nil {
		return 1
	}
	pic, ok := renderDiagram(string(src), w)
	if !ok {
		return 1
	}
	_, err = io.WriteString(stdout, pic)
	return map[bool]int{true: 0, false: 1}[err == nil]
}

// renderDiagram calls mermaid-ascii itself, in mermaidCLI's process.
func renderDiagram(src string, w int) (pic string, ok bool) {
	defer func() {
		if recover() != nil {
			pic, ok = "", false
		}
	}()
	cfg := diagram.DefaultConfig()
	cfg.MaxWidth, cfg.BoxBorderPadding, cfg.PaddingBetweenX, cfg.PaddingBetweenY = w, 0, 3, 2
	out, err := render.RenderDiagram(src, cfg)
	return out, err == nil && strings.TrimSpace(out) != ""
}
