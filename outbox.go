package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-telegram/bot/models"
)

// OutboxMessage is what agents (via the telegram-post skill) drop into
// <workspace>/<project>/.agentroom/outbox/.
//
//	{"agent":"qa","text":"PASS: feature 4 …","buttons":[{"text":"Approve","data":"approve:ord-12"}]}
//
// The project is taken from the folder the file was found in, never from the file itself.
// A post that @mentions another agent hands off to it, like a direct reply.
type OutboxMessage struct {
	Agent   string `json:"agent"`
	Text    string `json:"text"`
	Buttons []struct {
		Text string `json:"text"`
		Data string `json:"data"`
	} `json:"buttons"`
	Hops int `json:"hops,omitempty"` // handoff depth of a reply agentroom queued; agents' files start at 0
}

// WatchOutbox polls every project's outbox and posts each message as the named agent. It also
// announces stages Noodle parked for review, since nothing else asks a human about them.
func (r *Room) WatchOutbox(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for _, project := range r.cfg.Projects() {
			r.flushOutbox(ctx, project)
			r.announceReviews(ctx, project)
		}
	}
}

// flushOutbox posts a project's outbox files in order. A file moves to sent/ only after
// Telegram accepted it; one that can never send, or kept failing past outboxGiveUp,
// moves to failed/. Otherwise it stays and is retried next tick.
func (r *Room) flushOutbox(ctx context.Context, project string) {
	dir, err := r.cfg.ProjectDir(project)
	if err != nil {
		return
	}
	outbox := filepath.Join(dir, ".agentroom", "outbox")
	files, _ := filepath.Glob(filepath.Join(outbox, "*.json"))
	sort.Strings(files) // files are named with a timestamp prefix to keep order
	for _, f := range files {
		age := time.Since(modTime(f))
		if age < time.Second {
			continue // writer may still be writing
		}
		err := r.deliver(ctx, project, f)
		dest := "sent"
		if err != nil {
			log.Printf("outbox %s: %v", f, err)
			if !errors.Is(err, errBadMessage) && age < outboxGiveUp {
				return // retry next tick; later files wait so order is kept
			}
			dest = "failed"
		}
		_ = os.MkdirAll(filepath.Join(outbox, dest), 0o755)
		_ = os.Rename(f, filepath.Join(outbox, dest, filepath.Base(f)))
	}
}

// queueOutbox drops a message into a project's outbox, the same way agents do.
func queueOutbox(cfg *Config, project string, m OutboxMessage) error {
	dir, err := cfg.OutboxDir(project)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%d-agentroom-%d.json", time.Now().UnixMilli(), rand.Uint32())
	return writeFileAtomic(filepath.Join(dir, name), raw)
}

// errBadMessage marks an outbox file that will never send, so it isn't retried.
var errBadMessage = errors.New("bad outbox message")

// outboxGiveUp is how long a message keeps being retried before it moves to failed/.
const outboxGiveUp = 10 * time.Minute

func (r *Room) deliver(ctx context.Context, project, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var m OutboxMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("%w: %v", errBadMessage, err)
	}
	if _, ok := r.cfg.Agents[m.Agent]; !ok {
		m.Agent = r.cfg.Listener
	}
	var row []models.InlineKeyboardButton
	for _, b := range m.Buttons {
		action, id, _ := strings.Cut(b.Data, ":")
		data := action + ":" + project + ":" + id
		if (action == "approve" || action == "reject") && safeID.MatchString(id) && len(data) <= 64 {
			row = append(row, models.InlineKeyboardButton{Text: b.Text, CallbackData: data})
		}
	}
	var kb [][]models.InlineKeyboardButton
	if len(row) > 0 {
		kb = [][]models.InlineKeyboardButton{row}
	}
	post, err := r.Post(ctx, m.Agent, project, m.Text, kb, 0)
	if err != nil {
		return err
	}
	r.handOff(ctx, m.Agent, project, m.Text, caller{hops: max(m.Hops, 0)}, post) // agents write this file; never below 0
	return nil
}

func modTime(path string) time.Time {
	st, err := os.Stat(path)
	if err != nil {
		return time.Now()
	}
	return st.ModTime()
}
