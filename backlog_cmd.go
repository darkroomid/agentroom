package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot/models"
)

// lastPull is the outcome of the latest pull from a source, for /backlog.
type lastPull struct {
	at  time.Time
	rep PullReport
	err error
}

// backlogCmd answers /backlog: the backlog's sources and their state, with buttons to pull now
// and turn the source on or off; /backlog pull|on|off does that.
func (r *Room) backlogCmd(ctx context.Context, arg string, replyTo int) {
	b := r.backlog()
	c, err := b.readSources()
	if err != nil {
		r.say(ctx, "❌ "+err.Error(), replyTo)
		return
	}
	switch arg {
	case "":
	case "pull":
		r.pullJira(ctx, replyTo, true)
		return
	case "on", "off":
		if c.Jira == nil {
			r.say(ctx, "No Jira source in "+r.rel(b.sourcesPath())+". GUIDE 6.6 shows one.", replyTo)
			return
		}
		if err := b.setSourceOn("jira", arg == "on"); err != nil {
			r.say(ctx, "❌ "+err.Error(), replyTo)
			return
		}
		if c, err = b.readSources(); err != nil {
			r.say(ctx, "❌ "+err.Error(), replyTo)
			return
		}
	default:
		r.say(ctx, "Usage: /backlog [pull|on|off]", replyTo)
		return
	}
	if c.Jira == nil {
		r.say(ctx, "🔌 No sources: the backlog is only its own items. To take items from Jira, add a jira source to "+
			r.rel(b.sourcesPath())+" (GUIDE 6.6).", replyTo)
		return
	}
	j := c.Jira
	var text strings.Builder
	fmt.Fprintf(&text, "🔌 Jira · %s\nJQL: %s\nProjects (by %s): ", map[bool]string{true: "on", false: "off"}[j.on()], j.JQL, cmp(j.ProjectsFrom, "components"))
	var maps []string
	for from, to := range j.Projects {
		maps = append(maps, from+" → "+to)
	}
	sort.Strings(maps)
	text.WriteString(strings.Join(maps, ", "))
	if every := j.every(); every > 0 {
		fmt.Fprintf(&text, "\nPulls every %s, and on /backlog pull", every)
	} else {
		text.WriteString("\nPulls on /backlog pull only")
	}
	r.mu.Lock()
	last := r.pulled
	r.mu.Unlock()
	switch {
	case last.at.IsZero():
	case last.err != nil:
		fmt.Fprintf(&text, "\nLast pull %s: ❌ %v", last.at.Format("15:04"), last.err)
	default:
		fmt.Fprintf(&text, "\nLast pull %s: %d new, %d updated", last.at.Format("15:04"), len(last.rep.Added), len(last.rep.Updated))
	}
	var row []models.InlineKeyboardButton
	if j.on() {
		if t, ok := tap("⬇️ Pull now", "-", "pull"); ok {
			row = append(row, t)
		}
	}
	if t, ok := tap(map[bool]string{true: "⏸ Turn off", false: "▶️ Turn on"}[j.on()], "-", "source."+map[bool]string{true: "off", false: "on"}[j.on()]); ok {
		row = append(row, t)
	}
	r.sayWith(ctx, text.String(), [][]models.InlineKeyboardButton{row}, replyTo)
}

func cmp(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	return s
}

// pullJira pulls from the Jira source and says what changed. Asked for (verbose), it always
// answers; on the timer it speaks only when something changed or a new error appeared.
func (r *Room) pullJira(ctx context.Context, replyTo int, verbose bool) {
	r.pullMu.Lock()
	defer r.pullMu.Unlock()
	b := r.backlog()
	src, err := b.jira()
	if src == nil && err == nil {
		if verbose {
			r.say(ctx, "The Jira source is off, or there is none. /backlog shows it.", replyTo)
		}
		return
	}
	var rep PullReport
	if err == nil {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		rep, err = b.pull(pctx, src, isWorkspaceProject(r.cfg.WorkspaceRoot), false)
		cancel()
	}
	r.mu.Lock()
	sameErr := err != nil && r.pulled.err != nil && r.pulled.err.Error() == err.Error()
	r.pulled = lastPull{at: time.Now(), rep: rep, err: err}
	r.mu.Unlock()
	switch {
	case err != nil:
		log.Printf("jira pull: %v", err)
		if verbose || !sameErr {
			r.say(ctx, "❌ Jira pull: "+err.Error(), replyTo)
		}
		return
	case !rep.changed() && !verbose:
		return
	}
	text := "📥 Jira: " + strings.TrimSpace(formatPull(rep, false))
	var ids []string
	for _, it := range rep.Added {
		ids = append(ids, "#"+strconv.Itoa(it.ID))
	}
	if len(ids) > 0 {
		text += "\n\nEach new item waits for its plan: " +
			r.addressProduct("write the plans for "+strings.Join(ids, ", ")+" from their Jira issues")
	}
	var buttons [][]models.InlineKeyboardButton
	if t, ok := tap("📋 Todos", "-", "todos"); ok && len(ids) > 0 {
		buttons = append(buttons, []models.InlineKeyboardButton{t})
	}
	r.sayWith(ctx, text, buttons, replyTo)
}

// pullOnSchedule pulls from Jira as often as its pull_every says, checking each minute, so a
// change to sources.yaml takes effect without a restart.
func (r *Room) pullOnSchedule(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c, err := r.backlog().readSources()
		if err != nil || c.Jira == nil || !c.Jira.on() || c.Jira.every() == 0 {
			continue
		}
		r.mu.Lock()
		due := time.Since(r.pulled.at) >= c.Jira.every()
		r.mu.Unlock()
		if due {
			r.pullJira(ctx, 0, false)
		}
	}
}
