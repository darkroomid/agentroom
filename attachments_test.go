package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
)

func attachHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	return h
}

func (h *harness) sendMsg(m *models.Message) {
	if m.Chat.ID == 0 {
		m.Chat = models.Chat{ID: 1}
	}
	if m.From == nil {
		m.From = &models.User{ID: 7, Username: "me"}
	}
	h.ui.onMessage(context.Background(), m)
}

func inboxFiles(root string) []string {
	matches, _ := filepath.Glob(filepath.Join(root, ".agentroom", "inbox", "*", "*"))
	return matches
}

func TestTelegramPhotoAndDocumentReachTheAgent(t *testing.T) {
	h := attachHarness(t)
	h.tg.addFile("small", "photos/small.jpg", []byte("small"))
	h.tg.addFile("big", "photos/big.jpg", []byte("PNGDATA"))
	h.tg.addFile("log", "documents/error.log", []byte("log-bytes"))
	h.tg.addFile("climb", "documents/passwd", []byte("secret"))

	h.sendMsg(&models.Message{ID: 41, Caption: "@pm_bot look at this",
		Photo: []models.PhotoSize{{FileID: "small", FileSize: 5}, {FileID: "big", FileSize: 7}}})
	photo := filepath.Join(h.room.cfg.WorkspaceRoot, ".agentroom", "inbox", "proj", "41-photo.jpg")
	waitFor(t, "the photo's prompt", func() bool { return strings.Contains(h.prompts(), photo) })
	h.room.runs.Wait()
	if got := h.tg.fileGets(); len(got) != 1 || got[0] != "big" {
		t.Fatalf("downloaded %q; the largest photo is the last one", got)
	}
	if body, err := os.ReadFile(photo); err != nil || string(body) != "PNGDATA" {
		t.Fatalf("saved photo %q (%v)", body, err)
	}
	prompt := h.prompts()
	if !strings.Contains(prompt, "look at this") || strings.Contains(prompt, "This turn is read-only") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	if pending, _ := h.room.state.Pending("product", "proj"); strings.Contains(pending, "photo.jpg") {
		t.Fatalf("the answered photo is still pending:\n%s", pending)
	}

	before := h.prompts()
	h.sendMsg(&models.Message{ID: 42, Caption: "@pm_bot the log",
		Document: &models.Document{FileID: "log", FileName: "error.log", FileSize: 9}})
	doc := filepath.Join(h.room.cfg.WorkspaceRoot, ".agentroom", "inbox", "proj", "42-error.log")
	waitFor(t, "the document's prompt", func() bool { return strings.Contains(h.prompts(), doc) })
	h.room.runs.Wait()
	if body, err := os.ReadFile(doc); err != nil || string(body) != "log-bytes" {
		t.Fatalf("saved document %q (%v)", body, err)
	}
	if !strings.Contains(strings.TrimPrefix(h.prompts(), before), "the log") {
		t.Fatalf("document prompt:\n%s", h.prompts())
	}

	// A command caption still records the file, and the name cannot leave the inbox.
	h.sendMsg(&models.Message{ID: 43, Caption: "/todos",
		Document: &models.Document{FileID: "climb", FileName: "../../etc/passwd"}})
	saved := filepath.Join(h.room.cfg.WorkspaceRoot, ".agentroom", "inbox", "proj", "43-passwd")
	if body, err := os.ReadFile(saved); err != nil || string(body) != "secret" {
		t.Fatalf("saved climbed name %q (%v)", body, err)
	}
	if _, err := os.Stat(filepath.Join(h.room.cfg.WorkspaceRoot, "etc", "passwd")); !os.IsNotExist(err) {
		t.Fatal("the file name climbed out of the inbox")
	}
	pending, _ := h.room.state.Pending("product", "proj")
	if !strings.Contains(pending, "passwd") || !strings.Contains(pending, saved) {
		t.Fatalf("transcript:\n%s", pending)
	}
	if !strings.Contains(strings.Join(h.tg.messages(), "\n"), "backlog has no items") {
		t.Fatalf("a /todos caption didn't run: %q", h.tg.messages())
	}
	if strings.Contains(strings.TrimPrefix(h.prompts(), before), saved) {
		t.Fatal("a command caption started a turn")
	}

	gets := len(h.tg.fileGets())
	msgs := len(h.tg.messages())
	h.sendMsg(&models.Message{ID: 44, Caption: "@pm_bot listen", Voice: &models.Voice{FileID: "voice"}})
	if len(h.tg.fileGets()) != gets || len(h.tg.messages()) != msgs || len(inboxFiles(h.room.cfg.WorkspaceRoot)) != 3 {
		t.Fatalf("a voice message was taken: gets %v messages %q files %v", h.tg.fileGets(), h.tg.messages(), inboxFiles(h.room.cfg.WorkspaceRoot))
	}
}

func TestOversizedAttachmentSavesNothing(t *testing.T) {
	h := attachHarness(t)
	h.sendMsg(&models.Message{ID: 50, Photo: []models.PhotoSize{{FileID: "big", FileSize: maxAttach + 1}}})
	if len(h.tg.fileGets()) != 0 || len(h.tg.servedFiles()) != 0 || len(inboxFiles(h.room.cfg.WorkspaceRoot)) != 0 {
		t.Fatalf("a declared oversize file was downloaded: gets %v served %v files %v", h.tg.fileGets(), h.tg.servedFiles(), inboxFiles(h.room.cfg.WorkspaceRoot))
	}
	if msgs := h.tg.messages(); len(msgs) != 1 || !strings.Contains(msgs[0], "photo.jpg is over 20 MB") {
		t.Fatalf("room lines: %q", msgs)
	}

	h.tg.addHugeFile("huge", "photos/huge.jpg")
	h.sendMsg(&models.Message{ID: 51, Photo: []models.PhotoSize{{FileID: "huge"}}})
	if len(h.tg.fileGets()) != 1 || len(h.tg.servedFiles()) != 1 {
		t.Fatalf("a missing size should be downloaded with a limit: gets %v served %v", h.tg.fileGets(), h.tg.servedFiles())
	}
	files := inboxFiles(h.room.cfg.WorkspaceRoot)
	if len(files) != 0 {
		t.Fatalf("an over-cap body was kept: %v", files)
	}
	if msgs := h.tg.messages(); len(msgs) != 2 || !strings.Contains(msgs[1], "photo.jpg is over 20 MB") {
		t.Fatalf("room lines: %q", msgs)
	}
}

func TestDisallowedUserIsIgnored(t *testing.T) {
	h := attachHarness(t)
	h.tg.addFile("pic", "photos/pic.jpg", []byte("PNG"))
	h.sendMsg(&models.Message{ID: 60, Caption: "@pm_bot look", From: &models.User{ID: 9, Username: "nope"},
		Photo: []models.PhotoSize{{FileID: "pic", FileSize: 3}}})
	if len(h.tg.fileGets()) != 0 || len(h.tg.messages()) != 0 || len(inboxFiles(h.room.cfg.WorkspaceRoot)) != 0 || h.prompts() != "" {
		t.Fatalf("a disallowed user was taken: gets %v messages %q files %v prompt %q",
			h.tg.fileGets(), h.tg.messages(), inboxFiles(h.room.cfg.WorkspaceRoot), h.prompts())
	}
}

func TestHandoffPromptNamesTheAttachment(t *testing.T) {
	h := attachHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.replyAs("product", "@eng_bot look")
	h.tg.addFile("pic", "photos/pic.jpg", []byte("PNG"))

	h.sendMsg(&models.Message{ID: 70, Caption: "@pm_bot the page", Photo: []models.PhotoSize{{FileID: "pic", FileSize: 3}}})
	photo := filepath.Join(h.room.cfg.WorkspaceRoot, ".agentroom", "inbox", "proj", "70-photo.jpg")
	waitFor(t, "the handoff", func() bool {
		return strings.Contains(h.prompts(), "This turn is read-only") && strings.Contains(h.prompts(), photo)
	})
	h.room.runs.Wait()
	turns := h.turns()
	if len(turns) != 2 {
		t.Fatalf("turns:\n%s", h.prompts())
	}
	if strings.Contains(turns[0], "This turn is read-only") || !strings.Contains(turns[0], photo) {
		t.Fatalf("the person's turn:\n%s", turns[0])
	}
	if !strings.Contains(turns[1], "This turn is read-only") || !strings.Contains(turns[1], photo) {
		t.Fatalf("the handoff:\n%s", turns[1])
	}
	if body, err := os.ReadFile(photo); err != nil || string(body) != "PNG" {
		t.Fatalf("saved photo %q (%v)", body, err)
	}
}

func TestAttachCopiesALocalFile(t *testing.T) {
	h := attachHarness(t)
	dir, err := h.room.cfg.ProjectDir(h.project)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "shot.txt")
	if err := os.WriteFile(src, []byte("hello file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h.sendMsg(&models.Message{ID: 80, Text: "/attach"})
	if msgs := h.tg.messages(); len(msgs) != 1 || !strings.Contains(msgs[0], "Usage: /attach <path> [text]") {
		t.Fatalf("missing path: %q", msgs)
	}

	h.sendMsg(&models.Message{ID: 81, Text: "/attach missing.txt @pm_bot hi"})
	if msgs := h.tg.messages(); len(msgs) != 2 || !strings.Contains(msgs[1], "No file missing.txt") || h.prompts() != "" {
		t.Fatalf("missing file: messages %q prompt %q", msgs, h.prompts())
	}
	if len(inboxFiles(h.room.cfg.WorkspaceRoot)) != 0 {
		t.Fatal("a missing file was saved")
	}

	big := filepath.Join(dir, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(int64(maxAttach) + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	h.sendMsg(&models.Message{ID: 82, Text: "/attach big.bin @pm_bot no"})
	if msgs := h.tg.messages(); len(msgs) != 3 || !strings.Contains(msgs[2], "big.bin is over 20 MB") || h.prompts() != "" {
		t.Fatalf("oversize: messages %q prompt %q", msgs, h.prompts())
	}
	if len(inboxFiles(h.room.cfg.WorkspaceRoot)) != 0 {
		t.Fatalf("an oversize local file was saved: %v", inboxFiles(h.room.cfg.WorkspaceRoot))
	}

	h.sendMsg(&models.Message{ID: 83, Text: "/attach shot.txt @pm_bot see this"})
	saved := filepath.Join(h.room.cfg.WorkspaceRoot, ".agentroom", "inbox", "proj", "83-shot.txt")
	waitFor(t, "the attached file's prompt", func() bool {
		return strings.Contains(h.prompts(), saved) && strings.Contains(h.prompts(), "see this")
	})
	h.room.runs.Wait()
	if strings.Contains(h.prompts(), "This turn is read-only") {
		t.Fatalf("prompt:\n%s", h.prompts())
	}
	if body, err := os.ReadFile(saved); err != nil || string(body) != "hello file\n" {
		t.Fatalf("copied %q (%v)", body, err)
	}
	for _, msg := range h.tg.messages()[3:] {
		if strings.Contains(msg, "Usage:") || strings.Contains(msg, "No file") || strings.Contains(msg, "over 20 MB") {
			t.Fatalf("success also posted a notice: %q", h.tg.messages())
		}
	}
}
