package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// A routine is a job an agent runs on a schedule or when something happens. The human owns
// .agentroom/routines.yaml. Last run, last result and events already seen live in
// .agentroom/routines-state.json. One writer updates that file, under routineMu.

const (
	routineUsage = "Usage: /routine add <name> <agent> [#room] <cron five fields | noodle finished|failed [stage] | github <branch>> -- <prompt>"
	routineSkip  = "skipped, the previous run is still going"
)

var routineNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,24}$`)

type routine struct {
	Name    string
	Agent   string
	Room    string
	Prompt  string
	Paused  bool
	Trigger routineTrigger
}

type routineTrigger struct {
	Cron    string
	Event   string // github or noodle
	Branch  string
	When    string // finished or failed
	Stage   string
	Project string
}

type routineFile struct {
	Timezone string         `yaml:"timezone"`
	Routines []routineEntry `yaml:"routines"`
}

type routineEntry struct {
	Name    string         `yaml:"name"`
	Agent   string         `yaml:"agent"`
	Room    string         `yaml:"room"`
	Prompt  string         `yaml:"prompt"`
	Paused  bool           `yaml:"paused"`
	Trigger routineTrigger `yaml:"trigger"`
}

func (t *routineTrigger) UnmarshalYAML(n *yaml.Node) error {
	var raw struct {
		Cron    string `yaml:"cron"`
		Event   string `yaml:"event"`
		Branch  string `yaml:"branch"`
		When    string `yaml:"when"`
		Stage   string `yaml:"stage"`
		Project string `yaml:"project"`
	}
	if err := n.Decode(&raw); err != nil {
		return err
	}
	*t = routineTrigger{Cron: raw.Cron, Event: raw.Event, Branch: raw.Branch, When: raw.When, Stage: raw.Stage, Project: raw.Project}
	return nil
}

type routineDoc struct {
	list []routine
	loc  *time.Location
}

type routineStamp struct {
	Since  time.Time `json:"since,omitempty"`
	At     time.Time `json:"at,omitempty"`
	Result string    `json:"result,omitempty"`
}

type ghIDs struct {
	IDs []string `json:"ids"`
}

type routineState struct {
	Routine map[string]routineStamp `json:"routine,omitempty"`
	Noodle  map[string]string       `json:"noodle,omitempty"`
	GitHub  map[string]*ghIDs       `json:"github,omitempty"`
}

// routineJob is one launch. at is the clock time of a scheduled run, zero for Run now.
type routineJob struct {
	rt   routine
	task string
	at   time.Time
}

type noodleStage struct {
	Key, Project, Order, Stage, Status string
}

type ghCheck struct{ id, name string }

type ghPoll struct {
	checks []ghCheck
	err    error
}

func (r *Room) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *Room) routinesPath() string {
	return filepath.Join(r.cfg.WorkspaceRoot, ".agentroom", "routines.yaml")
}

func (r *Room) routineStatePath() string {
	return filepath.Join(r.cfg.WorkspaceRoot, ".agentroom", "routines-state.json")
}

func (r *Room) routinesOnSchedule(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.tickRoutines(ctx)
		}
	}
}

// tickRoutines runs one pass at clock(): due cron jobs, and Noodle or GitHub changes since
// the last pass. A routine still running is skipped, not queued behind itself.
func (r *Room) tickRoutines(ctx context.Context) {
	doc, err := r.loadRoutines()
	if err != nil {
		r.reportRoutineFile(ctx, err)
		return
	}
	r.routineMu.Lock()
	r.routineTold = ""
	r.routineMu.Unlock()
	stages := readNoodleStages(r.cfg)
	polls := r.pollGitHub(ctx, doc.list)
	now := r.clock()
	r.routineMu.Lock()
	st := r.loadState()
	var jobs []routineJob
	r.planCron(doc, st, now, &jobs)
	r.planNoodle(doc, st, stages, &jobs)
	r.planGitHub(doc, st, polls, &jobs)
	if err := r.saveState(st); err != nil {
		log.Printf("routines: save state: %v", err)
	}
	r.routineMu.Unlock()
	r.startJobs(ctx, jobs)
}

func (r *Room) reportRoutineFile(ctx context.Context, err error) {
	msg := "❌ " + err.Error()
	r.routineMu.Lock()
	if r.routineTold == msg {
		r.routineMu.Unlock()
		return
	}
	r.routineTold = msg
	r.routineMu.Unlock()
	log.Printf("routines: %v", err)
	r.ui.Post(ctx, Post{Text: msg})
}

func (r *Room) planCron(doc routineDoc, st *routineState, now time.Time, jobs *[]routineJob) {
	for _, rt := range doc.list {
		if rt.Trigger.Cron == "" {
			continue
		}
		stamp := st.touch(rt.Name, now)
		if rt.Paused || !cronDue(rt.Trigger.Cron, stamp, now, doc.loc) {
			continue
		}
		if r.routineRunning[rt.Name] {
			st.noteSkip(rt.Name)
			continue
		}
		r.markRunning(rt.Name)
		*jobs = append(*jobs, routineJob{rt: rt, task: rt.Prompt, at: now})
	}
}

func (r *Room) planNoodle(doc routineDoc, st *routineState, stages []noodleStage, jobs *[]routineJob) {
	if st.Noodle == nil {
		st.Noodle = map[string]string{}
	}
	launched := map[string]bool{}
	for _, s := range stages {
		prev, seen := st.Noodle[s.Key]
		st.Noodle[s.Key] = s.Status // the change is seen once, even when a run is skipped
		if !seen || prev == s.Status {
			continue
		}
		for _, rt := range doc.list {
			if !rt.matchesNoodle(s) || rt.Paused {
				continue
			}
			if r.routineRunning[rt.Name] || launched[rt.Name] {
				if !launched[rt.Name] {
					st.noteSkip(rt.Name)
				}
				continue
			}
			r.markRunning(rt.Name)
			launched[rt.Name] = true
			*jobs = append(*jobs, routineJob{rt: rt, task: noodleTask(rt, s)})
		}
	}
}

func (r *Room) planGitHub(doc routineDoc, st *routineState, polls map[string]ghPoll, jobs *[]routineJob) {
	if st.GitHub == nil {
		st.GitHub = map[string]*ghIDs{}
	}
	launched := map[string]bool{}
	byKey := map[string][]routine{}
	for _, rt := range doc.list {
		if rt.Trigger.Event != "github" || rt.Trigger.Branch == "" {
			continue
		}
		byKey[rt.Room+"/"+rt.Trigger.Branch] = append(byKey[rt.Room+"/"+rt.Trigger.Branch], rt)
	}
	for key, rts := range byKey {
		poll, ok := polls[key]
		if !ok || poll.err != nil {
			continue
		}
		if st.GitHub[key] == nil {
			ids := idsOf(poll.checks)
			if ids == nil {
				ids = []string{}
			}
			st.GitHub[key] = &ghIDs{IDs: ids} // the first poll records ids and does not fire
			continue
		}
		fresh := unseen(st.GitHub[key].IDs, poll.checks)
		ack := stillThere(st.GitHub[key].IDs, poll.checks)
		for _, c := range fresh {
			for _, rt := range rts {
				if rt.Paused {
					continue
				}
				if r.routineRunning[rt.Name] || launched[rt.Name] {
					if !launched[rt.Name] {
						st.noteSkip(rt.Name)
					}
					continue
				}
				r.markRunning(rt.Name)
				launched[rt.Name] = true
				*jobs = append(*jobs, routineJob{rt: rt, task: rt.Prompt + "\nbranch " + rt.Trigger.Branch + " check " + c.name})
			}
			ack = append(ack, c.id) // seen once, even when the routine was already running
		}
		st.GitHub[key] = &ghIDs{IDs: ack}
	}
}

func (r *Room) markRunning(name string) {
	if r.routineRunning == nil {
		r.routineRunning = map[string]bool{}
	}
	r.routineRunning[name] = true
}

func (st *routineState) touch(name string, now time.Time) routineStamp {
	if st.Routine == nil {
		st.Routine = map[string]routineStamp{}
	}
	s := st.Routine[name]
	if s.Since.IsZero() && s.At.IsZero() {
		s.Since = now // a routine just seen waits for a later slot
		st.Routine[name] = s
	}
	return s
}

func (st *routineState) noteSkip(name string) {
	if st.Routine == nil {
		st.Routine = map[string]routineStamp{}
	}
	s := st.Routine[name]
	s.Result = routineSkip
	st.Routine[name] = s
}

func (rt routine) matchesNoodle(s noodleStage) bool {
	if rt.Trigger.Event != "noodle" {
		return false
	}
	if rt.Trigger.Project != "" && rt.Trigger.Project != s.Project {
		return false
	}
	if rt.Trigger.Stage != "" && rt.Trigger.Stage != s.Stage {
		return false
	}
	switch s.Status {
	case "completed":
		return rt.Trigger.When == "finished"
	case "failed":
		return rt.Trigger.When == "failed"
	default:
		return false
	}
}

func noodleTask(rt routine, s noodleStage) string {
	what := "finished"
	if s.Status == "failed" {
		what = "failed"
	}
	return rt.Prompt + "\n" + s.Project + " order " + s.Order + " stage " + s.Stage + " " + what
}

func (r *Room) startJobs(ctx context.Context, jobs []routineJob) {
	for _, j := range jobs {
		r.runs.Add(1)
		go func(j routineJob) {
			defer r.runs.Done()
			line := r.execRoutine(ctx, j.rt, j.task)
			r.finishRoutine(j, line)
		}(j)
	}
}

func (r *Room) execRoutine(ctx context.Context, rt routine, task string) string {
	if r.cfg.Agents[rt.Agent] == nil {
		line := "❌ routine " + rt.Name + ": no agent " + rt.Agent
		r.ui.Post(ctx, Post{Project: rt.Room, Text: line})
		return line
	}
	line, err := r.runAgent(ctx, rt.Agent, parseChat(rt.Room), 0, caller{task: task, routine: rt.Name})
	if line != "" {
		return line
	}
	if err != nil {
		return "❌ routine " + rt.Name + ": " + strings.Join(strings.Fields(err.Error()), " ")
	}
	return "🔁 " + rt.Name
}

func (r *Room) finishRoutine(j routineJob, result string) {
	r.routineMu.Lock()
	defer r.routineMu.Unlock()
	delete(r.routineRunning, j.rt.Name)
	st := r.loadState()
	if st.Routine == nil {
		st.Routine = map[string]routineStamp{}
	}
	s := st.Routine[j.rt.Name]
	s.Result = result
	if !j.at.IsZero() && (s.At.IsZero() || j.at.After(s.At)) {
		s.At = j.at
	}
	st.Routine[j.rt.Name] = s
	if err := r.saveState(st); err != nil {
		log.Printf("routines: save state: %v", err)
	}
}

func (r *Room) launchNow(ctx context.Context, rt routine) {
	r.routineMu.Lock()
	if r.routineRunning[rt.Name] {
		st := r.loadState()
		st.noteSkip(rt.Name)
		_ = r.saveState(st)
		r.routineMu.Unlock()
		return
	}
	r.markRunning(rt.Name)
	r.routineMu.Unlock()
	r.startJobs(ctx, []routineJob{{rt: rt, task: rt.Prompt}})
}

// --- cron ---

type cronSpec struct {
	min, hour, dom, mon, dow cronField
}

type cronField struct {
	any bool
	set [60]bool
}

func (f cronField) has(v int) bool {
	if f.any {
		return true
	}
	return v >= 0 && v < len(f.set) && f.set[v]
}

func (c cronSpec) matches(t time.Time) bool {
	domOK, dowOK := c.dom.has(t.Day()), c.dow.has(int(t.Weekday()))
	dayOK := domOK && dowOK
	if !c.dom.any && !c.dow.any { // standard cron: either day field may match
		dayOK = domOK || dowOK
	}
	return c.min.has(t.Minute()) && c.hour.has(t.Hour()) && c.mon.has(int(t.Month())) && dayOK
}

func parseCron(expr string) (cronSpec, error) {
	f := strings.Fields(expr)
	if len(f) != 5 {
		return cronSpec{}, errors.New("cron needs five fields")
	}
	var c cronSpec
	var err error
	if c.min, err = parseCronField(f[0], 0, 59, false); err != nil {
		return cronSpec{}, err
	}
	if c.hour, err = parseCronField(f[1], 0, 23, false); err != nil {
		return cronSpec{}, err
	}
	if c.dom, err = parseCronField(f[2], 1, 31, false); err != nil {
		return cronSpec{}, err
	}
	if c.mon, err = parseCronField(f[3], 1, 12, false); err != nil {
		return cronSpec{}, err
	}
	if c.dow, err = parseCronField(f[4], 0, 7, true); err != nil {
		return cronSpec{}, err
	}
	return c, nil
}

func parseCronField(s string, min, max int, sunday7 bool) (cronField, error) {
	if s == "*" {
		return cronField{any: true}, nil
	}
	var f cronField
	for _, part := range strings.Split(s, ",") {
		if part == "" {
			return cronField{}, errors.New("empty cron field")
		}
		step := 1
		body := part
		if b, st, ok := strings.Cut(part, "/"); ok {
			body = b
			n, err := strconv.Atoi(st)
			if err != nil || n < 1 {
				return cronField{}, errors.New("bad cron step")
			}
			step = n
		}
		lo, hi := min, max
		switch {
		case body == "*":
		case strings.Contains(body, "-"):
			a, b, _ := strings.Cut(body, "-")
			var err error
			if lo, err = strconv.Atoi(a); err != nil {
				return cronField{}, errors.New("bad cron range")
			}
			if hi, err = strconv.Atoi(b); err != nil {
				return cronField{}, errors.New("bad cron range")
			}
			if lo < min || hi > max || lo > hi {
				return cronField{}, errors.New("cron value out of range")
			}
		default:
			n, err := strconv.Atoi(body)
			if err != nil || n < min || n > max {
				return cronField{}, errors.New("cron value out of range")
			}
			lo, hi = n, n
		}
		for v := lo; v <= hi; v += step {
			n := v
			if sunday7 && n == 7 {
				n = 0
			}
			if n < 0 || n >= len(f.set) {
				return cronField{}, errors.New("cron value out of range")
			}
			f.set[n] = true
		}
	}
	return f, nil
}

// nextCron is the soonest match strictly after t, in loc. The zero time means none in two years.
func nextCron(spec cronSpec, after time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	t := after.In(loc).Truncate(time.Minute).Add(time.Minute)
	end := t.AddDate(2, 0, 0)
	for t.Before(end) {
		if spec.matches(t) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

func cronDue(expr string, s routineStamp, now time.Time, loc *time.Location) bool {
	spec, err := parseCron(expr)
	if err != nil {
		return false
	}
	anchor := s.At
	if anchor.IsZero() {
		anchor = s.Since
	}
	if anchor.IsZero() {
		return false
	}
	next := nextCron(spec, anchor, loc)
	return !next.IsZero() && !next.After(now.In(loc))
}

// --- files ---

func (r *Room) loadRoutines() (routineDoc, error) {
	list, loc, err := readRoutineFile(r.routinesPath())
	if err != nil {
		return routineDoc{}, err
	}
	if loc == nil {
		loc = time.Local
	}
	return routineDoc{list: list, loc: loc}, nil
}

func readRoutineFile(path string) ([]routine, *time.Location, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, time.Local, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var file routineFile
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return nil, nil, fmt.Errorf(".agentroom/routines.yaml: %v", err)
	}
	loc := time.Local
	if file.Timezone != "" {
		loc, err = time.LoadLocation(file.Timezone)
		if err != nil {
			return nil, nil, fmt.Errorf("the timezone in .agentroom/routines.yaml is bad: %s", file.Timezone)
		}
	}
	var list []routine
	seen := map[string]bool{}
	for _, e := range file.Routines {
		rt, ok := e.normalize()
		if !ok {
			log.Printf("routines: skipping %q", e.Name)
			continue
		}
		if seen[rt.Name] {
			log.Printf("routines: duplicate %s", rt.Name)
			continue
		}
		seen[rt.Name] = true
		list = append(list, rt)
	}
	return list, loc, nil
}

func (e routineEntry) normalize() (routine, bool) {
	rt := routine{
		Name: e.Name, Agent: e.Agent, Room: e.Room, Prompt: strings.TrimSpace(e.Prompt),
		Paused: e.Paused, Trigger: e.Trigger,
	}
	if !routineNameRE.MatchString(rt.Name) || rt.Agent == "" || rt.Room == "" || rt.Prompt == "" {
		return routine{}, false
	}
	switch {
	case rt.Trigger.Cron != "" && rt.Trigger.Event == "":
		if _, err := parseCron(rt.Trigger.Cron); err != nil {
			return routine{}, false
		}
	case rt.Trigger.Event == "github" && rt.Trigger.Cron == "":
		if rt.Trigger.Branch == "" {
			return routine{}, false
		}
	case rt.Trigger.Event == "noodle" && rt.Trigger.Cron == "":
		if rt.Trigger.When != "finished" && rt.Trigger.When != "failed" {
			return routine{}, false
		}
	default:
		return routine{}, false
	}
	return rt, true
}

func (r *Room) loadState() *routineState {
	st := &routineState{}
	raw, err := os.ReadFile(r.routineStatePath())
	if err != nil {
		return st
	}
	if err := json.Unmarshal(raw, st); err != nil {
		log.Printf("routines: state: %v", err)
		return &routineState{}
	}
	return st
}

func (r *Room) saveState(st *routineState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(r.routineStatePath(), append(raw, '\n'))
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

func (r *Room) armRoutine(name string) {
	r.routineMu.Lock()
	defer r.routineMu.Unlock()
	st := r.loadState()
	if st.Routine == nil {
		st.Routine = map[string]routineStamp{}
	}
	s := st.Routine[name]
	if s.Since.IsZero() {
		s.Since = r.clock()
		st.Routine[name] = s
		if err := r.saveState(st); err != nil {
			log.Printf("routines: save state: %v", err)
		}
	}
}

// editRoutines rewrites the yaml through a temp file, changing only what fn changes in the tree.
func editRoutines(path string, fn func(root *yaml.Node) error) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return errors.New(".agentroom/routines.yaml has no routines")
	}
	root := doc.Content[0]
	if err := fn(root); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return err
	}
	_ = enc.Close()
	return writeAtomic(path, buf.Bytes())
}

func mapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func findRoutineNode(seq *yaml.Node, name string) *yaml.Node {
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return nil
	}
	for _, item := range seq.Content {
		if v := mapValue(item, "name"); v != nil && v.Value == name {
			return item
		}
	}
	return nil
}

func setBool(item *yaml.Node, key string, v bool) {
	val := "false"
	if v {
		val = "true"
	}
	if cur := mapValue(item, key); cur != nil {
		cur.Kind = yaml.ScalarNode
		cur.Tag = "!!bool"
		cur.Value = val
		return
	}
	item.Content = append(item.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: val},
	)
}

func (r *Room) setPaused(name string, paused bool) error {
	err := editRoutines(r.routinesPath(), func(root *yaml.Node) error {
		item := findRoutineNode(mapValue(root, "routines"), name)
		if item == nil {
			return fmt.Errorf("No routine named %s.", name)
		}
		setBool(item, "paused", paused)
		return nil
	})
	if os.IsNotExist(err) {
		return fmt.Errorf("No routine named %s.", name)
	}
	return err
}

func (r *Room) deleteRoutineFile(name string) error {
	err := editRoutines(r.routinesPath(), func(root *yaml.Node) error {
		seq := mapValue(root, "routines")
		if seq == nil || seq.Kind != yaml.SequenceNode {
			return fmt.Errorf("No routine named %s.", name)
		}
		for i, item := range seq.Content {
			if v := mapValue(item, "name"); v != nil && v.Value == name {
				seq.Content = append(seq.Content[:i], seq.Content[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("No routine named %s.", name)
	})
	if os.IsNotExist(err) {
		return fmt.Errorf("No routine named %s.", name)
	}
	return err
}

func (r *Room) appendRoutine(rt routine) error {
	path := r.routinesPath()
	if _, err := os.Stat(path); os.IsNotExist(err) {
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		root := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "routines"},
			{Kind: yaml.SequenceNode, Content: []*yaml.Node{routineYAML(rt)}},
		}}
		if err := enc.Encode(root); err != nil {
			return err
		}
		_ = enc.Close()
		return writeAtomic(path, buf.Bytes())
	}
	return editRoutines(path, func(root *yaml.Node) error {
		seq := mapValue(root, "routines")
		if seq == nil {
			root.Content = append(root.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Value: "routines"},
				&yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{routineYAML(rt)}},
			)
			return nil
		}
		if seq.Kind != yaml.SequenceNode {
			return errors.New(".agentroom/routines.yaml: routines is not a list")
		}
		if findRoutineNode(seq, rt.Name) != nil {
			return fmt.Errorf("A routine named %s already exists.", rt.Name)
		}
		seq.Content = append(seq.Content, routineYAML(rt))
		return nil
	})
}

func routineYAML(rt routine) *yaml.Node {
	trig := &yaml.Node{Kind: yaml.MappingNode}
	switch {
	case rt.Trigger.Cron != "":
		trig.Content = []*yaml.Node{scalar("cron", false), scalar(rt.Trigger.Cron, true)}
	case rt.Trigger.Event == "github":
		trig.Content = []*yaml.Node{
			scalar("event", false), scalar("github", false),
			scalar("branch", false), scalar(rt.Trigger.Branch, true),
		}
	default:
		trig.Content = []*yaml.Node{
			scalar("event", false), scalar("noodle", false),
			scalar("when", false), scalar(rt.Trigger.When, false),
		}
		if rt.Trigger.Stage != "" {
			trig.Content = append(trig.Content, scalar("stage", false), scalar(rt.Trigger.Stage, true))
		}
		if rt.Trigger.Project != "" {
			trig.Content = append(trig.Content, scalar("project", false), scalar(rt.Trigger.Project, true))
		}
	}
	paused := "false"
	if rt.Paused {
		paused = "true"
	}
	return &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		scalar("name", false), scalar(rt.Name, false),
		scalar("agent", false), scalar(rt.Agent, false),
		scalar("room", false), scalar(rt.Room, true),
		scalar("prompt", false), scalar(rt.Prompt, true),
		scalar("paused", false), {Kind: yaml.ScalarNode, Tag: "!!bool", Value: paused},
		scalar("trigger", false), trig,
	}}
}

func scalar(v string, quote bool) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Value: v}
	if quote {
		n.Style = yaml.DoubleQuotedStyle
	}
	return n
}

// --- events ---

func readNoodleStages(cfg *Config) []noodleStage {
	var out []noodleStage
	for _, project := range cfg.Projects() {
		dir, err := cfg.ProjectDir(project)
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, ".noodle", "orders.json"))
		if err != nil {
			if !os.IsNotExist(err) {
				log.Printf("routines: %s orders: %v", project, err)
			}
			continue
		}
		var doc struct {
			Orders []struct {
				ID     string `json:"id"`
				Stages []struct {
					TaskKey string `json:"task_key"`
					Status  string `json:"status"`
				} `json:"stages"`
			} `json:"orders"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			log.Printf("routines: %s orders: %v", project, err)
			continue
		}
		for _, o := range doc.Orders {
			for _, s := range o.Stages {
				if o.ID == "" || s.TaskKey == "" {
					continue
				}
				out = append(out, noodleStage{
					Key:     project + "/" + o.ID + "/" + s.TaskKey,
					Project: project, Order: o.ID, Stage: s.TaskKey, Status: s.Status,
				})
			}
		}
	}
	return out
}

func (r *Room) pollGitHub(ctx context.Context, list []routine) map[string]ghPoll {
	out := map[string]ghPoll{}
	for _, rt := range list {
		if rt.Trigger.Event != "github" {
			continue
		}
		key := rt.Room + "/" + rt.Trigger.Branch
		if _, done := out[key]; done {
			continue
		}
		dir, err := r.cfg.ProjectDir(rt.Room)
		if err != nil {
			log.Printf("routines: gh %s: %v", rt.Room, err)
			out[key] = ghPoll{err: err}
			continue
		}
		checks, err := r.ghFailures(ctx, dir, rt.Trigger.Branch)
		if err != nil {
			log.Printf("routines: gh %s: %v", rt.Room, err)
			out[key] = ghPoll{err: err}
			continue
		}
		out[key] = ghPoll{checks: checks}
	}
	return out
}

func (r *Room) runGH(ctx context.Context, dir string, args ...string) (string, error) {
	if r.gh != nil {
		return r.gh(ctx, dir, args...)
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return "", fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
		}
		return "", err
	}
	return string(out), nil
}

func (r *Room) ghFailures(ctx context.Context, dir, branch string) ([]ghCheck, error) {
	owner, err := r.runGH(ctx, dir, "repo", "view", "--json", "nameWithOwner", "-q", ".nameWithOwner")
	if err != nil {
		return nil, err
	}
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return nil, errors.New("gh repo view returned no name")
	}
	raw, err := r.runGH(ctx, dir, "api", "--jq",
		`.check_runs[] | select(.conclusion=="failure") | "\(.id) \(.name)"`,
		"repos/"+owner+"/commits/"+branch+"/check-runs")
	if err != nil {
		return nil, err
	}
	var checks []ghCheck
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		id, name, ok := strings.Cut(line, " ")
		if !ok || id == "" {
			continue
		}
		checks = append(checks, ghCheck{id: id, name: strings.TrimSpace(name)})
	}
	return checks, nil
}

func idsOf(checks []ghCheck) []string {
	ids := make([]string, 0, len(checks))
	for _, c := range checks {
		ids = append(ids, c.id)
	}
	return ids
}

func unseen(prev []string, checks []ghCheck) []ghCheck {
	have := map[string]bool{}
	for _, id := range prev {
		have[id] = true
	}
	var out []ghCheck
	for _, c := range checks {
		if !have[c.id] {
			out = append(out, c)
		}
	}
	return out
}

func stillThere(prev []string, checks []ghCheck) []string {
	cur := map[string]bool{}
	for _, c := range checks {
		cur[c.id] = true
	}
	var out []string
	for _, id := range prev {
		if cur[id] {
			out = append(out, id)
		}
	}
	return out
}

// --- commands ---

func (r *Room) routinesCmd(ctx context.Context, ans answer, replyTo int) {
	doc, err := r.loadRoutines()
	if err != nil {
		ans.say(ctx, "❌ "+err.Error(), replyTo)
		return
	}
	if len(doc.list) == 0 {
		ans.about("routines", false).say(ctx, "No routines.\n"+routineUsage, replyTo)
		return
	}
	r.routineMu.Lock()
	st := r.loadState()
	r.routineMu.Unlock()
	now := r.clock()
	var texts []string
	var parts []PanelPart
	var rows [][]Button
	for _, rt := range doc.list {
		s := st.Routine[rt.Name]
		text := fmt.Sprintf("%s · %s · %s · %s\nnext %s", rt.Name, rt.Agent, rt.Room, rt.triggerText(), rt.nextText(s, now, doc.loc))
		if rt.Paused {
			text += " · paused"
		}
		last := s.Result
		if last == "" {
			last = "none"
		}
		text += "\nlast: " + last
		var row []Button
		named := func(label, token string) {
			if btn, ok := tap(rt.Name+" · "+label, "-", token+"."+rt.Name); ok {
				row = append(row, btn)
			}
		}
		if rt.Paused {
			named("▶️ Resume", "rresume")
		} else {
			named("⏸ Pause", "rpause")
		}
		named("🔁 Run now", "rrun")
		named("🗑 Delete", "rdel")
		texts = append(texts, text)
		parts = append(parts, PanelPart{Text: text, Buttons: row})
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	ans.about("routines", false).post(ctx, Post{
		Text: strings.Join(texts, "\n\n"), Buttons: rows, Parts: parts, ReplyTo: replyTo,
	})
}

func (rt routine) triggerText() string {
	switch {
	case rt.Trigger.Cron != "":
		return rt.Trigger.Cron
	case rt.Trigger.Event == "github":
		return "github " + rt.Trigger.Branch
	default:
		s := "noodle " + rt.Trigger.When
		if rt.Trigger.Stage != "" {
			s += " " + rt.Trigger.Stage
		}
		return s
	}
}

func (rt routine) nextText(s routineStamp, now time.Time, loc *time.Location) string {
	if rt.Trigger.Cron != "" {
		spec, err := parseCron(rt.Trigger.Cron)
		if err != nil {
			return "bad cron"
		}
		anchor := s.At
		if anchor.IsZero() {
			anchor = s.Since
		}
		if anchor.IsZero() {
			anchor = now
		}
		next := nextCron(spec, anchor, loc)
		if next.IsZero() {
			return "none"
		}
		return next.In(loc).Format("Mon 2 Jan 15:04")
	}
	switch rt.Trigger.Event {
	case "github":
		return "when a check fails on " + rt.Trigger.Branch
	case "noodle":
		what := rt.Trigger.When
		if rt.Trigger.Stage != "" {
			what += " " + rt.Trigger.Stage
		}
		return "when noodle " + what
	default:
		return "none"
	}
}

func (r *Room) routineCmd(ctx context.Context, ans answer, arg string, chat Chat, replyTo int) {
	action, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	rest = strings.TrimSpace(rest)
	switch action {
	case "add":
		r.routineAdd(ctx, ans, rest, chat, replyTo)
	case "pause":
		r.routinePause(ctx, ans, rest, true, replyTo)
	case "resume":
		r.routinePause(ctx, ans, rest, false, replyTo)
	case "run":
		r.routineRun(ctx, ans, rest, replyTo)
	case "delete":
		r.routineDelete(ctx, ans, rest, replyTo)
	default:
		ans.say(ctx, routineUsage, replyTo)
	}
}

func (r *Room) routineAdd(ctx context.Context, ans answer, rest string, chat Chat, replyTo int) {
	name, agent, room, prompt, trig, err := parseRoutineAdd(rest)
	if err != nil {
		if errors.Is(err, errRoutineCron) {
			ans.say(ctx, "Bad cron. "+routineUsage, replyTo)
			return
		}
		if errors.Is(err, errRoutinePrompt) {
			ans.say(ctx, "A routine needs a prompt after --. "+routineUsage, replyTo)
			return
		}
		ans.say(ctx, routineUsage, replyTo)
		return
	}
	if !routineNameRE.MatchString(name) {
		ans.say(ctx, "Bad routine name. "+routineUsage, replyTo)
		return
	}
	if _, ok := r.cfg.Agents[agent]; !ok {
		ans.say(ctx, "No agent named "+agent+". Agents: "+strings.Join(r.agentNames(), ", ")+".", replyTo)
		return
	}
	if room != "" {
		if _, err := r.cfg.ProjectDir(room); err != nil {
			ans.say(ctx, "❌ "+err.Error(), replyTo)
			return
		}
	} else {
		room = r.commandRoom(chat, replyTo)
		if room == "" {
			ans.say(ctx, r.noProject()+". "+routineUsage, replyTo)
			return
		}
	}
	if _, _, err := readRoutineFile(r.routinesPath()); err != nil {
		ans.say(ctx, "❌ "+err.Error(), replyTo)
		return
	}
	rt := routine{Name: name, Agent: agent, Room: room, Prompt: prompt, Trigger: trig}
	if err := r.appendRoutine(rt); err != nil {
		ans.say(ctx, err.Error(), replyTo)
		return
	}
	r.armRoutine(name) // the next slot is strictly after now, so adding one does not run it
	ans.say(ctx, "Added "+name+".", replyTo)
}

var (
	errRoutineCron   = errors.New("bad cron")
	errRoutinePrompt = errors.New("missing prompt")
	errRoutineUsage  = errors.New("usage")
)

func parseRoutineAdd(rest string) (name, agent, room, prompt string, trig routineTrigger, err error) {
	i := strings.Index(rest, " -- ")
	if i < 0 {
		return "", "", "", "", routineTrigger{}, errRoutineUsage
	}
	prompt = strings.TrimSpace(rest[i+4:])
	if prompt == "" {
		return "", "", "", "", routineTrigger{}, errRoutinePrompt
	}
	fields := strings.Fields(rest[:i])
	if len(fields) < 2 {
		return "", "", "", "", routineTrigger{}, errRoutineUsage
	}
	name, agent = fields[0], fields[1]
	tail := fields[2:]
	if len(tail) > 0 && strings.HasPrefix(tail[0], "#") {
		room = strings.TrimPrefix(tail[0], "#")
		tail = tail[1:]
		if room == "" {
			return "", "", "", "", routineTrigger{}, errRoutineUsage
		}
	}
	trig, err = parseTrigger(tail)
	return name, agent, room, prompt, trig, err
}

func parseTrigger(f []string) (routineTrigger, error) {
	if len(f) == 0 {
		return routineTrigger{}, errRoutineUsage
	}
	switch f[0] {
	case "github":
		if len(f) != 2 || f[1] == "" {
			return routineTrigger{}, errRoutineUsage
		}
		return routineTrigger{Event: "github", Branch: f[1]}, nil
	case "noodle":
		if len(f) < 2 || len(f) > 3 || (f[1] != "finished" && f[1] != "failed") {
			return routineTrigger{}, errRoutineUsage
		}
		trig := routineTrigger{Event: "noodle", When: f[1]}
		if len(f) == 3 {
			trig.Stage = f[2]
		}
		return trig, nil
	default:
		if len(f) != 5 {
			return routineTrigger{}, errRoutineUsage
		}
		expr := strings.Join(f, " ")
		spec, err := parseCron(expr)
		if err != nil {
			return routineTrigger{}, errRoutineCron
		}
		if nextCron(spec, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC).IsZero() {
			return routineTrigger{}, errRoutineCron
		}
		return routineTrigger{Cron: expr}, nil
	}
}

func (r *Room) commandRoom(chat Chat, msg int) string {
	if chat.Kind == ProjectChat {
		return r.projectHere(msg)
	}
	return chat.Key()
}

func (r *Room) routinePause(ctx context.Context, ans answer, name string, paused bool, replyTo int) {
	name = strings.TrimSpace(name)
	word := "pause"
	if !paused {
		word = "resume"
	}
	if name == "" || strings.Contains(name, " ") {
		ans.say(ctx, "Usage: /routine "+word+" <name>", replyTo)
		return
	}
	if err := r.setPaused(name, paused); err != nil {
		ans.say(ctx, err.Error(), replyTo)
		return
	}
	if paused {
		ans.say(ctx, "⏸ Paused "+name+".", replyTo)
		return
	}
	ans.say(ctx, "▶️ Resumed "+name+".", replyTo)
}

func (r *Room) routineDelete(ctx context.Context, ans answer, name string, replyTo int) {
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, " ") {
		ans.say(ctx, "Usage: /routine delete <name>", replyTo)
		return
	}
	if err := r.deleteRoutineFile(name); err != nil {
		ans.say(ctx, err.Error(), replyTo)
		return
	}
	ans.say(ctx, "🗑 Deleted "+name+".", replyTo)
}

func (r *Room) routineRun(ctx context.Context, ans answer, name string, replyTo int) {
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, " ") {
		ans.say(ctx, "Usage: /routine run <name>", replyTo)
		return
	}
	doc, err := r.loadRoutines()
	if err != nil {
		ans.say(ctx, "❌ "+err.Error(), replyTo)
		return
	}
	for _, rt := range doc.list {
		if rt.Name == name {
			r.launchNow(ctx, rt) // paused stays paused
			return
		}
	}
	ans.say(ctx, "No routine named "+name+".", replyTo)
}
