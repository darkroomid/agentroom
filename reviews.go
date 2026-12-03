package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/go-telegram/bot/models"
)

// pendingReview is one entry of Noodle's .noodle/pending-review.json: a finished stage whose
// worktree has changes, held until a human merges or rejects it. In supervised mode Noodle
// parks every such stage, not only an order's last one.
type pendingReview struct {
	OrderID      string   `json:"order_id"`
	TaskKey      string   `json:"task_key"`
	WorktreeName string   `json:"worktree_name"` // also the stage's branch name
	SessionID    string   `json:"session_id"`    // unique per attempt
	Plan         []string `json:"plan"`
}

func reviewsAnnouncedPath(dir string) string {
	return filepath.Join(dir, ".agentroom", "reviews-announced")
}

// reviewPending reports whether Noodle holds a stage of order id for review.
func reviewPending(dir, id string) bool {
	for _, p := range pendingReviews(dir) {
		if p.OrderID == id {
			return true
		}
	}
	return false
}

func pendingReviews(dir string) []pendingReview {
	raw, err := os.ReadFile(filepath.Join(dir, ".noodle", "pending-review.json"))
	if err != nil {
		return nil
	}
	var f struct {
		Items []pendingReview `json:"items"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil // Noodle writes it atomically, so this is a foreign or corrupt file
	}
	return f.Items
}

// announceReviews posts each stage waiting for review once, with Approve / Reject buttons that
// the existing approve:/reject: handler sends to Noodle. It is keyed by session, so a stage
// that is redone after "request changes" is announced again.
func (r *Room) announceReviews(ctx context.Context, project string) {
	dir, err := r.cfg.ProjectDir(project)
	if err != nil {
		return
	}
	announced := readLines(reviewsAnnouncedPath(dir))
	for _, p := range pendingReviews(dir) {
		if p.SessionID == "" || announced[p.SessionID] || !safeID.MatchString(p.OrderID) {
			continue
		}
		var kb [][]models.InlineKeyboardButton
		ok, no := "approve:"+project+":"+p.OrderID, "reject:"+project+":"+p.OrderID
		if len(ok) <= 64 && len(no) <= 64 { // Telegram's callback data limit
			kb = [][]models.InlineKeyboardButton{{
				{Text: "✅ Approve", CallbackData: ok},
				{Text: "🗑 Reject", CallbackData: no},
			}}
		}
		if _, err := r.Post(ctx, "qa", project, reviewMessage(dir, p), kb, 0); err != nil {
			continue // not announced; try again next tick
		}
		announced[p.SessionID] = true
		if err := appendLine(reviewsAnnouncedPath(dir), p.SessionID); err != nil {
			log.Printf("%s: record announced review %s: %v", project, p.SessionID, err)
		}
	}
}

func reviewMessage(dir string, p pendingReview) string {
	var b strings.Builder
	fmt.Fprintf(&b, "🔎 Order %s: the %s stage is done and waiting for your review.", p.OrderID, p.TaskKey)
	if len(p.Plan) > 0 {
		fmt.Fprintf(&b, "\nPlan: %s", strings.Join(p.Plan, ", "))
	}
	if p.WorktreeName != "" {
		if commits := gitOut(dir, "log", "--oneline", "HEAD.."+p.WorktreeName); commits != "" {
			fmt.Fprintf(&b, "\n\nBranch %s:\n%s", p.WorktreeName, commits)
		}
		if stat := gitOut(dir, "diff", "--stat", "HEAD..."+p.WorktreeName); stat != "" {
			b.WriteString("\n" + stat)
		}
	}
	if gitOut(dir, "status", "--porcelain", "--untracked-files=no") != "" {
		b.WriteString("\n\n⚠️ The main checkout has uncommitted changes, so Noodle will refuse to merge. Commit or stash them first.")
	}
	b.WriteString("\n\nApprove merges it into the main checkout. Reject drops it.")
	return b.String()
}

// gitOut returns git's trimmed output, or "" if git fails.
func gitOut(dir string, args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
