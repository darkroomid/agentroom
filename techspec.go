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

func specRequestedPath(dir string) string {
	return filepath.Join(dir, ".agentroom", "specs-requested")
}

// An item's TRD and TSD are named after its feature doc, in the same folder:
// features/12-presign-put.md has features/12-presign-put.trd.md and 12-presign-put.tsd.md.
// backlog-bundle carries all three to docs/features/ (backlog_doc_files in adapters/backlog-lib).
func trdPath(doc string) string { return strings.TrimSuffix(doc, ".md") + ".trd.md" }
func tsdPath(doc string) string { return strings.TrimSuffix(doc, ".md") + ".tsd.md" }

// specWritten reports whether p's TRD and TSD exist, with something in them.
func specWritten(dir string, p itemPlan) (trd, tsd bool) {
	if p.Doc == "" {
		return false, false
	}
	has := func(path string) bool {
		raw, err := os.ReadFile(filepath.Join(dir, path))
		return err == nil && strings.TrimSpace(string(raw)) != ""
	}
	return has(trdPath(p.Doc)), has(tsdPath(p.Doc))
}

// wantsSpec: p has a doc, there is an engineer, and it hasn't been asked for p's spec yet
// (asking again after Change, since a changed plan needs its spec redone).
func (r *Room) wantsSpec(dir string, p itemPlan) bool {
	_, ok := r.cfg.Agents[specAgent]
	return ok && p.Doc != "" && !readLines(specRequestedPath(dir))[p.ID]
}

// requestSpec has the engineer write p's TRD and TSD, in the background, then calls then:
// whether the engineer managed or not, so a plan card never waits forever.
func (r *Room) requestSpec(ctx context.Context, project, dir string, p itemPlan, then func()) {
	if !readLines(specRequestedPath(dir))[p.ID] {
		if err := appendLine(specRequestedPath(dir), p.ID); err != nil {
			log.Printf("%s: record spec request %s: %v", project, p.ID, err)
		}
	}
	task := fmt.Sprintf("Write the technical requirements (TRD) and technical specification (TSD) for item #%s %q, "+
		"from its feature doc %s, into %s and %s, following the tech-spec skill below. A human approves the plan "+
		"with them, and the build follows them.\n\n%s", p.ID, p.Title, p.Doc, trdPath(p.Doc), tsdPath(p.Doc), techSpecSkill)
	r.runs.Add(1)
	go func() {
		defer r.runs.Done()
		r.runAgent(ctx, specAgent, project, 0, caller{task: task})
		then()
	}()
}

// specLine is the plan card's line about p's tech spec, "" when there's no engineer to write one.
func (r *Room) specLine(dir string, p itemPlan) string {
	if _, ok := r.cfg.Agents[specAgent]; !ok || p.Doc == "" || p.Stage == stageDone {
		return ""
	}
	mark := map[bool]string{true: "✓", false: "✗"}
	trd, tsd := specWritten(dir, p)
	if trd && tsd {
		return "📐 TRD ✓ · TSD ✓ · /plans detail " + p.ID + " sends them"
	}
	return "⚠️ TRD " + mark[trd] + " · TSD " + mark[tsd] + " · /spec " + p.ID + " asks the engineer to write them"
}

// specCmd answers /spec <id> [project]: the engineer writes, or redoes, that item's TRD and TSD.
// A plan still waiting for approval is posted again afterwards, with its buttons.
func (r *Room) specCmd(ctx context.Context, arg string, replyTo int) {
	first, rest, _ := strings.Cut(arg, " ")
	m := itemNumber.FindStringSubmatch(first)
	if m == nil {
		r.say(ctx, "Usage: /spec <id> [#project], e.g. /spec 3", replyTo)
		return
	}
	rest = strings.TrimSpace(rest)
	name, dir, ok := r.commandProject(ctx, rest, rest, replyTo)
	if !ok {
		return
	}
	if _, ok := r.cfg.Agents[specAgent]; !ok {
		r.say(ctx, "/spec needs an "+specAgent+" agent in config.yaml.", replyTo)
		return
	}
	p, found := findPlan(dir, m[1])
	switch {
	case !found:
		r.say(ctx, "📋 No item #"+m[1]+" in "+name+"'s backlog. /todos lists it.", replyTo)
		return
	case p.Stage == stageDone:
		r.say(ctx, "Item #"+p.ID+" is already built. Its plan is "+p.Doc+", with its TRD and TSD beside it.", replyTo)
		return
	case p.Doc == "":
		r.say(ctx, "Item #"+p.ID+" has no feature doc (its line has no link to a .md file).", replyTo)
		return
	}
	r.say(ctx, "🛠 Asked the "+specAgent+" for #"+p.ID+"'s TRD and TSD.", replyTo)
	wasPosted := readLines(announcedPath(dir))[p.ID]
	r.requestSpec(ctx, name, dir, p, func() {
		if !wasPosted { // not up yet: announcing posts it, once
			r.announcePlans(ctx, name)
			return
		}
		if p, found := findPlan(dir, p.ID); found && p.Stage == stageAwaiting {
			r.postPlan(ctx, name, dir, p, 0) // up already, without the spec: post it again with it
		}
	})
}
