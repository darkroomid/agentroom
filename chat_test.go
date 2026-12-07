package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/go-telegram/bot/models"
)

// recordingUI is a front end that keeps what the room posts, and has no places to link.
type recordingUI struct {
	mu    sync.Mutex
	posts []Post
}

func (u *recordingUI) Run(ctx context.Context, in func(context.Context, Inbound)) { <-ctx.Done() }
func (u *recordingUI) Post(ctx context.Context, p Post) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.posts = append(u.posts, p)
	return len(u.posts), nil
}
func (u *recordingUI) Notice(ctx context.Context, p Post)            { u.Post(ctx, p) }
func (u *recordingUI) Show(ctx context.Context, v view) (int, error) { return u.Post(ctx, v.Post) }
func (u *recordingUI) File(ctx context.Context, p Post, name string, page []byte) (int, error) {
	return u.Post(ctx, p)
}
func (u *recordingUI) Typing(context.Context, string, int) func() { return func() {} }
func (u *recordingUI) Place(int) (string, bool)                   { return "", false }
func (u *recordingUI) Bind(int, string)                           {}
func (u *recordingUI) Menu(context.Context, int)                  {}

func TestTheRoomNeedsNoTelegram(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	os.Mkdir(filepath.Join(h.room.cfg.WorkspaceRoot, "other"), 0o755)

	h.ui.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
		From: &models.User{ID: 7, Username: "me"}, Text: "/projects"})
	sent := h.tg.messages()
	var markup models.InlineKeyboardMarkup
	if err := json.Unmarshal([]byte(h.tg.markups[len(h.tg.markups)-1]), &markup); err != nil {
		t.Fatal(err)
	}
	var viaTelegram [][]Button
	for _, row := range markup.InlineKeyboard {
		var r []Button
		for _, b := range row {
			r = append(r, Button{Label: b.Text, Data: b.CallbackData})
		}
		viaTelegram = append(viaTelegram, r)
	}

	ui := &recordingUI{}
	room := NewRoom(h.room.cfg, h.room.state, ui)
	room.onInbound(context.Background(), Inbound{Msg: 1, From: "@me", Text: "/projects"})
	if len(ui.posts) != 1 {
		t.Fatalf("/projects posted %d messages, want 1", len(ui.posts))
	}
	if got := ui.posts[0]; got.Text != sent[len(sent)-1] || !reflect.DeepEqual(got.Buttons, viaTelegram) {
		t.Fatalf("/projects without Telegram:\n%q %v\nwith Telegram:\n%q %v", got.Text, got.Buttons, sent[len(sent)-1], viaTelegram)
	}

	var answered []string
	room.onInbound(context.Background(), Inbound{Msg: 1, From: "@me", Tap: "run:other:use",
		Answer: func(s string) { answered = append(answered, s) }, Clear: func() {}})
	if got := h.room.state.ActiveProject(); got != "other" {
		t.Errorf("tapping ▶️ other left the active project at %q", got)
	}
	if !reflect.DeepEqual(answered, []string{""}) {
		t.Errorf("the tap was answered %q, want one silent answer", answered)
	}
}
