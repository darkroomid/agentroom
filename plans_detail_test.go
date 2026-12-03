package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func TestPlansDetailSendsPlanTRDAndTSDAsFilesWithSectionButtons(t *testing.T) {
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

	doc := "# Return IDs\n\n## Goal\nCallers get our row IDs.\n\n## Plan\n1. Add id to both responses.\n"
	trd := "# TRD: #3 Return IDs\n\nFrom the PRD: https://co.atlassian.net/wiki/spaces/LP/pages/269320321\n\n## Compatibility\nAdditive field.\n"
	tsd := "# TSD: #3 Return IDs\n\n## Current state\nhandler.go:12\n\n## Design\n| Field | Type |\n|---|---|\n| id | uuid |\n\n" +
		"```go\n## not a heading\n```\n\n<script>alert(1)</script>\n"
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
		".agentroom/backlog/features/2-a.md":       "# Approved one\n\n## Goal\nQueued.\n",
		".agentroom/backlog/features/3-ids.md":     doc,
		".agentroom/backlog/features/3-ids.trd.md": trd,
		".agentroom/backlog/features/3-ids.tsd.md": tsd,
		".agentroom/backlog/features/4-huge.md":    "# Huge\n\n## Plan\n" + strings.Repeat("A line of a very long plan.\n", 600),
		".agentroom/plans-announced":               "3\n4\n",
	})

	// Waiting: three files and no chat text. The plan's caption names the PRD the TRD cites; each
	// file has its sections as buttons; Approve and Change are on the last.
	for _, text := range []string{"/plans detail 3", "/plans detail #3", "/plans detail 3 #proj", "/plans  detail  3  proj"} {
		before := len(h.tg.docs)
		if got := say(text); len(got) != 0 || len(h.tg.docs) != before+3 {
			t.Fatalf("%s: sent %q and %d files, want three files", text, got, len(h.tg.docs)-before)
		}
		plan, trdMsg, tsdMsg := h.tg.docs[before], h.tg.docs[before+1], h.tg.docs[before+2]
		if plan.name != "3-ids.html" || trdMsg.name != "3-ids.trd.html" || tsdMsg.name != "3-ids.tsd.html" || plan.replyTo != 1 {
			t.Errorf("%s: files %q %q %q, the plan replying to %d", text, plan.name, trdMsg.name, tsdMsg.name, plan.replyTo)
		}
		wantCaption := "[proj] 📄 <b>#3 Return IDs</b> · waiting for approval\n.agentroom/backlog/features/3-ids.md\n" +
			`PRD: <a href="https://co.atlassian.net/wiki/spaces/LP/pages/269320321/Borrower+onboarding">Borrower onboarding</a>` +
			"\n\nOpen a file for the whole doc, or tap a section to read it here."
		if plan.caption != wantCaption {
			t.Errorf("%s: plan caption\n%q\nwant\n%q", text, plan.caption, wantCaption)
		}
		if want := "[proj] 📐 <b>#3 TSD</b> · Return IDs\n.agentroom/backlog/features/3-ids.tsd.md"; tsdMsg.caption != want {
			t.Errorf("%s: TSD caption %q, want %q", text, tsdMsg.caption, want)
		}
		for msg, wants := range map[*fakeDoc][]string{
			&plan:   {`"text":"Goal","callback_data":"doc:proj:3.plan.0"`, `"text":"Plan","callback_data":"doc:proj:3.plan.1"`},
			&trdMsg: {`"text":"Compatibility","callback_data":"doc:proj:3.trd.0"`},
			&tsdMsg: {`"text":"Current state","callback_data":"doc:proj:3.tsd.0"`, `"text":"Design","callback_data":"doc:proj:3.tsd.1"`, `"callback_data":"plan-ok:proj:3"`},
		} {
			for _, want := range wants {
				if !strings.Contains(msg.markup, want) {
					t.Errorf("%s: %s's buttons lack %s: %s", text, msg.name, want, msg.markup)
				}
			}
		}
		if strings.Contains(plan.markup+trdMsg.markup, "plan-ok") {
			t.Errorf("%s: Approve on a file before the last", text)
		}
	}

	// Each file is its doc as a readable page: real tables, code kept, raw HTML left out.
	page := lastDoc().content
	for _, want := range []string{"<!DOCTYPE html>", "<title>#3 TSD · Return IDs</title>", "<h2>Design</h2>",
		"<table>", "<td>uuid</td>", "## not a heading", "proj · #3 Return IDs · TSD · waiting for approval"} {
		if !strings.Contains(page, want) {
			t.Errorf("the TSD's HTML file lacks %q", want)
		}
	}
	if strings.Contains(page, "<script>") {
		t.Error("the HTML file carries the doc's raw <script>")
	}

	// Approved and done: no spec yet, so just the plan, without Approve. A done item's doc is read from docs/.
	for id, wantName := range map[string]string{"2": "2-a.html", "1": "1-built.html"} {
		before := len(h.tg.docs)
		say("/plans detail " + id)
		d := lastDoc()
		if len(h.tg.docs) != before+1 || d.name != wantName || strings.Contains(d.markup, "plan-ok") || !strings.Contains(d.markup, `"doc:proj:`+id+`.plan.0"`) {
			t.Errorf("plan %s: %d files, the last %q, buttons %s", id, len(h.tg.docs)-before, d.name, d.markup)
		}
	}

	// Tapping a section posts just it, formatted, as a reply to its file.
	before := len(h.tg.messages())
	tap("doc:proj:3.tsd.1", 5003)
	got := h.tg.messages()[before:]
	if len(got) != 1 || !strings.HasPrefix(got[0], "[proj] 📐 #3 TSD · <b>Design</b>\n\n<pre>Field │ Type") ||
		h.tg.replyTo[len(h.tg.replyTo)-1] != 5003 {
		t.Errorf("TSD tap sent %q", got)
	}

	// A long section stops after 3 messages and points at the file.
	before = len(h.tg.messages())
	tap("doc:proj:4.plan.0", 5002)
	got = h.tg.messages()[before:]
	if len(got) != 3 || !strings.HasSuffix(got[2], "… the rest is in the doc's file above.") {
		t.Errorf("long section sent %d messages, ending %q", len(got), got[len(got)-1][max(0, len(got[len(got)-1])-60):])
	}

	// A section that's gone, a doc that isn't there, or a button from before docs were split
	// tells only the tapper.
	for _, data := range []string{"doc:proj:3.tsd.9", "doc:proj:2.trd.0", "doc:proj:3.3", "doc:proj:3.prd.0"} {
		before = len(h.tg.messages())
		tap(data, 5001)
		if n := len(h.tg.messages()); n != before || !strings.HasPrefix(h.tg.answers[len(h.tg.answers)-1], "That section is gone. /plans detail ") {
			t.Errorf("%s posted %d messages, answered %q", data, n-before, h.tg.answers[len(h.tg.answers)-1])
		}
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
	got := docSections("# T\nintro\n## A\none\n```\n## inside code\n```\n## Open questions\ntwo\n")
	if len(got) != 2 || got[0].Title != "A" || !strings.Contains(got[0].Body, "## inside code") || got[1].Title != "Open questions" {
		t.Errorf("sections %+v", got)
	}
	if sectionLabel("Acceptance criteria for the whole thing") != "Acceptance criteria f…" {
		t.Errorf("label %q", sectionLabel("Acceptance criteria for the whole thing"))
	}
}
