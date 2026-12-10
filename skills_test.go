package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSkill makes <dir>/<name>/SKILL.md with front as its frontmatter, and returns its path.
func writeSkill(t *testing.T, dir, name, front string) string {
	t.Helper()
	p := filepath.Join(dir, name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\nname: "+name+"\n"+front+"---\n\n# "+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func skillConfig(t *testing.T, extra string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	os.WriteFile(p, []byte("frontend: tui\nworkspace_root: "+dir+"\n"+extra), 0o644)
	_, err := LoadConfig(p)
	return p, err
}

func TestConfigResolvesAnAgentsSkills(t *testing.T) {
	mine, shared := t.TempDir(), t.TempDir()
	tdd := writeSkill(t, mine, "tdd", "description: Write the failing test first.\n")
	writeSkill(t, shared, "tdd", "description: The shared copy, which mine overrides.\n")
	prove := writeSkill(t, shared, "prove", "description: >-\n  Verify against the real artifact,\n  not a proxy.\n")
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	os.WriteFile(p, []byte("frontend: tui\nworkspace_root: "+dir+"\nskill_dirs: ["+mine+", "+shared+"]\n"+
		"agents:\n  engineer: {skills: [tdd, prove]}\n  product: {}\n"), 0o644)
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Agents["engineer"].Skills
	want := []Skill{{Name: "tdd", Description: "Write the failing test first.", Path: tdd},
		{Name: "prove", Description: "Verify against the real artifact, not a proxy.", Path: prove}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("engineer's skills:\n got %+v\nwant %+v", got, want)
	}
	if s := cfg.Agents["product"].Skills; len(s) != 0 {
		t.Errorf("product lists no skills but got %+v", s)
	}
}

func TestConfigRejectsASkillItCannotFind(t *testing.T) {
	skills := t.TempDir()
	writeSkill(t, skills, "bare", "")
	for _, c := range []struct{ extra, want string }{
		{"skill_dirs: [" + skills + "]\nagents:\n  engineer: {skills: [tdd]}\n", "agent engineer: skill tdd: not in skill_dirs"},
		{"agents:\n  engineer: {skills: [tdd]}\n", "agent engineer: skill tdd: not in skill_dirs"},
		{"skill_dirs: [" + skills + "]\nagents:\n  engineer: {skills: [bare]}\n", "agent engineer: skill bare: " + filepath.Join(skills, "bare", "SKILL.md") + " has no description"},
		{"skill_dirs: [" + filepath.Join(skills, "nope") + "]\nagents:\n  engineer: {}\n", "skill_dirs: " + filepath.Join(skills, "nope")},
	} {
		if _, err := skillConfig(t, c.extra); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: error %v, want it to say %q", c.extra, err, c.want)
		}
	}
}

// The skills index is the same on every provider, so an agent switched between them keeps its
// skills. Claude needs the skill's folder as an --add-dir to read it; Grok reads it as it is.
func TestEveryProviderGetsTheSameSkillIndex(t *testing.T) {
	h := newHarness(t)
	skills := t.TempDir()
	path := writeSkill(t, skills, "prove", "description: Verify against the real artifact.\n")
	h.room.cfg.Agents["product"].Skills = []Skill{{Name: "prove", Description: "Verify against the real artifact.", Path: path}}
	line := "- prove: Verify against the real artifact. (" + path + ")"
	ctx := context.Background()

	h.room.state.Append(h.project, "@me", "done?")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	if system := h.read("system.txt"); !strings.Contains(system, line) {
		t.Errorf("Claude's system prompt lacks %q:\n%s", line, system)
	}
	if args := h.read("claude.args"); !strings.Contains(args, "--add-dir\n"+filepath.Dir(path)+"\n") {
		t.Errorf("Claude can't read the skill: no --add-dir %s in\n%s", filepath.Dir(path), args)
	}

	h.room.state.Append(h.project, "engineer", "@pm_bot done?")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{agent: "engineer", hops: 1})
	if settings := h.read("settings.json"); !strings.Contains(settings, `"`+filepath.Dir(path)+`"`) {
		t.Errorf("a read-only turn may write to the skill's folder: it isn't in the sandbox's denyWrite:\n%s", settings)
	}

	h.onGrok(t)
	h.room.state.Append(h.project, "@me", "and now?")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	if rules := h.read("grok.rules"); !strings.Contains(rules, line) {
		t.Errorf("Grok's rules lack %q:\n%s", line, rules)
	}
}

func TestAnAgentWithoutSkillsGetsNoIndex(t *testing.T) {
	h := newHarness(t)
	h.room.state.Append(h.project, "@me", "hi")
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	if system := h.read("system.txt"); strings.Contains(system, "SKILL.md") {
		t.Errorf("an agent with no skills got an index:\n%s", system)
	}
}
