package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/go-telegram/bot/models"
)

// A backlog item whose plan needs a human's approval before Noodle may build it. Product marks
// it in the pending backlog with #awaiting-approval; backlog-sync hides such items from Noodle,
// so nothing is scheduled (and no tokens are spent on it) until someone taps Approve.
const awaitingTag = "#awaiting-approval"

var (
	openItem = regexp.MustCompile(`^([0-9]+)\. \[ \] (.*)$`)
	mdLink   = regexp.MustCompile(`\[([^\]]*)\]\(([^)]*)\)`)
	tagWord  = regexp.MustCompile(`(^|\s)[#~][A-Za-z0-9_-]+`)
)

// itemPlan is a backlog item with the plan from its feature doc.
type itemPlan struct {
	ID, Title, Doc string   // Doc is project-relative, e.g. .agentroom/backlog/features/12-presign-put.md
	Steps          []string // the "## Plan" section of Doc, one entry per line
	Stage          backlogStage
}

func announcedPath(dir string) string { return filepath.Join(dir, ".agentroom", "plans-announced") }

func hasAwaitingTag(line string) bool {
	for _, f := range strings.Fields(line) {
		if f == awaitingTag {
			return true
		}
	}
	return false
}

// itemTitle is an item's text with links reduced to their text and #tags and ~estimates removed.
func itemTitle(text string) string {
	text = mdLink.ReplaceAllString(text, "$1")
	return strings.Join(strings.Fields(tagWord.ReplaceAllString(text, " ")), " ")
}

// pendingPlans lists pending items tagged #awaiting-approval, with each one's plan steps.
func pendingPlans(dir string) []itemPlan {
	lines, _ := readTodos(pendingTodosPath(dir))
	var out []itemPlan
	for _, l := range lines {
		if !l.Done && hasAwaitingTag(l.Text) {
			out = append(out, planOf(dir, filepath.Join(".agentroom", "backlog"), l, stageAwaiting))
		}
	}
	return out
}

// findPlan finds item id at any stage. As in /todos, an item ticked in docs/todos.md is done
// even while the pending file still lists it.
func findPlan(dir, id string) (itemPlan, bool) {
	built, _ := readTodos(builtTodosPath(dir))
	for _, l := range built {
		if l.ID == id && l.Done {
			return planOf(dir, "docs", l, stageDone), true
		}
	}
	pending, _ := readTodos(pendingTodosPath(dir))
	for _, l := range pending {
		if l.ID == id && !l.Done {
			stage := stageQueued
			if hasAwaitingTag(l.Text) {
				stage = stageAwaiting
			}
			return planOf(dir, filepath.Join(".agentroom", "backlog"), l, stage), true
		}
	}
	return itemPlan{}, false
}

// planOf reads l's feature doc. base is the project-relative folder of l's todos file, which
// the line's link is relative to.
func planOf(dir, base string, l todoLine, stage backlogStage) itemPlan {
	p := itemPlan{ID: l.ID, Title: itemTitle(l.Text), Stage: stage}
	if m := mdLink.FindStringSubmatch(l.Text); m != nil && strings.HasSuffix(m[2], ".md") {
		p.Doc = filepath.ToSlash(filepath.Join(base, m[2]))
		p.Steps = planSection(filepath.Join(dir, p.Doc))
	}
	return p
}

// planSection returns the non-empty lines under "## Plan" in a feature doc.
func planSection(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var steps []string
	in := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "## ") {
			in = strings.EqualFold(strings.TrimSpace(line[3:]), "plan")
			continue
		}
		if in && strings.TrimSpace(line) != "" {
			steps = append(steps, strings.TrimSpace(line))
		}
	}
	return steps
}

// announcePlans posts every pending plan not announced yet, with Approve / Change buttons.
// Announced IDs are recorded so each plan is posted once (until someone taps Change). A plan
// whose tech spec the engineer hasn't been asked for waits: the engineer writes it first, and
// the card goes up when it's done.
func (r *Room) announcePlans(ctx context.Context, project string) {
	dir, err := r.cfg.ProjectDir(project)
	if err != nil {
		return
	}
	r.plansMu.Lock() // runs ending together must not post one plan twice
	defer r.plansMu.Unlock()
	announced := readLines(announcedPath(dir))
	for _, p := range pendingPlans(dir) {
		switch {
		case announced[p.ID]:
		case r.wantsSpec(dir, p):
			r.requestSpec(ctx, project, dir, p, func() { r.announcePlans(ctx, project) })
		default:
			r.postPlan(ctx, project, dir, p, 0)
		}
	}
}

// planFooters ends a plan card by stage. Only a plan awaiting approval gets buttons.
var planFooters = map[backlogStage]string{
	stageAwaiting: "Approve to let Noodle build it.",
	stageQueued:   "✅ Approved: Noodle builds it on its next cycle.",
	stageDone:     "✔️ Done: built and committed.",
}

// postPlan posts p. A plan awaiting approval gets Approve / Change buttons and is recorded as
// announced; any other plan is shown as it stands, without buttons.
func (r *Room) postPlan(ctx context.Context, project, dir string, p itemPlan, replyTo int) {
	var b strings.Builder
	fmt.Fprintf(&b, "📋 Plan for #%s %s", p.ID, p.Title)
	if p.Doc != "" {
		fmt.Fprintf(&b, " (%s)", p.Doc)
	}
	if len(p.Steps) == 0 {
		b.WriteString("\n(no \"## Plan\" section in the doc)")
	}
	for _, s := range p.Steps {
		b.WriteString("\n" + s)
	}
	if line := r.specLine(dir, p); line != "" {
		b.WriteString("\n\n" + line)
	}
	b.WriteString("\n\n" + planFooters[p.Stage])
	if _, err := r.Post(ctx, "product", project, b.String(), planButtons(project, p), replyTo); err != nil {
		return // not announced; try again after the next run
	}
	if p.Stage != stageAwaiting || readLines(announcedPath(dir))[p.ID] {
		return
	}
	if err := appendLine(announcedPath(dir), p.ID); err != nil {
		log.Printf("%s: record announced plan %s: %v", project, p.ID, err)
	}
}

// planButtons are Approve / Change for a plan awaiting approval, and none for any other.
func planButtons(project string, p itemPlan) [][]models.InlineKeyboardButton {
	ok, no := "plan-ok:"+project+":"+p.ID, "plan-no:"+project+":"+p.ID
	if p.Stage != stageAwaiting || len(ok) > 64 || len(no) > 64 { // Telegram's callback data limit
		return nil
	}
	return [][]models.InlineKeyboardButton{{
		{Text: "✅ Approve plan", CallbackData: ok},
		{Text: "✏️ Change", CallbackData: no},
	}}
}

var stageNames = map[backlogStage]string{
	stageAwaiting: "waiting for approval",
	stageQueued:   "approved",
	stageDone:     "done",
}

// A feature doc is posted in pieces of at most detailPiece bytes, so the "[project] " prefix and
// the truncation note still fit one Telegram message, and in at most detailMessages messages.
const (
	detailPiece    = 3400 // under the 3500 Post splits at, so each piece stays one message
	detailMessages = 3
)

// postPlanDetail posts p's whole feature doc, formatted. The last message carries the buttons
// while p awaits approval.
func (r *Room) postPlanDetail(ctx context.Context, project, dir string, p itemPlan, replyTo int) {
	if p.Doc == "" {
		r.say(ctx, "Item #"+p.ID+" has no feature doc (its line has no link to a .md file).", replyTo)
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, p.Doc))
	if err != nil {
		r.say(ctx, "Item #"+p.ID+"'s feature doc "+p.Doc+" is missing.", replyTo)
		return
	}
	header := fmt.Sprintf("📄 #%s %s · %s\n%s\n\n", p.ID, p.Title, stageNames[p.Stage], p.Doc)
	pieces := splitMarkdown(header+strings.TrimSpace(string(raw)), detailPiece)
	if len(pieces) > detailMessages {
		pieces = pieces[:detailMessages]
		pieces[detailMessages-1] += "\n\n… truncated, full doc: " + p.Doc
	}
	for i, piece := range pieces {
		var kb [][]models.InlineKeyboardButton
		if i == len(pieces)-1 {
			kb = planButtons(project, p)
		}
		if _, err := r.Post(ctx, "product", project, piece, kb, replyTo); err != nil {
			return
		}
	}
}

var itemNumber = regexp.MustCompile(`^#?([0-9]+)$`)

// plansCmd answers /plans <id> [project] and /plans detail <id> [project]: that item's plan
// steps, or its whole feature doc, at any stage. One still waiting for approval comes with its
// buttons, so a card that scrolled away can still be approved; an approved or done one is shown
// without them. The project comes from the words after the id, so "#3" is the item, not a
// project tag.
func (r *Room) plansCmd(ctx context.Context, arg string, replyTo int) {
	first, rest, _ := strings.Cut(arg, " ")
	detail := first == "detail"
	usage := "Usage: /plans <id> [#project], e.g. /plans 3. Whole doc: /plans detail <id>"
	if detail {
		first, rest, _ = strings.Cut(strings.TrimSpace(rest), " ")
		usage = "Usage: /plans detail <id> [#project], e.g. /plans detail 3"
	}
	m := itemNumber.FindStringSubmatch(first)
	if m == nil {
		r.say(ctx, usage, replyTo)
		return
	}
	rest = strings.TrimSpace(rest)
	name, dir, ok := r.commandProject(ctx, rest, rest, replyTo)
	if !ok {
		return
	}
	p, found := findPlan(dir, m[1])
	if !found {
		r.say(ctx, "📋 No item #"+m[1]+" in "+name+"'s backlog. /todos lists it.", replyTo)
		return
	}
	if detail {
		r.postPlanDetail(ctx, name, dir, p, replyTo)
		return
	}
	r.postPlan(ctx, name, dir, p, replyTo)
}

// onPlanButton applies a plan decision. Approve removes #awaiting-approval from the item's
// line, which makes backlog-sync hand it to Noodle on the next cycle. Change keeps it held and
// re-arms the announcement, so Product's revised plan is posted again after its next run.
// It reports whether the card is settled (decided, or no longer waiting), so its buttons can go.
// Change settles it too: the revised plan gets a card of its own.
func (r *Room) onPlanButton(ctx context.Context, action, project, id, who string) bool {
	dir, err := r.cfg.ProjectDir(project)
	if err != nil {
		return false
	}
	if action == "plan-no" {
		removeLine(announcedPath(dir), id)
		removeLine(specRequestedPath(dir), id) // the changed plan gets its spec redone
		r.Post(ctx, "product", project, fmt.Sprintf("✏️ %s wants changes to plan #%s. Say what to change: /pm #%s change plan %s: …", who, id, project, id), nil, 0)
		return true
	}
	changed, err := approvePlan(dir, id)
	switch {
	case err != nil:
		r.Post(ctx, "product", project, fmt.Sprintf("❌ Couldn't approve plan #%s: %v", id, err), nil, 0)
		return false
	case !changed:
		r.Post(ctx, "product", project, fmt.Sprintf("Plan #%s isn't waiting for approval (already approved, done, or removed).", id), nil, 0)
	default:
		r.Post(ctx, "product", project, fmt.Sprintf("✅ Plan #%s approved by %s. Noodle picks it up on its next cycle.", id, who), nil, 0)
	}
	return true
}

// approvePlan removes #awaiting-approval from pending item id. It reports whether it changed
// anything, so a second tap is harmless.
func approvePlan(dir, id string) (bool, error) {
	path := pendingTodosPath(dir)
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	lines := strings.Split(string(raw), "\n")
	changed := false
	for i, line := range lines {
		if m := openItem.FindStringSubmatch(line); m != nil && m[1] == id && hasAwaitingTag(m[2]) {
			fields := strings.Fields(m[2])
			kept := fields[:0]
			for _, f := range fields {
				if f != awaitingTag {
					kept = append(kept, f)
				}
			}
			lines[i] = id + ". [ ] " + strings.Join(kept, " ")
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	return true, writeFileAtomic(path, []byte(strings.Join(lines, "\n")))
}

func readLines(path string) map[string]bool {
	raw, _ := os.ReadFile(path)
	set := map[string]bool{}
	for _, l := range strings.Fields(string(raw)) {
		set[l] = true
	}
	return set
}

func appendLine(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func removeLine(path, line string) {
	set := readLines(path)
	if !set[line] {
		return
	}
	delete(set, line)
	var b strings.Builder
	for l := range set {
		b.WriteString(l + "\n")
	}
	_ = writeFileAtomic(path, []byte(b.String()))
}
