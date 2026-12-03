package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestPlansDetailSendsTheDocAsAFileWithSectionButtons(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	dir, _ := h.room.cfg.ProjectDir(h.project)
	ctx := context.Background()
	say := func(text string) []string {
		before := len(h.tg.messages())
		h.room.onMessage(ctx, &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		return h.tg.messages()[before:]
	}
	tap := func(data string, msg int) {
		h.room.onButton(ctx, h.room.bots["product"], &models.CallbackQuery{ID: "cb", From: models.User{ID: 7, Username: "me"},
			Data: data, Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: msg, Chat: models.Chat{ID: 1}}}})
	}
	lastDoc := func() fakeDoc { return h.tg.docs[len(h.tg.docs)-1] }

	doc := "# Return IDs\n\nFrom the PRD: https://co.atlassian.net/wiki/spaces/LP/pages/269320321\n\n" +
		"## Goal\nCallers get our row IDs.\n\n## Plan\n1. Add id to both responses.\n\n" +
		"## Technical requirements\n- **Compatibility:** additive field.\n\n" +
		"## Technical specification\n| Field | Type |\n|---|---|\n| id | uuid |\n\n```go\n## not a heading\n```\n\n<script>alert(1)</script>\n"
	writeFiles(t, filepath.Dir(dir), map[string]string{
		".prds/269320321-borrower-onboarding.md": "---\nconfluence_id: 269320321\ntitle: \"Borrower onboarding\"\n" +
			"url: https://co.atlassian.net/wiki/spaces/LP/pages/269320321/Borrower+onboarding\nversion: 3\nsynced: x\n---\n\n# Borrower onboarding\n",
	})
	writeFiles(t, dir, map[string]string{
		"docs/todos.md":            "# Todos\n\n## Features\n1. [x] [Built one](features/1-built.md) #feature\n",
		"docs/features/1-built.md": "# Built one\n\n## Goal\nShipped.\n",
		".agentroom/backlog/todos.md": "# Todos\n\n## Features\n" +
			"2. [ ] [Approved one](features/2-a.md) #feature\n" +
			"3. [ ] [Return IDs](features/3-ids.md) #feature #awaiting-approval\n" +
			"4. [ ] [Huge](features/4-huge.md) #feature #awaiting-approval\n" +
			"5. [ ] No doc linked #feature\n" +
			"6. [ ] [Lost doc](features/6-lost.md) #feature\n",
		".agentroom/backlog/features/2-a.md":    "# Approved one\n\n## Goal\nQueued.\n",
		".agentroom/backlog/features/3-ids.md":  doc,
		".agentroom/backlog/features/4-huge.md": "# Huge\n\n## Technical specification\n" + strings.Repeat("A line of a very long tech spec.\n", 600),
		".agentroom/plans-announced":            "3\n4\n",
	})

	// Waiting: one file, no chat text; the caption names the PRD; sections and Approve as buttons.
	for _, text := range []string{"/plans detail 3", "/plans detail #3", "/plans detail 3 #proj", "/plans  detail  3  proj"} {
		before := len(h.tg.docs)
		if got := say(text); len(got) != 0 || len(h.tg.docs) != before+1 {
			t.Fatalf("%s: sent %q and %d files, want one file", text, got, len(h.tg.docs)-before)
		}
		d := lastDoc()
		if d.name != "3-ids.html" || d.replyTo != 1 {
			t.Errorf("%s: file %q replying to %d", text, d.name, d.replyTo)
		}
		wantCaption := "[proj] 📄 <b>#3 Return IDs</b> · waiting for approval\n.agentroom/backlog/features/3-ids.md\n" +
			`PRD: <a href="https://co.atlassian.net/wiki/spaces/LP/pages/269320321/Borrower+onboarding">Borrower onboarding</a>` +
			"\n\nOpen the file for the whole doc, or tap a section to read it here."
		if d.caption != wantCaption {
			t.Errorf("%s: caption\n%q\nwant\n%q", text, d.caption, wantCaption)
		}
		for _, want := range []string{`"text":"Goal","callback_data":"doc:proj:3.0"`, `"text":"Plan","callback_data":"doc:proj:3.1"`,
			`"text":"TRD","callback_data":"doc:proj:3.2"`, `"text":"TSD","callback_data":"doc:proj:3.3"`, `"callback_data":"plan-ok:proj:3"`} {
			if !strings.Contains(d.markup, want) {
				t.Errorf("%s: buttons lack %s: %s", text, want, d.markup)
			}
		}
	}

	// The file is the whole doc as a readable page: real tables, code kept, raw HTML left out.
	page := lastDoc().content
	for _, want := range []string{"<!DOCTYPE html>", "<title>#3 Return IDs</title>", "<h2>Technical specification</h2>",
		"<table>", "<td>uuid</td>", "## not a heading", "proj · #3 Return IDs · waiting for approval"} {
		if !strings.Contains(page, want) {
			t.Errorf("the HTML file lacks %q", want)
		}
	}
	if strings.Contains(page, "<script>") {
		t.Error("the HTML file carries the doc's raw <script>")
	}

	// Approved and done: the file and section buttons, no Approve. A done item's doc is read from docs/.
	for id, wantName := range map[string]string{"2": "2-a.html", "1": "1-built.html"} {
		say("/plans detail " + id)
		d := lastDoc()
		if d.name != wantName || strings.Contains(d.markup, "plan-ok") || !strings.Contains(d.markup, `"doc:proj:`+id+`.0"`) {
			t.Errorf("plan %s: file %q, buttons %s", id, d.name, d.markup)
		}
	}

	// Tapping a section posts just it, formatted, as a reply to the file.
	before := len(h.tg.messages())
	tap("doc:proj:3.3", 5001)
	got := h.tg.messages()[before:]
	if len(got) != 1 || !strings.HasPrefix(got[0], "[proj] 📄 #3 · <b>Technical specification</b>\n\n<pre>Field │ Type") ||
		h.tg.replyTo[len(h.tg.replyTo)-1] != 5001 {
		t.Errorf("TSD tap sent %q", got)
	}

	// A long section stops after 3 messages and points at the file.
	before = len(h.tg.messages())
	tap("doc:proj:4.0", 5002)
	got = h.tg.messages()[before:]
	if len(got) != 3 || !strings.HasSuffix(got[2], "… the rest is in the doc's file above.") {
		t.Errorf("long section sent %d messages, ending %q", len(got), got[len(got)-1][max(0, len(got[len(got)-1])-60):])
	}

	// A section that's gone tells only the tapper.
	before = len(h.tg.messages())
	tap("doc:proj:3.9", 5001)
	if n := len(h.tg.messages()); n != before || h.tg.answers[len(h.tg.answers)-1] != "That section is gone. /plans detail 3 shows the doc as it is now." {
		t.Errorf("a stale tap posted %d messages, answered %q", n-before, h.tg.answers[len(h.tg.answers)-1])
	}

	for text, want := range map[string]string{
		"/plans detail":        "Usage: /plans detail <id> [#project], e.g. /plans detail 3",
		"/plans detail please": "Usage: /plans detail <id> [#project], e.g. /plans detail 3",
		"/plans detail 9":      "📋 No item #9 in proj's backlog. /todos lists it.",
		"/plans detail 5":      "Item #5 has no feature doc (its line has no link to a .md file).",
		"/plans detail 6":      "Item #6's feature doc .agentroom/backlog/features/6-lost.md is missing.",
	} {
		if got := say(text); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, ".agentroom", "plans-announced")); string(raw) != "3\n4\n" {
		t.Errorf("/plans detail changed plans-announced: %q", raw)
	}
	if h.prompts() != "" {
		t.Errorf("/plans detail called Claude:\n%s", h.prompts())
	}
}

func TestDocSectionsSplitAtHeadingsOutsideCode(t *testing.T) {
	got := docSections("# T\nintro\n## A\none\n```\n## inside code\n```\n## Technical requirements\ntwo\n")
	if len(got) != 2 || got[0].Title != "A" || !strings.Contains(got[0].Body, "## inside code") || got[1].Title != "Technical requirements" {
		t.Errorf("sections %+v", got)
	}
	if sectionLabel(got[1].Title) != "TRD" || sectionLabel("Acceptance criteria for the whole thing") != "Acceptance criteria f…" {
		t.Errorf("labels %q %q", sectionLabel(got[1].Title), sectionLabel("Acceptance criteria for the whole thing"))
	}
}
