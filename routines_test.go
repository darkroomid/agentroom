package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func routineHarness(t *testing.T) (*harness, *time.Time) {
	t.Helper()
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	at := time.Date(2026, 12, 9, 9, 0, 0, 0, time.Local) // Wednesday
	h.room.now = func() time.Time { return at }
	return h, &at
}

func (h *harness) said() string { return strings.Join(h.tg.messages(), "\n") }

func (h *harness) routinesFile() string {
	raw, _ := os.ReadFile(filepath.Join(h.room.cfg.WorkspaceRoot, ".agentroom", "routines.yaml"))
	return string(raw)
}

// staysQuiet fails if a routine turn starts. The decision is synchronous; the window is only
// long enough for a turn that did start to reach the fake claude.
func staysQuiet(t *testing.T, h *harness) {
	t.Helper()
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if strings.Contains(h.prompts(), "on the team's behalf") || strings.Contains(h.said(), "🔁") {
			t.Fatalf("a routine ran\nprompts:\n%s\nmessages:\n%s", h.prompts(), h.said())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCronNextSlot(t *testing.T) {
	loc := time.UTC
	at := func(y int, m time.Month, d, hh, mm int) time.Time {
		return time.Date(y, m, d, hh, mm, 0, 0, loc)
	}
	cases := []struct {
		expr string
		from time.Time
		want time.Time
	}{
		{"0 9 * * *", at(2026, 12, 9, 9, 0), at(2026, 12, 10, 9, 0)},
		{"*/15 * * * *", at(2026, 12, 9, 10, 0), at(2026, 12, 9, 10, 15)},
		{"1-5/2 * * * *", at(2026, 12, 9, 10, 1), at(2026, 12, 9, 10, 3)},
		{"1,15 * * * *", at(2026, 12, 9, 10, 2), at(2026, 12, 9, 10, 15)},
		{"0 9 * * 1-5", at(2026, 12, 11, 9, 0), at(2026, 12, 14, 9, 0)}, // Friday -> Monday
		{"0 0 * * 0", at(2026, 12, 12, 0, 0), at(2026, 12, 13, 0, 0)},   // 0 is Sunday
		{"0 0 * * 7", at(2026, 12, 12, 0, 0), at(2026, 12, 13, 0, 0)},   // 7 is Sunday
		{"0 9 15 * 0", at(2026, 12, 9, 9, 0), at(2026, 12, 13, 9, 0)},   // the 15th or Sunday: Sunday comes first
	}
	for _, c := range cases {
		spec, err := parseCron(c.expr)
		if err != nil {
			t.Fatalf("parse %q: %v", c.expr, err)
		}
		got := nextCron(spec, c.from, loc)
		if !got.Equal(c.want) {
			t.Errorf("next %q after %s = %s, want %s", c.expr, c.from.Format(time.RFC3339), got.Format(time.RFC3339), c.want.Format(time.RFC3339))
		}
	}
	if _, err := parseCron("99 9 * * *"); err == nil {
		t.Error("hour 99 parsed")
	}
	if _, err := parseCron("0 9 * *"); err == nil {
		t.Error("four fields parsed")
	}
}

func TestRoutineWaitsForTheNextSlot(t *testing.T) {
	h, at := routineHarness(t)
	ctx := context.Background()
	h.typeText(`/routine add morning product 0 9 * * * -- what's waiting for approval`)
	if !strings.Contains(h.said(), "Added morning.") {
		t.Fatalf("add said %q", h.said())
	}
	h.room.tickRoutines(ctx)
	staysQuiet(t, h)

	*at = at.Add(24 * time.Hour)
	h.room.tickRoutines(ctx)
	waitFor(t, "the morning job", func() bool {
		return strings.Contains(h.prompts(), "what's waiting for approval") && strings.Contains(h.said(), "🔁 morning")
	})
	if strings.Contains(h.prompts(), "This turn is read-only") {
		t.Fatalf("a routine turn was read-only:\n%s", h.prompts())
	}
	if strings.Contains(h.prompts(), "settings: user") {
		t.Fatalf("a routine turn passed read-only settings:\n%s", h.prompts())
	}
}

func TestRoutineSkipsWhileThePreviousRunIsGoing(t *testing.T) {
	h, at := routineHarness(t)
	ctx := context.Background()
	h.typeText(`/routine add morning product 0 9 * * * -- what's waiting for approval`)
	*at = at.Add(24 * time.Hour)
	h.setMode("wait")
	t.Cleanup(func() { os.WriteFile(filepath.Join(h.bin, "go"), []byte("1"), 0o644) })
	os.Remove(filepath.Join(h.bin, "resumes"))

	h.room.tickRoutines(ctx)
	waitFor(t, "the run reached claude", func() bool {
		_, err := os.Stat(filepath.Join(h.bin, "resumes"))
		return err == nil
	})
	h.room.tickRoutines(ctx)
	h.typeText("/routines")
	if !strings.Contains(h.said(), routineSkip) {
		t.Fatalf("/routines did not show the skip:\n%s", h.said())
	}
	os.WriteFile(filepath.Join(h.bin, "go"), []byte("1"), 0o644)
	waitFor(t, "the one run finished", func() bool { return strings.Contains(h.said(), "🔁 morning") })
	if n := len(h.turns()); n != 1 {
		t.Fatalf("started %d turns, want 1\n%s", n, h.prompts())
	}
}

func TestFailedRoutinePostsOneLineAndKeepsItsSchedule(t *testing.T) {
	h, at := routineHarness(t)
	ctx := context.Background()
	h.typeText(`/routine add morning product 0 9 * * * -- what's waiting for approval`)
	*at = at.Add(24 * time.Hour)
	h.setMode("fail")
	h.room.tickRoutines(ctx)
	waitFor(t, "the error line", func() bool { return strings.Contains(h.said(), "❌ routine morning:") })
	if strings.Contains(h.said(), "I couldn't answer") {
		t.Fatalf("the generic failure was posted too:\n%s", h.said())
	}
	n := strings.Count(h.said(), "❌ routine morning:")
	if n != 1 {
		t.Fatalf("error lines = %d, want 1\n%s", n, h.said())
	}
	if strings.Contains(h.routinesFile(), "name: morning") == false {
		t.Fatalf("the failure removed the routine:\n%s", h.routinesFile())
	}

	h.setMode("ok")
	*at = at.Add(24 * time.Hour)
	h.room.tickRoutines(ctx)
	waitFor(t, "the next slot", func() bool { return strings.Contains(h.said(), "🔁 morning") })
	if !strings.Contains(h.prompts(), "what's waiting for approval") {
		t.Fatalf("the next slot did not run the job:\n%s", h.prompts())
	}
}

func TestPauseResumeRunNowAndDelete(t *testing.T) {
	h, at := routineHarness(t)
	ctx := context.Background()
	h.typeText(`/routine add morning product 0 9 * * * -- what's waiting for approval`)
	before := h.routinesFile()
	if !strings.Contains(before, "what's waiting for approval") {
		t.Fatalf("file:\n%s", before)
	}
	os.WriteFile(h.room.routinesPath(), []byte("# keep this comment\n"+before), 0o644)

	h.typeText("/routine pause morning")
	if !strings.Contains(h.routinesFile(), "paused: true") || !strings.Contains(h.routinesFile(), "# keep this comment") {
		t.Fatalf("pause rewrote more than the bit:\n%s", h.routinesFile())
	}
	*at = at.Add(24 * time.Hour)
	h.room.tickRoutines(ctx)
	staysQuiet(t, h)

	h.typeText("/routine resume morning")
	h.room.tickRoutines(ctx)
	waitFor(t, "resume runs the slot", func() bool { return strings.Contains(h.prompts(), "what's waiting for approval") })

	h.typeText("/routine pause morning")
	h.typeText("/routine run morning")
	waitFor(t, "run now", func() bool { return strings.Count(h.prompts(), "what's waiting for approval") >= 2 })
	if !strings.Contains(h.routinesFile(), "paused: true") {
		t.Fatalf("run now unpaused the routine:\n%s", h.routinesFile())
	}

	h.typeText("/routine delete morning")
	if strings.Contains(h.routinesFile(), "name: morning") {
		t.Fatalf("typed delete left the routine:\n%s", h.routinesFile())
	}
	h.typeText("/routines")
	if !strings.Contains(h.said(), "No routines.") {
		t.Fatalf("the list still has it:\n%s", h.said())
	}

	h.typeText(`/routine add morning product 0 9 * * * -- what's waiting for approval`)
	h.tapOn("run:-:rdel.morning", 1)
	if !strings.Contains(h.said(), "Delete routine morning?") || !strings.Contains(h.routinesFile(), "name: morning") {
		t.Fatalf("delete did not ask first:\n%s\nfile:\n%s", h.said(), h.routinesFile())
	}
	h.tapOn("run:-:rdel.morning.yes", 1)
	if strings.Contains(h.routinesFile(), "name: morning") {
		t.Fatalf("confirming delete left the routine:\n%s", h.routinesFile())
	}
}

func TestNoodleStageFiresWhenItChanges(t *testing.T) {
	h, _ := routineHarness(t)
	ctx := context.Background()
	h.typeText(`/routine add built product noodle failed execute -- the stage failed`)
	dir := filepath.Join(h.room.cfg.WorkspaceRoot, h.project, ".noodle")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	orders := filepath.Join(dir, "orders.json")
	write := func(status string) {
		t.Helper()
		body := `{"orders":[{"id":"ord1","stages":[{"task_key":"execute","status":"` + status + `"}]}]}`
		if err := os.WriteFile(orders, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("completed")
	h.room.tickRoutines(ctx)
	staysQuiet(t, h)

	write("failed")
	h.room.tickRoutines(ctx)
	waitFor(t, "the failed stage", func() bool {
		return strings.Contains(h.prompts(), "the stage failed") && strings.Contains(h.prompts(), "execute")
	})
	if !strings.Contains(h.prompts(), "failed") {
		t.Fatalf("the prompt did not say the stage failed:\n%s", h.prompts())
	}
	h.room.tickRoutines(ctx)
	waitFor(t, "the one noodle run", func() bool { return strings.Contains(h.said(), "🔁 built") })
	if n := len(h.turns()); n != 1 {
		t.Fatalf("noodle started %d turns, want 1\n%s", n, h.prompts())
	}
}

func TestNoodleAlreadyFinishedDoesNotFireUntilItChanges(t *testing.T) {
	h, _ := routineHarness(t)
	ctx := context.Background()
	h.typeText(`/routine add done product noodle finished execute -- stage done`)
	dir := filepath.Join(h.room.cfg.WorkspaceRoot, h.project, ".noodle")
	os.MkdirAll(dir, 0o755)
	orders := filepath.Join(dir, "orders.json")
	os.WriteFile(orders, []byte(`{"orders":[{"id":"ord1","stages":[{"task_key":"execute","status":"completed"}]}]}`), 0o644)
	h.room.tickRoutines(ctx)
	staysQuiet(t, h)

	os.WriteFile(orders, []byte(`{"orders":[{"id":"ord1","stages":[{"task_key":"execute","status":"running"}]}]}`), 0o644)
	h.room.tickRoutines(ctx)
	staysQuiet(t, h)

	os.WriteFile(orders, []byte(`{"orders":[{"id":"ord1","stages":[{"task_key":"execute","status":"completed"}]}]}`), 0o644)
	h.room.tickRoutines(ctx)
	waitFor(t, "the later finish", func() bool { return strings.Contains(h.prompts(), "stage execute finished") })
}

func TestGitHubFailureFiresOnceForANewCheck(t *testing.T) {
	h, _ := routineHarness(t)
	ctx := context.Background()
	h.typeText(`/routine add ci product github main -- look at why`)
	var body string
	var dirs []string
	var args []string
	h.room.gh = func(_ context.Context, dir string, a ...string) (string, error) {
		dirs = append(dirs, dir)
		args = append(args, strings.Join(a, " "))
		if a[0] == "repo" {
			return "acme/proj\n", nil
		}
		return body, nil
	}
	body = "11 build\n"
	h.room.tickRoutines(ctx)
	staysQuiet(t, h)

	body = "11 build\n22 lint\n"
	h.room.tickRoutines(ctx)
	waitFor(t, "the new check", func() bool {
		return strings.Contains(h.prompts(), "look at why") && strings.Contains(h.prompts(), "lint")
	})
	if !strings.Contains(h.prompts(), "main") {
		t.Fatalf("the prompt did not name the branch:\n%s", h.prompts())
	}
	h.room.tickRoutines(ctx)
	waitFor(t, "the one github run", func() bool { return strings.Contains(h.said(), "🔁 ci") })
	if n := len(h.turns()); n != 1 {
		t.Fatalf("github started %d turns, want 1\n%s", n, h.prompts())
	}
	wantDir, _ := h.room.cfg.ProjectDir(h.project)
	if len(dirs) == 0 || dirs[0] != wantDir {
		t.Fatalf("gh ran in %q, want %s", dirs, wantDir)
	}
	joined := strings.Join(args, "\n")
	if !strings.Contains(joined, "repo view --json nameWithOwner -q .nameWithOwner") ||
		!strings.Contains(joined, `repos/acme/proj/commits/main/check-runs`) {
		t.Fatalf("gh args:\n%s", joined)
	}
}

func TestRoutineAddRejectsABadCronAndAnUnknownAgent(t *testing.T) {
	h, _ := routineHarness(t)
	h.typeText(`/routine add morning product 0 9 * * * -- what's waiting for approval`)
	good := h.routinesFile()

	h.typeText(`/routine add other nope 0 9 * * * -- hello`)
	if h.routinesFile() != good {
		t.Fatalf("unknown agent changed the file:\n%s", h.routinesFile())
	}
	if !strings.Contains(h.said(), "No agent named nope") {
		t.Fatalf("unknown agent said %q", h.said())
	}

	h.typeText(`/routine add other product 99 9 * * * -- hello`)
	if h.routinesFile() != good {
		t.Fatalf("bad cron changed the file:\n%s", h.routinesFile())
	}
	if !strings.Contains(h.said(), "Bad cron") {
		t.Fatalf("bad cron said %q", h.said())
	}

	h.typeText(`/routine add other product 0 9 * * *`)
	if h.routinesFile() != good || !strings.Contains(h.said(), "prompt") {
		t.Fatalf("missing prompt changed something or stayed quiet\nfile:\n%s\nsaid:\n%s", h.routinesFile(), h.said())
	}
}

func TestBadTimezoneRunsNothing(t *testing.T) {
	h, at := routineHarness(t)
	*at = at.Add(24 * time.Hour)
	body := "timezone: Not/AZone\nroutines:\n  - name: morning\n    agent: product\n    room: proj\n    prompt: hello\n    trigger:\n      cron: \"0 9 * * *\"\n"
	if err := os.MkdirAll(filepath.Dir(h.room.routinesPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.room.routinesPath(), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	h.typeText("/routines")
	if !strings.Contains(h.said(), "timezone") || !strings.Contains(h.said(), "Not/AZone") {
		t.Fatalf("/routines said %q", h.said())
	}
	h.room.tickRoutines(context.Background())
	staysQuiet(t, h)
	if strings.Contains(h.said(), "🔁") {
		t.Fatalf("a bad timezone still ran:\n%s", h.said())
	}
}
