package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

// tapHarness has project proj, with item 3 waiting for approval and item 1 built, a second
// project other, and a tracked PRD.
func tapHarness(t *testing.T) (*harness, string) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	dir, _ := h.room.cfg.ProjectDir(h.project)
	os.Mkdir(filepath.Join(h.room.cfg.WorkspaceRoot, "other"), 0o755)
	writeFiles(t, dir, map[string]string{
		"docs/todos.md":            "# Todos\n\n## Features\n1. [x] [Built one](features/1-built.md) #feature\n",
		"docs/features/1-built.md": "# Built one\n\n## Plan\n1. Built.\n",
		".agentroom/backlog/todos.md": "# Todos\n\n## Features\n" +
			"3. [ ] [Return IDs](features/3-ids.md) #feature #awaiting-approval\n",
		".agentroom/backlog/features/3-ids.md": "# Return IDs\n\n## Goal\nIDs.\n\n## Plan\n1. Add id.\n",
		".agentroom/plans-announced":           "3\n",
	})
	writeFiles(t, h.room.cfg.WorkspaceRoot, map[string]string{
		".prds/111-onboarding.md": "---\nconfluence_id: 111\ntitle: \"Onboarding\"\nurl: https://x/pages/111\nversion: 2\nsynced: 2026-12-01T00:00:00Z\n---\n\n# Onboarding\n",
	})
	return h, dir
}

func (h *harness) typeText(text string) {
	h.room.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
		From: &models.User{ID: 7, Username: "me"}, Text: text})
}

func (h *harness) tapOn(data string, msg int) {
	h.room.onButton(context.Background(), h.room.bots["product"], &models.CallbackQuery{ID: "cb",
		From: models.User{ID: 7, Username: "me"}, Data: data,
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: msg, Chat: models.Chat{ID: 1}}}})
}

// sentBy runs act and returns the messages and the files it sent.
func (h *harness) sentBy(act func()) (msgs []string, files []string) {
	m, d := len(h.tg.messages()), len(h.tg.docs)
	act()
	for _, f := range h.tg.docs[d:] {
		files = append(files, f.name)
	}
	return h.tg.messages()[m:], files
}

func TestATapDoesWhatTypingItsCommandDoes(t *testing.T) {
	h, _ := tapHarness(t)
	for token, typed := range map[string]string{
		"todos":     "/todos proj",
		"plans":     "/plans proj",
		"plan.3":    "/plans 3 proj",
		"detail.3":  "/plans detail 3 proj",
		"noodle":    "/noodle status proj",
		"detail.99": "/plans detail 99 proj",
	} {
		wantMsgs, wantFiles := h.sentBy(func() { h.typeText(typed) })
		gotMsgs, gotFiles := h.sentBy(func() { h.tapOn("run:proj:"+token, 500) })
		if len(wantMsgs)+len(wantFiles) == 0 || !reflect.DeepEqual(gotMsgs, wantMsgs) || !reflect.DeepEqual(gotFiles, wantFiles) {
			t.Errorf("tap %s sent %q %q; typing %s sent %q %q", token, gotMsgs, gotFiles, typed, wantMsgs, wantFiles)
		}
	}
	// The answer to a tap replies to the tapped message.
	h.tapOn("run:proj:todos", 777)
	if got := h.tg.replyTo[len(h.tg.replyTo)-1]; got != 777 {
		t.Errorf("a tap's answer replies to %d, want 777", got)
	}
}

func TestAnswersCarryTheButtonsForWhatYoudTypeNext(t *testing.T) {
	h, dir := tapHarness(t)
	lastMarkup := func() string { return h.tg.markups[len(h.tg.markups)-1] }
	has := func(what, markup string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(markup, want) {
				t.Errorf("%s: buttons lack %s: %s", what, want, markup)
			}
		}
	}

	h.typeText("/todos")
	has("/todos", lastMarkup(), `"text":"📄 #3","callback_data":"run:proj:detail.3"`)
	if strings.Contains(lastMarkup(), "detail.1") {
		t.Errorf("/todos offers the built item's docs: %s", lastMarkup())
	}

	h.typeText("/projects")
	has("/projects", lastMarkup(), `"text":"▶️ other","callback_data":"run:other:use"`, `"callback_data":"run:proj:use"`)
	h.tapOn("run:other:use", 500)
	if h.room.state.ActiveProject() != "other" {
		t.Errorf("tapping other left the active project %q", h.room.state.ActiveProject())
	}
	h.room.state.SetActive("proj")

	h.typeText("/noodle")
	has("/noodle", lastMarkup(), `"text":"▶️ Start","callback_data":"run:proj:start"`)

	h.typeText("/where")
	has("/where", lastMarkup(), `"text":"🧹 Reset product","callback_data":"run:proj:reset.product"`)

	h.typeText("/prd")
	has("/prd", lastMarkup(), `"text":"🔄 Sync all","callback_data":"run:-:prdsync"`, `"text":"🗑 Onboarding","callback_data":"run:-:prdrm.111"`)

	// The plan card: Approve and Change, then its Docs, and Write spec while it has none.
	h.room.cfg.Agents[specAgent] = &AgentConfig{Name: specAgent}
	h.typeText("/plans 3")
	has("plan card", lastMarkup(), `"callback_data":"plan-ok:proj:3"`, `"text":"📄 Docs","callback_data":"run:proj:detail.3"`,
		`"text":"📐 Write spec","callback_data":"run:proj:spec.3"`)
	writeFiles(t, dir, map[string]string{".agentroom/backlog/features/3-ids.trd.md": "# TRD\n", ".agentroom/backlog/features/3-ids.tsd.md": "# TSD\n"})
	h.typeText("/plans 3")
	if strings.Contains(lastMarkup(), "spec.3") {
		t.Errorf("the card offers Write spec with the spec written: %s", lastMarkup())
	}
}

func TestTapsThatCantBeUndoneAskFirst(t *testing.T) {
	h, _ := tapHarness(t)
	h.room.state.SetSession("product", "proj", "sess-1")
	prd := filepath.Join(h.room.cfg.WorkspaceRoot, ".prds", "111-onboarding.md")

	for _, c := range []struct{ token, question, yes string }{
		{"reset.product", "⚠️ Give product a fresh session? It forgets this project's conversation.", "🧹 Yes, reset"},
		{"prdrm.111", "⚠️ Stop tracking PRD 111? Its file in .prds goes.", "🗑 Yes, remove it"},
		{"stop", "⚠️ Stop Noodle for proj? An item it's building stops mid-way.", "⏹ Yes, stop it"},
	} {
		project := "proj"
		if strings.HasPrefix(c.token, "prd") {
			project = "-"
		}
		msgs, _ := h.sentBy(func() { h.tapOn("run:"+project+":"+c.token, 500) })
		markup := h.tg.markups[len(h.tg.markups)-1]
		if len(msgs) != 1 || msgs[0] != c.question || !strings.Contains(markup, `"text":"`+c.yes+`","callback_data":"run:`+project+":"+c.token+`.yes"`) {
			t.Errorf("%s asked %q with %s", c.token, msgs, markup)
		}
	}
	if h.room.state.Session("product", "proj") != "sess-1" || !exists(prd) {
		t.Fatal("a tap acted before Yes")
	}

	cleared := len(h.tg.cleared)
	h.tapOn("run:proj:reset.product.yes", 600)
	h.tapOn("run:-:prdrm.111.yes", 601)
	if h.room.state.Session("product", "proj") != "" {
		t.Error("Yes didn't reset product's session")
	}
	if exists(prd) {
		t.Error("Yes didn't remove the PRD")
	}
	if len(h.tg.cleared) != cleared+2 {
		t.Errorf("Yes cleared %d questions' buttons, want 2", len(h.tg.cleared)-cleared)
	}
}

func TestTheBottomKeyboard(t *testing.T) {
	h, _ := tapHarness(t)
	h.typeText("/menu")
	want := `{"keyboard":[[{"text":"📋 Todos"},{"text":"🗂 Plans"},{"text":"🍜 Noodle"}],` +
		`[{"text":"📁 Projects"},{"text":"📍 Where"},{"text":"📄 PRDs"}]],"is_persistent":true,"resize_keyboard":true}`
	if got := h.tg.markups[len(h.tg.markups)-1]; got != want {
		t.Errorf("/menu keyboard:\n%s\nwant\n%s", got, want)
	}
	for label, typed := range map[string]string{"📋 Todos": "/todos", "🗂 Plans": "/plans", "📍 Where": "/where", "📄 PRDs": "/prd"} {
		got, _ := h.sentBy(func() { h.typeText(label) })
		want, _ := h.sentBy(func() { h.typeText(typed) })
		if len(got) != 1 || !reflect.DeepEqual(got, want) {
			t.Errorf("key %s sent %q, %s sends %q", label, got, typed, want)
		}
	}
	if h.prompts() != "" {
		t.Errorf("a key reached Claude:\n%s", h.prompts())
	}
}

func TestAStaleOrForeignTapDoesNothing(t *testing.T) {
	h, _ := tapHarness(t)
	for _, data := range []string{"run:proj:nonsense", "run:proj:detail", "run:-:todos", "run:proj:prdrm"} {
		msgs, files := h.sentBy(func() { h.tapOn(data, 500) })
		if len(msgs)+len(files) != 0 || h.tg.answers[len(h.tg.answers)-1] != "This button doesn't do anything any more." {
			t.Errorf("%s sent %q %q, answered %q", data, msgs, files, h.tg.answers[len(h.tg.answers)-1])
		}
	}
	h.room.cfg.AllowedUsers = []int64{8}
	if msgs, _ := h.sentBy(func() { h.tapOn("run:proj:todos", 500) }); len(msgs) != 0 {
		t.Errorf("someone not allowed tapped and got %q", msgs)
	}
}

func TestChangeTellsYouHowToAddressProductAsConfigured(t *testing.T) {
	h, _ := tapHarness(t)
	product := h.room.cfg.Agents["product"]
	for _, c := range []struct{ command, username, want string }{
		{"plan", "pm_bot", "Say what to change: /plan #proj change plan 3: …"},
		{"", "pm_bot", "Say what to change: @pm_bot #proj change plan 3: …"},
		{"", "", "Say what to change: reply to this message with #proj change plan 3: …"},
	} {
		product.Command, product.Username = c.command, c.username
		msgs, _ := h.sentBy(func() { h.tapOn("plan-no:proj:3", 500) })
		if len(msgs) != 1 || !strings.HasSuffix(msgs[0], c.want) {
			t.Errorf("command %q, username %q: Change said %q, want it to end %q", c.command, c.username, msgs, c.want)
		}
	}
}
