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

	"github.com/BurntSushi/toml"
)

// pendingReview is one entry of Noodle's .noodle/pending-review.json: a finished stage whose
// worktree has changes, held until a human merges or rejects it. In supervised mode Noodle
// parks every such stage, not only an order's last one.
type pendingReview struct {
	OrderID      string   `json:"order_id"`
	TaskKey      string   `json:"task_key"`
	WorktreeName string   `json:"worktree_name"` // also the stage's branch name
	WorktreePath string   `json:"worktree_path"`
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
		var kb [][]Button
		ok, no := "approve:"+project+":"+p.OrderID, "reject:"+project+":"+p.OrderID
		if len(ok) <= 64 && len(no) <= 64 { // Telegram's callback data limit
			kb = [][]Button{{
				{Label: "✅ Approve", Data: ok},
				{Label: "🗑 Reject", Data: no},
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

// qaReportPath is where the qa skill leaves its report on order id, for the review card.
func qaReportPath(dir, id string) string {
	return filepath.Join(dir, ".noodle", "qa", id+".md")
}

// keepsBranches reports whether the project's Noodle approves without merging
// (.noodle.toml's [review] keep_branches): then only an order's last stage, its QA, is held.
func keepsBranches(dir string) bool {
	var c struct {
		Review struct {
			KeepBranches bool `toml:"keep_branches"`
		} `toml:"review"`
	}
	_, err := toml.DecodeFile(filepath.Join(dir, ".noodle.toml"), &c)
	return err == nil && c.Review.KeepBranches
}

// maxReport keeps the card under Telegram's 4096-character message limit.
const maxReport = 3000

func reviewMessage(dir string, p pendingReview) string {
	if keepsBranches(dir) {
		return keptReviewMessage(dir, p)
	}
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

// keptReviewMessage is the card for a project that keeps branches: QA's report, and where the
// work is, since approving leaves it there.
func keptReviewMessage(dir string, p pendingReview) string {
	var b strings.Builder
	fmt.Fprintf(&b, "🔎 Order %s is built and tested, waiting for your review.\n\n", p.OrderID)
	report, err := os.ReadFile(qaReportPath(dir, p.OrderID))
	switch r := strings.TrimSpace(string(report)); {
	case err != nil || r == "":
		b.WriteString("⚠️ QA left no report for this order.")
	case len(r) > maxReport:
		b.WriteString(strings.ToValidUTF8(r[:maxReport], "") + "…\n(full report: " + qaReportPath(dir, p.OrderID) + ")")
	default:
		b.WriteString(r)
	}
	if p.WorktreeName != "" {
		wt := cmp(p.WorktreePath, filepath.Join(dir, ".worktrees", p.WorktreeName))
		fmt.Fprintf(&b, "\n\nBranch: %s\nWorktree: %s", p.WorktreeName, wt)
	}
	b.WriteString("\n\nApprove marks it done and keeps the branch: nothing is merged. Reject deletes the branch and its worktree.")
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
