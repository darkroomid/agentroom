package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// adfNode is one node of an Atlassian Document Format tree, the JSON Confluence returns
// for body-format=atlas_doc_format.
type adfNode struct {
	Type    string         `json:"type"`
	Text    string         `json:"text"`
	Attrs   map[string]any `json:"attrs"`
	Content []adfNode      `json:"content"`
	Marks   []adfMark      `json:"marks"`
}

type adfMark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs"`
}

// adfToMarkdown converts an ADF document to Markdown.
func adfToMarkdown(raw string) (string, error) {
	var doc adfNode
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return "", fmt.Errorf("page body isn't ADF: %v", err)
	}
	return strings.TrimSpace(blocks(doc.Content)) + "\n", nil
}

// blocks renders block nodes separated by blank lines.
func blocks(nodes []adfNode) string {
	var parts []string
	for _, n := range nodes {
		if s := block(n); strings.TrimSpace(s) != "" {
			parts = append(parts, strings.TrimRight(s, "\n"))
		}
	}
	return strings.Join(parts, "\n\n")
}

func block(n adfNode) string {
	switch n.Type {
	case "paragraph":
		return inline(n.Content)
	case "heading":
		level := int(attrNum(n, "level"))
		level = min(max(level, 1), 6)
		return strings.Repeat("#", level) + " " + inline(n.Content)
	case "bulletList", "orderedList", "taskList", "decisionList":
		return list(n)
	case "codeBlock":
		return "```" + attrStr(n, "language") + "\n" + plain(n.Content) + "\n```"
	case "blockquote":
		return prefixLines(blocks(n.Content), "> ")
	case "panel":
		label := strings.ToUpper(attrStr(n, "panelType"))
		if label == "" {
			label = "NOTE"
		}
		return prefixLines("**"+label+":** "+blocks(n.Content), "> ")
	case "rule":
		return "---"
	case "expand", "nestedExpand":
		return "**" + attrStr(n, "title") + "**\n\n" + blocks(n.Content)
	case "table":
		return table(n)
	case "mediaSingle", "mediaGroup":
		return blocks(n.Content)
	case "media":
		name := attrStr(n, "alt")
		if name == "" {
			name = attrStr(n, "id")
		}
		return "[attachment: " + name + "]"
	case "extension", "bodiedExtension", "multiBodiedExtension", "extensionFrame", "syncBlock", "bodiedSyncBlock":
		if len(n.Content) > 0 {
			return blocks(n.Content)
		}
		return "[Confluence macro: " + attrStr(n, "extensionKey") + "]"
	}
	if len(n.Content) > 0 { // an unknown block still shows its text
		if isInline(n.Content[0]) {
			return inline(n.Content)
		}
		return blocks(n.Content)
	}
	return inline([]adfNode{n})
}

func list(n adfNode) string {
	next := int(attrNum(n, "order"))
	if next == 0 {
		next = 1
	}
	var lines []string
	for _, item := range n.Content {
		var marker string
		switch {
		case n.Type == "orderedList":
			marker = strconv.Itoa(next) + ". "
			next++
		case item.Type == "taskItem" && attrStr(item, "state") == "DONE":
			marker = "- [x] "
		case item.Type == "taskItem":
			marker = "- [ ] "
		default:
			marker = "- "
		}
		var body string
		if len(item.Content) > 0 && isInline(item.Content[0]) { // task and decision items hold text directly
			body = inline(item.Content)
		} else {
			body = blocks(item.Content)
		}
		indent := strings.Repeat(" ", len(marker))
		lines = append(lines, marker+strings.TrimPrefix(prefixLines(body, indent), indent))
	}
	return strings.Join(lines, "\n")
}

func table(n adfNode) string {
	var rows [][]string
	for _, row := range n.Content {
		var cells []string
		for _, cell := range row.Content {
			text := strings.ReplaceAll(blocks(cell.Content), "\n\n", " ")
			text = strings.ReplaceAll(strings.ReplaceAll(text, "\n", " "), "|", `\|`)
			cells = append(cells, strings.TrimSpace(text))
		}
		rows = append(rows, cells)
	}
	if len(rows) == 0 {
		return ""
	}
	width := 0
	for _, r := range rows {
		width = max(width, len(r))
	}
	line := func(cells []string) string {
		for len(cells) < width {
			cells = append(cells, "")
		}
		return "| " + strings.Join(cells, " | ") + " |"
	}
	out := []string{line(rows[0]), line(slices.Repeat([]string{"---"}, width))}
	for _, r := range rows[1:] {
		out = append(out, line(r))
	}
	return strings.Join(out, "\n")
}

func isInline(n adfNode) bool {
	switch n.Type {
	case "text", "hardBreak", "mention", "emoji", "date", "status", "inlineCard", "mediaInline", "placeholder", "inlineExtension":
		return true
	}
	return false
}

func inline(nodes []adfNode) string {
	var b strings.Builder
	for _, n := range nodes {
		switch n.Type {
		case "text":
			b.WriteString(marked(n.Text, n.Marks))
		case "hardBreak":
			b.WriteString("  \n")
		case "mention":
			name := attrStr(n, "text")
			if !strings.HasPrefix(name, "@") {
				name = "@" + name
			}
			b.WriteString(name)
		case "emoji":
			if t := attrStr(n, "text"); t != "" {
				b.WriteString(t)
			} else {
				b.WriteString(attrStr(n, "shortName"))
			}
		case "date":
			ms, _ := strconv.ParseInt(attrStr(n, "timestamp"), 10, 64)
			b.WriteString(time.UnixMilli(ms).UTC().Format("2006-01-02"))
		case "status":
			b.WriteString("`" + strings.ToUpper(attrStr(n, "text")) + "`")
		case "inlineCard":
			b.WriteString("<" + attrStr(n, "url") + ">")
		case "mediaInline":
			b.WriteString("[attachment: " + attrStr(n, "id") + "]")
		case "inlineExtension":
			b.WriteString("[Confluence macro: " + attrStr(n, "extensionKey") + "]")
		default:
			b.WriteString(inline(n.Content))
		}
	}
	return b.String()
}

// marked wraps text in the Markdown for its marks. Marks with no Markdown form (underline,
// colour, sub/superscript) leave the text as it is.
func marked(text string, marks []adfMark) string {
	if text == "" {
		return ""
	}
	href := ""
	for _, m := range marks {
		if m.Type == "code" {
			text = "`" + text + "`"
		}
	}
	for _, m := range marks {
		switch m.Type {
		case "strong":
			text = "**" + text + "**"
		case "em":
			text = "*" + text + "*"
		case "strike":
			text = "~~" + text + "~~"
		case "link":
			href, _ = m.Attrs["href"].(string)
		}
	}
	if href != "" {
		text = "[" + text + "](" + href + ")"
	}
	return text
}

// plain is the text of nodes without marks, for code blocks.
func plain(nodes []adfNode) string {
	var b strings.Builder
	for _, n := range nodes {
		if n.Type == "hardBreak" {
			b.WriteString("\n")
		}
		b.WriteString(n.Text)
	}
	return b.String()
}

func prefixLines(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(prefix+l, " ")
	}
	return strings.Join(lines, "\n")
}

func attrStr(n adfNode, key string) string {
	switch v := n.Attrs[key].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func attrNum(n adfNode, key string) float64 {
	switch v := n.Attrs[key].(type) {
	case float64:
		return v
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}
