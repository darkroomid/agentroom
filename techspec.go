package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// Before a plan goes up for approval, the engineer writes its technical requirements (TRD) and
// technical specification (TSD), each its own file beside the item's feature doc, so the human
// approves the design along with the plan and the build follows it. The method is the tech-spec skill, built into
// agentroom and sent with the task: the chat agents don't load the workspace's shared skills.

//go:embed skills/tech-spec/SKILL.md
var techSpecSkill string

// specAgent writes tech specs. Without it in config.yaml, plans go up without one.
const specAgent = "engineer"

func (r *Room) specRequestedPath() string { return filepath.Join(r.backlog().Root, "specs-requested") }

// An item's TRD and TSD sit beside its plan.md, in the item's folder.
func trdPath(plan string) string { return filepath.Join(filepath.Dir(plan), trdDoc) }
func tsdPath(plan string) string { return filepath.Join(filepath.Dir(plan), tsdDoc) }

// specWritten reports whether p's TRD and TSD exist, with something in them.
func specWritten(p itemPlan) (trd, tsd bool) {
	if p.Doc == "" {
		return false, false
	}
	has := func(path string) bool {
		raw, err := os.ReadFile(path)
		return err == nil && strings.TrimSpace(string(raw)) != ""
	}
	return has(trdPath(p.Doc)), has(tsdPath(p.Doc))
}

// wantsSpec: p has a doc, there is an engineer, and it hasn't been asked for p's spec yet
// (asking again after Change, since a changed plan needs its spec redone).
func (r *Room) wantsSpec(p itemPlan) bool {
	_, ok := r.cfg.Agents[specAgent]
	return ok && p.Doc != "" && !readLines(r.specRequestedPath())[p.ID]
}

// requestSpec has the engineer write p's TRD and TSD, in the background, then calls then:
// whether the engineer managed or not, so a plan card never waits forever.
func (r *Room) requestSpec(ctx context.Context, project string, p itemPlan, then func()) {
	if !readLines(r.specRequestedPath())[p.ID] {
		if err := appendLine(r.specRequestedPath(), p.ID); err != nil {
			log.Printf("%s: record spec request %s: %v", project, p.ID, err)
		}
	}
	task := fmt.Sprintf("Write the technical requirements (TRD) and technical specification (TSD) for item #%s %q, "+
		"from its plan %s, into %s and %s, following the tech-spec skill below. A human approves the plan "+
		"with them, and the build follows them.\n\n%s", p.ID, p.Title, p.Doc, trdPath(p.Doc), tsdPath(p.Doc), techSpecSkill)
	r.runs.Add(1)
	go func() {
		defer r.runs.Done()
		r.runAgent(ctx, specAgent, Chat{Name: project}, 0, caller{task: task})
		then()
	}()
}

// specLine is the plan card's line about p's tech spec, "" when there's no engineer to write one.
func (r *Room) specLine(p itemPlan) string {
	if _, ok := r.cfg.Agents[specAgent]; !ok || p.Doc == "" || !p.Stage.open() {
		return ""
	}
	mark := map[bool]string{true: "✓", false: "✗"}
	trd, tsd := specWritten(p)
	if trd && tsd {
		return "📐 TRD ✓ · TSD ✓ · /plans detail " + p.ID + " sends them"
	}
	return "⚠️ TRD " + mark[trd] + " · TSD " + mark[tsd] + " · /spec " + p.ID + " asks the engineer to write them"
}

// specCmd answers /spec <id> [project]: the engineer writes, or redoes, that item's TRD and TSD.
// A plan still waiting for approval is posted again afterwards, with its buttons.
func (r *Room) specCmd(ctx context.Context, arg string, replyTo int) {
	first, _, _ := strings.Cut(arg, " ")
	if !commandItem.MatchString(first) {
		r.say(ctx, "Usage: /spec <id>, e.g. /spec 3", replyTo)
		return
	}
	if _, ok := r.cfg.Agents[specAgent]; !ok {
		r.say(ctx, "/spec needs an "+specAgent+" agent in config.yaml.", replyTo)
		return
	}
	p, found := r.findPlan(first)
	switch {
	case !found:
		r.say(ctx, "📋 No item "+first+" in the backlog. /todos lists it.", replyTo)
		return
	case p.Stage == stageDone:
		r.say(ctx, "Item #"+p.ID+" is already built. Its plan, TRD and TSD are in "+r.rel(filepath.Dir(p.Doc))+".", replyTo)
		return
	case p.Stage == stageCancelled:
		r.say(ctx, "Item #"+p.ID+" is cancelled: it won't be built.", replyTo)
		return
	}
	name := p.postProject()
	r.say(ctx, "🛠 Asked the "+specAgent+" for #"+p.ID+"'s TRD and TSD.", replyTo)
	wasPosted := readLines(r.announcedPath())[p.ID]
	r.requestSpec(ctx, name, p, func() {
		if !wasPosted { // not up yet: announcing posts it, once
			r.announcePlans(ctx)
			return
		}
		if p, found := r.findPlan(p.ID); found && p.Stage == stageAwaiting {
			r.postPlan(ctx, name, p, 0) // up already, without the spec: post it again with it
		}
	})
}
