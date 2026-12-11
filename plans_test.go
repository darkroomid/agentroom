package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

// seed is an item as a test files it, in number order: Product's plan, and the engineer's
// TRD and TSD when given.
type seed struct {
	title, kind    string
	projects       []string
	approved       bool
	done           []string // projects whose build landed
	plan, trd, tsd string
	legacy         string
}

func seedItems(t *testing.T, ws string, seeds ...seed) []Item {
	t.Helper()
	b := workspaceBacklog(ws)
	var items []Item
	for _, s := range seeds {
		projects := s.projects
		if projects == nil {
			projects = []string{"proj"}
		}
		it, err := b.New(s.title, s.kind, "", projects)
		if err != nil {
			t.Fatal(err)
		}
		it, _ = b.Update(it.ID, func(it *Item) error {
			it.Approved = s.approved || len(s.done) > 0
			for i := range it.Projects {
				for _, d := range s.done {
					if it.Projects[i].Name == d {
						it.Projects[i].Done = true
					}
				}
			}
			if s.legacy != "" {
				it.Legacy = []string{s.legacy}
			}
			return nil
		})
		for name, body := range map[string]string{planDoc: s.plan, trdDoc: s.trd, tsdDoc: s.tsd} {
			if body != "" {
				os.WriteFile(it.Doc(name), []byte(body), 0o644)
			}
		}
		items = append(items, it)
	}
	return items
}

func TestPlansCommandShowsOnePlanByNumber(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	ws := h.room.cfg.WorkspaceRoot
	os.Mkdir(filepath.Join(ws, "other"), 0o755)
	ctx := context.Background()
	sent := func() int { return len(h.tg.messages()) }
	say := func(text string) (string, string) {
		h.ui.onMessage(ctx, &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		msgs := h.tg.messages()
		return msgs[len(msgs)-1], h.tg.markups[len(h.tg.markups)-1]
	}
	buttons := func(markup, id string) bool {
		return strings.Contains(markup, `"callback_data":"plan-ok:proj:`+id+`"`) &&
			strings.Contains(markup, `"callback_data":"plan-no:proj:`+id+`"`)
	}

	// 1 is built, 2 approved, 3 and 4 wait; 4 is built in two projects. 3 was announced long ago.
	seedItems(t, ws,
		seed{title: "Built one", kind: "feature", done: []string{"proj"}, plan: "# Built one\n\n## Plan\n1. Build it.\n"},
		seed{title: "Approved one", kind: "feature", approved: true, plan: "# Approved one\n\n## Plan\n1. Do a.\n"},
		seed{title: "Return IDs", kind: "feature", plan: "# Return IDs\n\n## Plan\n1. Add id to both responses.\n", legacy: "proj#13"},
		seed{title: "Other plan", kind: "feature", projects: []string{"proj", "other"}},
	)
	os.WriteFile(h.room.announcedPath(), []byte("3\n4\n"), 0o644)

	if got, _ := say("/plans please"); got != "Usage: /plans <id>, e.g. /plans 3. Whole doc: /plans detail <id>" {
		t.Errorf("/plans please: %q", got)
	}
	// Without an item: the plans waiting for approval, each with its Plan and Docs buttons.
	for text, want := range map[string]string{
		"/plans":       "🗂 Waiting for approval in the workspace:\n#3 Return IDs · proj\n#4 Other plan · proj, other\n\nTap Plan for its steps and Approve, Docs for the plan, TRD and TSD.",
		"/plans proj":  "🗂 Waiting for approval in proj:\n#3 Return IDs\n#4 Other plan\n\nTap Plan for its steps and Approve, Docs for the plan, TRD and TSD.",
		"/plans other": "🗂 Waiting for approval in other:\n#4 Other plan\n\nTap Plan for its steps and Approve, Docs for the plan, TRD and TSD.",
	} {
		got, markup := say(text)
		if got != want {
			t.Errorf("%s:\n%q\nwant\n%q", text, got, want)
		}
		if !strings.Contains(markup, `"callback_data":"run:proj:plan.4"`) {
			t.Errorf("%s: buttons lack #4's Plan: %s", text, markup)
		}
	}

	// A plan waiting for approval comes with its buttons, and only that one card is posted. Its
	// number is the workspace's; a project after it changes nothing, and the old number works.
	waiting := "[proj] 📋 Plan for #3 Return IDs (.backlog/items/0003-return-ids/plan.md)\n\n1. Add id to both responses.\n\nApprove to let Noodle build it."
	for _, text := range []string{"/plans 3", "/plans #3", "/plans 3 proj", "/plans 3 #other", "/plans@pm_bot 3", "/plans proj#13"} {
		before := sent()
		got, markup := say(text)
		if got != waiting {
			t.Errorf("%s:\n%s\nwant\n%s", text, got, waiting)
		}
		if n := sent() - before; n != 1 {
			t.Errorf("%s posted %d messages, want only plan 3's card", text, n)
		}
		if !buttons(markup, "3") {
			t.Errorf("%s: card has no Approve/Change buttons: %s", text, markup)
		}
	}
	if got, _ := say("/plans 4"); !strings.Contains(got, "\nBuilt in: proj, other") {
		t.Errorf("a two-project plan:\n%s", got)
	}

	// Approved and built plans are shown as they stand: Docs, and Cancel until it's built.
	for id, want := range map[string]string{
		"2": "[proj] 📋 Plan for #2 Approved one (.backlog/items/0002-approved-one/plan.md)\n\n1. Do a.\n\n✅ Approved: Noodle builds it on its next cycle.",
		"1": "[proj] 📋 Plan for #1 Built one (.backlog/items/0001-built-one/plan.md)\n\n1. Build it.\n\n✔️ Done: built and committed.",
	} {
		got, markup := say("/plans " + id)
		if got != want {
			t.Errorf("plan %s:\n%s\nwant\n%s", id, got, want)
		}
		buttons := `{"text":"📄 Docs","callback_data":"run:proj:detail.` + id + `"}`
		if id == "2" {
			buttons += `,{"text":"🚫 Cancel","callback_data":"run:proj:cancel.2"}`
		}
		if markup != `{"inline_keyboard":[[`+buttons+`]]}` {
			t.Errorf("plan %s has buttons: %s", id, markup)
		}
	}
	if raw, _ := os.ReadFile(h.room.announcedPath()); string(raw) != "3\n4\n" {
		t.Errorf("showing approved or done plans changed the announced list: %q", raw)
	}
	for _, ref := range []string{"9", "other#3"} {
		if got, _ := say("/plans " + ref); got != "📋 No item "+ref+" in the backlog. /todos lists it." {
			t.Errorf("missing item %s: %q", ref, got)
		}
	}

	// Once approved, plan 3 is still shown, now without buttons, and the approval is in item.yaml.
	h.ui.onButton(ctx, h.ui.bots["product"], &models.CallbackQuery{ID: "cb", From: models.User{ID: 7, Username: "me"}, Data: "plan-ok:proj:3"})
	got, markup := say("/plans 3")
	if !strings.HasSuffix(got, "\n\n✅ Approved: Noodle builds it on its next cycle.") || strings.Contains(markup, "plan-ok") {
		t.Errorf("after approving:\n%s\nmarkup %q", got, markup)
	}
	if it, _ := h.room.backlog().Find("3"); !it.Approved {
		t.Error("item 3 isn't approved in item.yaml")
	}
	if h.prompts() != "" {
		t.Errorf("/plans called Claude:\n%s", h.prompts())
	}
}

func TestAPlanWithNoStepsCannotBeApproved(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	seedItems(t, h.room.cfg.WorkspaceRoot,
		seed{title: "From Jira", kind: "feature", plan: "# From Jira\n\nFrom Jira: [GJ-1](http://example)\n"},
	)
	h.room.announcePlans(context.Background())
	if raw, _ := os.ReadFile(h.room.announcedPath()); strings.TrimSpace(string(raw)) != "" {
		t.Errorf("an empty plan was announced: %q", raw)
	}
	h.ui.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
		From: &models.User{ID: 7, Username: "me"}, Text: "/plans 1"})
	msgs := h.tg.messages()
	got, markup := msgs[len(msgs)-1], h.tg.markups[len(h.tg.markups)-1]
	if !strings.Contains(got, "No &quot;## Plan&quot; section in this doc, so it cannot be approved yet.") || strings.Contains(got, "Approve to let Noodle") || strings.Contains(markup, "plan-ok") {
		t.Errorf("empty plan card:\n%s\n%s", got, markup)
	}
	if raw, _ := os.ReadFile(h.room.announcedPath()); strings.TrimSpace(string(raw)) != "" {
		t.Errorf("opening the empty plan recorded it as announced: %q", raw)
	}
}

func TestChangeHoldsAnApprovedPlan(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	ws := h.room.cfg.WorkspaceRoot
	seedItems(t, ws,
		seed{title: "Queued", kind: "feature", approved: true, plan: "# Queued\n\n## Plan\n1. Do it.\n"},
		seed{title: "Shipped", kind: "feature", done: []string{"proj"}, plan: "# Shipped\n\n## Plan\n1. Ship it.\n"},
	)
	tap := func(data string) string {
		h.ui.onButton(context.Background(), h.ui.bots["product"], &models.CallbackQuery{ID: "cb", From: models.User{ID: 7, Username: "me"}, Data: data})
		msgs := h.tg.messages()
		return msgs[len(msgs)-1]
	}
	if got := tap("plan-no:proj:1"); !strings.Contains(got, "wants changes to plan #1") {
		t.Fatalf("Change said %q", got)
	}
	if it, _ := h.room.backlog().Find("1"); it.Approved {
		t.Errorf("Change left #1 approved: %+v", it)
	}
	var syncOut strings.Builder
	if err := writeSync(h.room.backlog(), "proj", "", &syncOut, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(syncOut.String(), `"id":"1"`) {
		t.Errorf("Noodle still sees the held plan:\n%s", syncOut.String())
	}
	if got := tap("plan-no:proj:2"); !strings.Contains(got, "already done") {
		t.Fatalf("Change on a done plan said %q", got)
	}
	if it, _ := h.room.backlog().Find("2"); !it.Approved {
		t.Errorf("Change on a done plan cleared its approval: %+v", it)
	}
}

func TestCancelDropsAnItemFromTheTodosWithoutApproval(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	seedItems(t, h.room.cfg.WorkspaceRoot,
		seed{title: "Waiting", kind: "feature", plan: "# Waiting\n\n## Plan\n1. Do it.\n"},
		seed{title: "Queued", kind: "feature", approved: true, plan: "# Queued\n\n## Plan\n1. Do it.\n"},
		seed{title: "Shipped", kind: "feature", done: []string{"proj"}, plan: "# Shipped\n\n## Plan\n1. Ship it.\n"},
	)
	last := func() string { msgs := h.tg.messages(); return msgs[len(msgs)-1] }

	h.typeText("/cancel 1")
	if !strings.Contains(last(), "🚫 Cancelled #1 Waiting") {
		t.Fatalf("/cancel 1 said %q", last())
	}
	if p, _ := h.room.findPlan("1"); p.Stage != stageCancelled || len(h.room.pendingPlans("")) != 0 {
		t.Errorf("#1 still waits for approval: %v", p.Stage)
	}

	h.typeText("/plans 2")
	if !strings.Contains(h.tg.markups[len(h.tg.markups)-1], `"callback_data":"run:proj:cancel.2"`) {
		t.Fatalf("a queued plan has no Cancel button: %s", h.tg.markups[len(h.tg.markups)-1])
	}
	h.tapOn("run:proj:cancel.2", 1)
	if p, _ := h.room.findPlan("2"); !strings.Contains(last(), "Cancel #2?") || p.Stage != stageQueued {
		t.Fatalf("Cancel did not ask first: %q, stage %v", last(), p.Stage)
	}
	h.tapOn("run:proj:cancel.2.yes", 1)
	var sync strings.Builder
	if err := writeSync(h.room.backlog(), "proj", "", &sync, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sync.String(), `"id":"2"`) || !strings.Contains(sync.String(), `"id":"3"`) {
		t.Errorf("Noodle's sync after cancelling #2:\n%s", sync.String())
	}

	h.typeText("/cancel 3")
	if p, _ := h.room.findPlan("3"); !strings.Contains(last(), "is done: nothing to cancel.") || p.Stage != stageDone {
		t.Errorf("/cancel on a built item said %q, stage %v", last(), p.Stage)
	}

	h.typeText("/todos")
	if got := last(); !strings.Contains(got, "Cancelled\n1. Waiting #feature · proj\n2. Queued #feature · proj") || strings.Contains(got, "Awaiting approval") {
		t.Errorf("/todos:\n%s", got)
	}

	h.typeText("/plans 2")
	if !strings.Contains(h.tg.markups[len(h.tg.markups)-1], `"callback_data":"run:proj:uncancel.2"`) {
		t.Fatalf("a cancelled plan has no Uncancel button: %s", h.tg.markups[len(h.tg.markups)-1])
	}
	h.tapOn("run:proj:uncancel.2", 1)
	if !strings.Contains(last(), "↩️ #2 Queued is back, approved.") {
		t.Fatalf("Uncancel said %q", last())
	}
	sync.Reset()
	writeSync(h.room.backlog(), "proj", "", &sync, io.Discard)
	if !strings.Contains(sync.String(), `"id":"2"`) {
		t.Errorf("Noodle doesn't see #2 after uncancelling it:\n%s", sync.String())
	}
	h.typeText("/uncancel 1")
	if p, _ := h.room.findPlan("1"); p.Stage != stageAwaiting || len(h.room.pendingPlans("")) != 1 {
		t.Errorf("/uncancel 1 said %q, stage %v", last(), p.Stage)
	}
	h.typeText("/uncancel 1")
	if !strings.Contains(last(), "is waiting for approval: nothing to uncancel.") {
		t.Errorf("/uncancel on an open item said %q", last())
	}
}
