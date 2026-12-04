package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

// specHarness is a harness with an engineer, and item 3 (built in proj) waiting for approval.
// It returns item 3's folder.
func specHarness(t *testing.T) (*harness, string) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.cfg.Agents[specAgent] = &AgentConfig{Name: specAgent, ID: 101, Username: "eng_bot",
		PromptFile: filepath.Join(h.bin, "role.md")}
	h.room.bots[specAgent] = h.room.bots["product"]
	os.WriteFile(filepath.Join(h.bin, "reply."+specAgent), []byte("Spec written: one new column."), 0o644)
	items := seedItems(t, h.room.cfg.WorkspaceRoot,
		seed{title: "Built", kind: "feature", done: []string{"proj"}},
		seed{title: "Queued", kind: "feature", approved: true},
		seed{title: "Return IDs", kind: "feature", plan: "# Return IDs\n\n## Plan\n1. Add id to both responses.\n"},
	)
	return h, items[2].Dir
}

// writeSpec writes item 3's TRD and TSD in its folder, as the engineer would; "" leaves one out.
func writeSpec(t *testing.T, dir, trd, tsd string) {
	t.Helper()
	for path, body := range map[string]string{trdDoc: trd, tsdDoc: tsd} {
		path = filepath.Join(dir, path)
		os.Remove(path)
		if body != "" {
			os.WriteFile(path, []byte(body), 0o644)
		}
	}
}

func cardFor(msgs []string, id string) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if strings.Contains(msgs[i], "📋 Plan for #"+id+" ") {
			return msgs[i]
		}
	}
	return ""
}

func TestANewPlanGetsItsTechSpecBeforeItsCard(t *testing.T) {
	h, dir := specHarness(t)
	ctx := context.Background()
	h.room.announcePlans(ctx)
	waitFor(t, "plan 3's card", func() bool { return cardFor(h.tg.messages(), "3") != "" })
	h.room.runs.Wait()

	msgs := h.tg.messages()
	if len(msgs) != 2 || msgs[0] != "[proj] Spec written: one new column." {
		t.Fatalf("sent %q, want the engineer's reply, then the card", msgs)
	}
	// The fake engineer writes nothing, so the card says the spec is missing and how to ask again.
	if !strings.Contains(msgs[1], "⚠️ TRD ✗ · TSD ✗ · /spec 3 asks the engineer to write them") ||
		!strings.HasSuffix(msgs[1], "Approve to let Noodle build it.") || !strings.Contains(h.tg.markups[1], "plan-ok:proj:3") {
		t.Errorf("card without a spec:\n%s\n%s", msgs[1], h.tg.markups[1])
	}

	turns := h.turns()
	if len(turns) != 1 {
		t.Fatalf("%d Claude turns, want the engineer's one", len(turns))
	}
	for _, want := range []string{
		`for item #3 "Return IDs", from its plan ` + filepath.Join(dir, "plan.md") + ", " +
			"into " + filepath.Join(dir, "trd.md") + " and " + filepath.Join(dir, "tsd.md"),
		"agentroom (the team's bot, not an agent) gives you this job now",
		"# TRD: #<id> <title>", "# TSD: #<id> <title>", "## Open questions", // the skill itself
		"settings: unset", // a normal turn: it may write the doc, unlike a handoff
	} {
		if !strings.Contains(turns[0], want) {
			t.Errorf("the engineer's turn lacks %q:\n%s", want, turns[0])
		}
	}
	if !readLines(h.room.specRequestedPath())["3"] || !readLines(h.room.announcedPath())["3"] {
		t.Errorf("plan 3 not recorded as spec-requested and announced")
	}

	// Already asked and announced: nothing more.
	h.room.announcePlans(ctx)
	h.room.runs.Wait()
	if len(h.turns()) != 1 || len(h.tg.messages()) != 2 {
		t.Errorf("a second announce ran the engineer or posted again: %q", h.tg.messages()[2:])
	}

	// Change: the revised plan gets its spec redone before its new card.
	h.room.onButton(ctx, h.room.bots["product"], &models.CallbackQuery{ID: "c1",
		From: models.User{ID: 7, Username: "me"}, Data: "plan-no:proj:3"})
	if readLines(h.room.specRequestedPath())["3"] {
		t.Error("Change left plan 3's spec marked as requested")
	}
	writeSpec(t, dir, "# TRD: #3 Return IDs\n\n## Compatibility\nAdditive field.\n", "  \n") // a blank TSD isn't one
	h.room.announcePlans(ctx)
	h.room.runs.Wait()
	if card := cardFor(h.tg.messages(), "3"); !strings.Contains(card, "⚠️ TRD ✓ · TSD ✗ · /spec 3") {
		t.Errorf("card with only a TRD:\n%s", card)
	}
	h.room.onButton(ctx, h.room.bots["product"], &models.CallbackQuery{ID: "c2",
		From: models.User{ID: 7, Username: "me"}, Data: "plan-no:proj:3"})
	writeSpec(t, dir, "# TRD: #3 Return IDs\n\n## Compatibility\nAdditive field.\n", "# TSD: #3 Return IDs\n\n## Design\nAdd `id`.\n")
	h.room.announcePlans(ctx)
	h.room.runs.Wait()
	if len(h.turns()) != 3 {
		t.Errorf("%d turns after two Changes, want the engineer asked each time", len(h.turns()))
	}
	if card := cardFor(h.tg.messages(), "3"); !strings.Contains(card, "📐 TRD ✓ · TSD ✓ · /plans detail 3 sends them") {
		t.Errorf("card with a spec:\n%s", card)
	}
}

func TestWithoutAnEngineerAPlanGoesUpAtOnce(t *testing.T) {
	h, _ := specHarness(t)
	delete(h.room.cfg.Agents, specAgent)
	h.room.announcePlans(context.Background())
	msgs := h.tg.messages()
	if len(msgs) != 1 || strings.Contains(msgs[0], "TRD") || h.prompts() != "" {
		t.Errorf("sent %q (Claude: %q), want the card at once without a spec line", msgs, h.prompts())
	}
}

func TestSpecCommandAsksTheEngineerAndRepostsTheCard(t *testing.T) {
	h, dir := specHarness(t)
	h.room.state.SetActive(h.project)
	ctx := context.Background()
	say := func(text string) []string {
		before := len(h.tg.messages())
		h.room.onMessage(ctx, &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		h.room.runs.Wait()
		return h.tg.messages()[before:]
	}

	for text, want := range map[string]string{
		"/spec":   "Usage: /spec <id>, e.g. /spec 3",
		"/spec x": "Usage: /spec <id>, e.g. /spec 3",
		"/spec 9": "📋 No item 9 in the backlog. /todos lists it.",
		"/spec 1": "Item #1 is already built. Its plan, TRD and TSD are in .backlog/items/0001-built.",
	} {
		if got := say(text); len(got) != 1 || got[0] != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
	if h.prompts() != "" {
		t.Fatalf("a refused /spec ran Claude:\n%s", h.prompts())
	}

	writeSpec(t, dir, "# TRD\n", "# TSD\n")
	got := say("/spec 3")
	if len(got) != 3 || got[0] != "🛠 Asked the engineer for #3's TRD and TSD." || got[1] != "[proj] Spec written: one new column." {
		t.Fatalf("/spec 3 sent %q", got)
	}
	if !strings.Contains(got[2], "📐 TRD ✓ · TSD ✓") || !strings.Contains(h.tg.markups[len(h.tg.markups)-1], "plan-ok:proj:3") {
		t.Errorf("card:\n%s", got[2])
	}

	// The card is up now: /spec redoes the spec and posts the card again, once.
	if got := say("/spec 3"); len(got) != 3 || cardFor(got, "3") != got[2] {
		t.Errorf("/spec on a posted plan sent %q, want the ask, the reply and one card", got)
	}

	delete(h.room.cfg.Agents, specAgent)
	if got := say("/spec 3"); len(got) != 1 || got[0] != "/spec needs an engineer agent in config.yaml." {
		t.Errorf("/spec without an engineer: %q", got)
	}
}

func TestAFailedSpecRunStillPostsTheCard(t *testing.T) {
	h, _ := specHarness(t)
	h.setMode("fail")
	h.room.announcePlans(context.Background())
	h.room.runs.Wait()
	if card := cardFor(h.tg.messages(), "3"); !strings.Contains(card, "⚠️ TRD ✗ · TSD ✗") {
		t.Errorf("after a failed engineer run, sent %q, want plan 3's card marked without a spec", h.tg.messages())
	}
}
