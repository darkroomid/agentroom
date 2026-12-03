package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestMarkdownBecomesTelegramHTML(t *testing.T) {
	for _, c := range []struct{ md, want string }{
		{"plain words", "plain words"},
		{"**bold**, *italic*, _also italic_, ~~gone~~", "<b>bold</b>, <i>italic</i>, <i>also italic</i>, <s>gone</s>"},
		{"run `go test ./...` now", "run <code>go test ./...</code> now"},
		{"user_certificate_id and a*b*c stay", "user_certificate_id and a<i>b</i>c stay"},
		{"5 < 6 & 7 > 3", "5 &lt; 6 &amp; 7 &gt; 3"},
		{"`<T> & co`", "<code>&lt;T&gt; &amp; co</code>"},
		{"# Title\n\nbody", "<b>Title</b>\n\nbody"},
		{"line one\nline two", "line one\nline two"},
		{"- a\n- b\n  - nested\n- c", "• a\n• b\n  • nested\n• c"},
		{"3. three\n4. four", "3. three\n4. four"},
		{"- [x] done\n- [ ] todo", "• ☑ done\n• ☐ todo"},
		{"```go\nif a < b {}\n```", `<pre><code class="language-go">if a &lt; b {}</code></pre>`},
		{"```\nplain\n```", "<pre>plain</pre>"},
		{"> quoted\n> more", "<blockquote>quoted\nmore</blockquote>"},
		{"[docs](https://example.com/a?b=1&c=\"2\")", `<a href="https://example.com/a?b=1&amp;c=&quot;2&quot;">docs</a>`},
		{"[the doc](docs/features/3-ids.md)", "the doc (docs/features/3-ids.md)"},
		{"see <https://example.com>", `see <a href="https://example.com">https://example.com</a>`},
		{"a <b>raw</b> tag", "a &lt;b&gt;raw&lt;/b&gt; tag"},
		{"---\n\nafter", "──────────\n\nafter"},
		{"| Check | Result |\n|---|---|\n| go vet | ✓ |\n| `go test` | ✗ |",
			"<pre>Check   │ Result\n────────┼───────\ngo vet  │ ✓\ngo test │ ✗</pre>"},
		{"[proj] tag-like brackets", "[proj] tag-like brackets"},
	} {
		got := toTelegramHTML(c.md)
		if got != c.want {
			t.Errorf("%q:\n got %q\nwant %q", c.md, got, c.want)
		}
		if err := checkTelegramHTML(got); err != "" {
			t.Errorf("%q renders invalid Telegram HTML (%s): %q", c.md, err, got)
		}
	}
}

var (
	htmlTag    = regexp.MustCompile(`<(/?)([a-z]+)([^>]*)>`)
	htmlEntity = regexp.MustCompile(`&(amp|lt|gt|quot);`)
	allowedTag = map[string]bool{"b": true, "i": true, "s": true, "code": true, "pre": true, "a": true, "blockquote": true}
)

// checkTelegramHTML says what Telegram would refuse in s: a tag it doesn't know, a tag that
// isn't closed in order, or a bare < > & outside tags. "" means it parses.
func checkTelegramHTML(s string) string {
	var open []string
	rest := s
	for _, m := range htmlTag.FindAllStringSubmatchIndex(s, -1) {
		closing, name := s[m[2]:m[3]] == "/", s[m[4]:m[5]]
		if !allowedTag[name] {
			return "unknown tag " + name
		}
		if closing {
			if len(open) == 0 || open[len(open)-1] != name {
				return "unexpected </" + name + ">"
			}
			open = open[:len(open)-1]
		} else {
			open = append(open, name)
		}
	}
	if len(open) > 0 {
		return "unclosed <" + open[len(open)-1] + ">"
	}
	rest = htmlEntity.ReplaceAllString(htmlTag.ReplaceAllString(rest, ""), "")
	if strings.ContainsAny(rest, "<>&") {
		return "bare < > or &"
	}
	return ""
}

// AGENTROOM_STATE=~/development/.agentroom/state.json go test -run RealMessages renders every
// agent message the group has seen and checks Telegram would accept each.
func TestRealMessagesRenderAsValidTelegramHTML(t *testing.T) {
	path := os.Getenv("AGENTROOM_STATE")
	if path == "" {
		t.Skip("set AGENTROOM_STATE to a state.json to check its messages")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s struct{ Log []Entry }
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range s.Log {
		if strings.HasPrefix(e.Author, "@") {
			continue
		}
		n++
		for _, p := range (outgoing{tag: "[" + e.Project + "] ", text: e.Text, markdown: true}).pieces() {
			if bad := checkTelegramHTML(p.text); bad != "" {
				t.Errorf("%s at %s: %s\n%s", e.Author, e.At.Format("01-02 15:04"), bad, p.text)
			}
			if visible := len([]rune(plainText(p.text))); visible > 4096 {
				t.Errorf("%s at %s: %d characters, over Telegram's limit", e.Author, e.At.Format("01-02 15:04"), visible)
			}
		}
	}
	t.Logf("%d agent messages render as valid Telegram HTML", n)

	// The feature docs /plans detail posts, every project's.
	root := strings.TrimSuffix(path, "/.agentroom/state.json")
	docs, _ := filepathGlob(root+"/*/docs/features/*.md", root+"/*/.agentroom/backlog/features/*.md")
	for _, d := range docs {
		raw, _ := os.ReadFile(d)
		for i, p := range splitMarkdown(string(raw), detailPiece) {
			if bad := checkTelegramHTML(toTelegramHTML(p)); bad != "" {
				t.Errorf("%s piece %d: %s", d, i, bad)
			}
		}
	}
	t.Logf("%d feature docs render as valid Telegram HTML", len(docs))
}

func filepathGlob(patterns ...string) ([]string, error) {
	var all []string
	for _, p := range patterns {
		m, err := filepath.Glob(p)
		if err != nil {
			return nil, err
		}
		all = append(all, m...)
	}
	return all, nil
}

func TestTheHTMLCheckCatchesWhatTelegramRefuses(t *testing.T) {
	for _, bad := range []string{"<b>open", "<b><i>x</b></i>", "<p>x</p>", "a < b", "a & b", "</b>"} {
		if checkTelegramHTML(bad) == "" {
			t.Errorf("%q passed the check", bad)
		}
	}
}

func TestSplitMarkdownKeepsCodeFencesWhole(t *testing.T) {
	code := "```go\n" + strings.Repeat("x := 1 // a line of code\n", 40) + "```\nafter"
	pieces := splitMarkdown("intro\n\n"+code, 400)
	if len(pieces) < 3 {
		t.Fatalf("got %d pieces, want the block split across several", len(pieces))
	}
	for i, p := range pieces {
		if n := strings.Count(p, "```"); n%2 != 0 {
			t.Errorf("piece %d has an unclosed fence:\n%s", i, p)
		}
		if bad := checkTelegramHTML(toTelegramHTML(p)); bad != "" {
			t.Errorf("piece %d renders invalid HTML: %s", i, bad)
		}
	}
	if !strings.HasPrefix(pieces[1], "```go\n") {
		t.Errorf("the second piece doesn't reopen the go fence: %q", pieces[1][:20])
	}
}

func TestAgentPostsGoOutAsHTMLAndSystemRepliesAsPlainText(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.room.Post(ctx, "product", "proj", "**PASS** · run `go test`", nil, 0)
	h.room.say(ctx, "Usage: /plans <id>", 0)
	want := []string{"[proj] <b>PASS</b> · run <code>go test</code>", "Usage: /plans <id>"}
	if got := h.tg.messages(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("sent %q, want %q", got, want)
	}
	if got := h.tg.parseModes; len(got) != 2 || got[0] != "HTML" || got[1] != "" {
		t.Errorf("parse modes %q, want HTML for the post and none for the system reply", got)
	}

	// Telegram refusing the HTML still delivers the post, as the Markdown it was written in.
	h.tg.rejectHTML = true
	if _, err := h.room.Post(ctx, "product", "proj", "**PASS** · run `go test`", nil, 0); err != nil {
		t.Fatal(err)
	}
	if got := h.tg.messages(); len(got) != 3 || got[2] != "[proj] **PASS** · run `go test`" || h.tg.parseModes[2] != "" {
		t.Errorf("after an HTML refusal sent %q in mode %q, want the plain Markdown", got[2:], h.tg.parseModes[2:])
	}
}
