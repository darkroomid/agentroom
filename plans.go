package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// itemPlan is a backlog item as a plan card shows it.
type itemPlan struct {
	ID, Title string
	Doc       string   // its plan.md, absolute; its trd.md and tsd.md sit beside it
	Steps     []string // the "## Plan" section of Doc, one entry per line
	Stage     backlogStage
	Projects  []string // the projects it's built in; its messages go to the first
}

func (r *Room) announcedPath() string { return filepath.Join(r.backlog().Root, "announced") }

func planOf(it Item) itemPlan {
	p := itemPlan{ID: strconv.Itoa(it.ID), Title: it.Title, Doc: it.Doc(planDoc), Stage: it.Stage("")}
	p.Steps = planSection(p.Doc)
	for _, pr := range it.Projects {
		p.Projects = append(p.Projects, pr.Name)
	}
	return p
}

// allPlans lists the items in project ("" for every project) at any stage: those waiting for
// approval first, then the approved, then the done.
func (r *Room) allPlans(project string) []itemPlan {
	items, _ := r.backlog().ListFor(project)
	var out []itemPlan
	for _, it := range items {
		out = append(out, planOf(it))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Stage < out[j].Stage })
	return out
}

// pendingPlans lists the items in project ("" for every project) whose plan awaits approval.
func (r *Room) pendingPlans(project string) []itemPlan {
	var out []itemPlan
	for _, p := range r.allPlans(project) {
		if p.Stage == stageAwaiting {
			out = append(out, p)
		}
	}
	return out
}

// findPlan finds an item at any stage, by number or by its old project number (onboarding#11).
func (r *Room) findPlan(ref string) (itemPlan, bool) {
	it, ok := r.backlog().Find(ref)
	if !ok {
		return itemPlan{}, false
	}
	return planOf(it), true
}

// postProject is the project p's messages go to.
func (p itemPlan) postProject() string {
	if len(p.Projects) == 0 {
		return "-"
	}
	return p.Projects[0]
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
func (r *Room) announcePlans(ctx context.Context) {
	r.plansMu.Lock() // runs ending together must not post one plan twice
	defer r.plansMu.Unlock()
	announced := readLines(r.announcedPath())
	for _, p := range r.pendingPlans("") {
		switch {
		case announced[p.ID]:
		case len(p.Steps) == 0: // no plan yet (an item pulled from Jira): Product writes it first
		case r.wantsSpec(p):
			r.requestSpec(ctx, p.postProject(), p, func() { r.announcePlans(ctx) })
		default:
			r.postPlan(ctx, p.postProject(), p, 0)
		}
	}
}

// planDecides reports whether a person can approve or change p. A plan with no steps is not
// one yet: Product writes it first, and approving it would send Noodle an empty item.
func planDecides(p itemPlan) bool {
	return p.Stage == stageAwaiting && len(p.Steps) > 0
}

// planFooters ends a plan card by stage. Only a plan awaiting approval gets buttons.
var planFooters = map[backlogStage]string{
	stageAwaiting:  "Approve to let Noodle build it.",
	stageQueued:    "✅ Approved: Noodle builds it on its next cycle.",
	stageDone:      "✔️ Done: built and committed.",
	stageCancelled: "🚫 Cancelled: Noodle won't build it.",
}

// postPlan posts p's card in the chat. A plan awaiting approval is recorded as announced.
// The terminal approves in its panel, so there the chat gets one line without buttons: a card
// would keep buttons that go stale once the panel settles the plan.
func (r *Room) postPlan(ctx context.Context, project string, p itemPlan, replyTo int) {
	card := r.planCard(project, p, replyTo)
	if r.cfg.Frontend == "tui" && p.Stage == stageAwaiting {
		card.Text = fmt.Sprintf("📋 Plan #%s %s waits for approval · /plans %s opens it", p.ID, p.Title, p.ID)
		card.Buttons, card.Markdown = nil, false
	}
	if _, err := r.Post(ctx, card.As, project, card.Text, card.Buttons, replyTo); err != nil {
		return // not announced; try again after the next run
	}
	if !planDecides(p) || readLines(r.announcedPath())[p.ID] {
		return
	}
	if err := appendLine(r.announcedPath(), p.ID); err != nil {
		log.Printf("%s: record announced plan %s: %v", project, p.ID, err)
	}
}

// planCard is p's card, from product. A plan awaiting approval gets Approve / Change buttons;
// any other plan is shown as it stands, without them.
func (r *Room) planCard(project string, p itemPlan, replyTo int) Post {
	var b strings.Builder
	fmt.Fprintf(&b, "📋 Plan for #%s %s (%s)", p.ID, p.Title, r.rel(p.Doc))
	if len(p.Projects) > 1 {
		fmt.Fprintf(&b, "\nBuilt in: %s", strings.Join(p.Projects, ", "))
	}
	if len(p.Steps) == 0 {
		b.WriteString("\n(no \"## Plan\" section in the doc)")
	}
	for _, s := range p.Steps {
		b.WriteString("\n" + s)
	}
	if line := r.specLine(p); line != "" {
		b.WriteString("\n\n" + line)
	}
	if len(p.Steps) == 0 && p.Stage == stageAwaiting {
		b.WriteString("\n\nNo plan yet. Product writes it before it can be approved.")
	} else {
		b.WriteString("\n\n" + planFooters[p.Stage])
	}
	buttons := append(planButtons(project, p), r.planTaps(project, p)...)
	return Post{As: "product", Project: project, Text: b.String(), Markdown: true, Buttons: buttons, ReplyTo: replyTo}
}

// addressProduct is how to send the product agent text: its command, as config.yaml sets it,
// else an @mention, else a reply, the ways route recognises.
func (r *Room) addressProduct(text string) string {
	a := r.cfg.Agents["product"]
	switch {
	case a != nil && a.Command != "":
		return "/" + a.Command + " " + text
	case a != nil && a.Handle() != "":
		return "@" + a.Handle() + " " + text
	}
	return "reply to this message with " + text
}

// planButtons are Approve / Change for a plan awaiting approval, and none for any other.
func planButtons(project string, p itemPlan) [][]Button {
	ok, no := "plan-ok:"+project+":"+p.ID, "plan-no:"+project+":"+p.ID
	if !planDecides(p) || len(ok) > 64 || len(no) > 64 { // Telegram's callback data limit
		return nil
	}
	return [][]Button{{
		{Label: "✅ Approve plan", Data: ok},
		{Label: "✏️ Change", Data: no},
	}}
}

var stageNames = map[backlogStage]string{
	stageAwaiting:  "waiting for approval",
	stageQueued:    "approved",
	stageDone:      "done",
	stageCancelled: "cancelled",
}

// A tapped section is posted in pieces of at most detailPiece bytes, so the "[project] " tag and
// the truncation note still fit one Telegram message, and in at most detailMessages messages.
const (
	detailPiece    = 3400 // under the 3500 Post splits at, so each piece stays one message
	detailMessages = 3
)

// commandItem is how a command names an item: its number, or its old project number.
var commandItem = regexp.MustCompile(`^(#?[0-9]+|[A-Za-z0-9][A-Za-z0-9._-]*#[0-9]+)$`)

// plansCmd answers /plans <item> and /plans detail <item>: that item's plan steps, or its
// plan, TRD and TSD, at any stage. One still waiting for approval comes with its buttons, so a
// card that scrolled away can still be approved. /plans [project] lists the plans waiting for
// approval. Words after the item are ignored: numbers are the workspace's, not a project's.
// In a panel an item's card is no message: neither the transcript nor the announcements count
// it, so the chat still gets its card when it's announced.
func (r *Room) plansCmd(ctx context.Context, ans answer, arg string, replyTo int) {
	first, rest, _ := strings.Cut(arg, " ")
	detail := first == "detail"
	usage := "Usage: /plans <id>, e.g. /plans 3. Whole doc: /plans detail <id>"
	if detail {
		first, _, _ = strings.Cut(strings.TrimSpace(rest), " ")
		usage = "Usage: /plans detail <id>, e.g. /plans detail 3"
	}
	if !commandItem.MatchString(first) && !detail {
		if project := strings.TrimPrefix(first, "#"); strings.TrimSpace(rest) == "" {
			if _, err := r.cfg.ProjectDir(project); first == "" || err == nil {
				name := ""
				if linked, _ := r.ui.Place(replyTo); first != "" || linked != "" {
					if name, _, _ = r.commandProject(ctx, ans, project, project, replyTo); name == "" {
						return
					}
				}
				r.waitingPlans(ctx, ans, name, replyTo)
				return
			}
		}
	}
	if !commandItem.MatchString(first) {
		ans.say(ctx, usage, replyTo)
		return
	}
	p, found := r.findPlan(first)
	switch {
	case !found:
		ans.say(ctx, "📋 No item "+first+" in the backlog. /todos lists it.", replyTo)
	case detail:
		r.postPlanDetail(ctx, ans, p.postProject(), p, replyTo)
	case ans.kind == inPanel: // the plan's card, its documents to open, then its decision
		card := r.planCard(p.postProject(), p, replyTo)
		for _, d := range itemDocs {
			if raw, err := os.ReadFile(d.path(p.Doc)); err == nil && strings.TrimSpace(string(raw)) != "" {
				card.List = append(card.List, Button{Label: d.icon + " " + d.label + " · " + r.rel(d.path(p.Doc)),
					Data: openFile + d.path(p.Doc)})
			}
		}
		ans.about("plan #"+p.ID, false).post(ctx, card)
	default:
		r.postPlan(ctx, p.postProject(), p, replyTo)
	}
}

// onPlanButton applies a plan decision. Approve removes #awaiting-approval from the item's
// line, which makes backlog-sync hand it to Noodle on the next cycle. Change keeps it held and
// re-arms the announcement, so Product's revised plan is posted again after its next run.
// It reports whether the card is settled (decided, or no longer waiting), so its buttons can go.
// Change settles it too: the revised plan gets a card of its own.
func (r *Room) onPlanButton(ctx context.Context, action, project, id, who string) bool {
	if action == "plan-no" {
		it, ok := r.backlog().Find(id)
		if !ok {
			r.Post(ctx, "product", project, fmt.Sprintf("📋 No item %s in the backlog.", id), nil, 0)
			return true
		}
		if it.Stage("") == stageDone {
			r.Post(ctx, "product", project, fmt.Sprintf("Plan #%s is already done.", id), nil, 0)
			return true
		}
		if it.Approved {
			if _, err := r.holdPlan(id); err != nil {
				r.Post(ctx, "product", project, fmt.Sprintf("❌ Couldn't hold plan #%s: %v", id, err), nil, 0)
				return false
			}
		}
		removeLine(r.announcedPath(), id)
		removeLine(r.specRequestedPath(), id) // the changed plan gets its spec redone
		r.Post(ctx, "product", project, fmt.Sprintf("✏️ %s wants changes to plan #%s. Say what to change: %s", who, id,
			r.addressProduct("#"+project+" change plan "+id+": …")), nil, 0)
		return true
	}
	changed, err := r.approvePlan(id)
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

// holdPlan clears item id's approval, so Noodle stops seeing it until it is approved again.
// It reports whether the item was approved. A commit failure still leaves it held: item.yaml says so.
func (r *Room) holdPlan(id string) (bool, error) {
	n, err := strconv.Atoi(id)
	if err != nil {
		return false, err
	}
	changed := false
	it, err := r.backlog().Update(n, func(it *Item) error {
		changed = it.Approved && it.Stage("") != stageDone
		if changed {
			it.Approved = false
		}
		return nil
	})
	if err != nil || !changed {
		return false, err
	}
	if err := r.backlog().Commit(fmt.Sprintf("backlog: hold #%d %s", it.ID, it.Title), it.Dir); err != nil {
		log.Printf("hold #%d: %v", it.ID, err)
	}
	return true, nil
}

// approvePlan approves item id's plan, so backlog sync hands it to Noodle on its next cycle,
// and commits that in the workspace repo. It reports whether it changed anything, so a second
// tap is harmless.
func (r *Room) approvePlan(id string) (bool, error) {
	n, err := strconv.Atoi(id)
	if err != nil {
		return false, err
	}
	changed := false
	it, err := r.backlog().Update(n, func(it *Item) error {
		changed = !it.Approved && it.Stage("") == stageAwaiting
		it.Approved = true
		return nil
	})
	if err != nil || !changed {
		return false, err
	}
	if err := r.backlog().Commit(fmt.Sprintf("backlog: approve #%d %s", it.ID, it.Title), it.Dir); err != nil {
		log.Printf("approve #%d: %v", it.ID, err) // approved all the same: item.yaml says so
	}
	return true, nil
}

// cancelCmd answers /cancel <id> and, with cancel false, /uncancel <id>. A cancelled item leaves
// the todos without approval, and Noodle stops seeing it; uncancelled, it is back where it was:
// awaiting approval, or queued if it was approved. Words after the item are ignored.
func (r *Room) cancelCmd(ctx context.Context, arg string, cancel bool, replyTo int) {
	verb := map[bool]string{true: "cancel", false: "uncancel"}[cancel]
	first, _, _ := strings.Cut(arg, " ")
	if !commandItem.MatchString(first) {
		r.say(ctx, "Usage: /"+verb+" <id>, e.g. /"+verb+" 3", replyTo)
		return
	}
	it, ok := r.backlog().Find(first)
	if !ok {
		r.say(ctx, "📋 No item "+first+" in the backlog. /todos lists it.", replyTo)
		return
	}
	it, changed, err := r.setCancelled(it.ID, cancel)
	switch {
	case err != nil:
		r.say(ctx, fmt.Sprintf("❌ Couldn't %s #%d: %v", verb, it.ID, err), replyTo)
	case !changed:
		r.say(ctx, fmt.Sprintf("#%d %s is %s: nothing to %s.", it.ID, it.Title, stageNames[it.Stage("")], verb), replyTo)
	case cancel:
		r.say(ctx, fmt.Sprintf("🚫 Cancelled #%d %s. Noodle won't build it. /uncancel %d brings it back.", it.ID, it.Title, it.ID), replyTo)
	default:
		r.say(ctx, fmt.Sprintf("↩️ #%d %s is back, %s.", it.ID, it.Title, stageNames[it.Stage("")]), replyTo)
	}
}

// setCancelled cancels item id, or uncancels it, and commits that in the workspace repo. It
// reports whether it changed anything: only an open item cancels, only a cancelled one comes back.
func (r *Room) setCancelled(id int, cancel bool) (Item, bool, error) {
	changed := false
	it, err := r.backlog().Update(id, func(it *Item) error {
		if cancel {
			changed = it.Stage("").open()
		} else {
			changed = it.Stage("") == stageCancelled
		}
		if changed {
			it.Cancelled = cancel
		}
		return nil
	})
	if err != nil || !changed {
		return it, false, err
	}
	verb := map[bool]string{true: "cancel", false: "uncancel"}[cancel]
	if err := r.backlog().Commit(fmt.Sprintf("backlog: %s #%d %s", verb, it.ID, it.Title), it.Dir); err != nil {
		log.Printf("%s #%d: %v", verb, it.ID, err) // changed all the same: item.yaml says so
	}
	return it, true, nil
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
