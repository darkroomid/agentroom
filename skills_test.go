package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"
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
	want := []Skill{{Name: "tdd", Description: "Write the failing test first.", Path: tdd, Root: mine},
		{Name: "prove", Description: "Verify against the real artifact, not a proxy.", Path: prove, Root: shared}}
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
// skills. Claude needs the skill's root as an --add-dir to read it and the files it points to;
// Grok reads them as they are.
func TestEveryProviderGetsTheSameSkillIndex(t *testing.T) {
	h := newHarness(t)
	skills := t.TempDir()
	path := writeSkill(t, skills, "prove", "description: Verify against the real artifact.\n")
	h.room.cfg.Agents["product"].Skills = []Skill{{Name: "prove", Description: "Verify against the real artifact.", Path: path, Root: skills}}
	line := "- prove: Verify against the real artifact. (" + path + ")"
	ctx := context.Background()

	h.room.state.Append(h.project, "@me", "done?")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	if system := h.read("system.txt"); !strings.Contains(system, line) {
		t.Errorf("Claude's system prompt lacks %q:\n%s", line, system)
	}
	if args := h.read("claude.args"); !strings.Contains(args, "--add-dir\n"+skills+"\n") {
		t.Errorf("Claude can't read the skill: no --add-dir %s in\n%s", skills, args)
	}

	h.room.state.Append(h.project, "engineer", "@pm_bot done?")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{agent: "engineer", hops: 1})
	if settings := h.read("settings.json"); !strings.Contains(settings, `"`+skills+`"`) {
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

// pluginAccount is a Claude account with plugins installed as Claude Code records them: pstack
// from two marketplaces, eng for the user and for one project, and solo for one project only.
func pluginAccount(t *testing.T) (account string, installs map[string]string) {
	t.Helper()
	account, cache := t.TempDir(), t.TempDir()
	installs = map[string]string{}
	for _, p := range []string{"pstack@cursor-plugins", "pstack@pstack-claude", "eng@skills", "solo@skills"} {
		installs[p] = filepath.Join(cache, strings.ReplaceAll(p, "@", "-"), "1.0.0")
		os.MkdirAll(filepath.Join(installs[p], "skills"), 0o755)
	}
	writeSkill(t, filepath.Join(installs["eng@skills"], "skills"), "review", "description: Review a diff.\n")
	entry := func(p, scope string) string {
		return `{"scope":"` + scope + `","projectPath":"/somewhere","installPath":"` + installs[p] + `","version":"1.0.0"}`
	}
	os.MkdirAll(filepath.Join(account, "plugins"), 0o755)
	os.WriteFile(filepath.Join(account, "plugins", "installed_plugins.json"), []byte(`{"version":2,"plugins":{`+
		`"pstack@cursor-plugins":[`+entry("pstack@cursor-plugins", "user")+`],`+
		`"pstack@pstack-claude":[`+entry("pstack@pstack-claude", "user")+`],`+
		`"eng@skills":[`+entry("eng@skills", "local")+`,`+entry("eng@skills", "user")+`],`+
		`"solo@skills":[`+entry("solo@skills", "project")+`]}}`), 0o644)
	return account, installs
}

func TestSkillDirsTakeAPluginByName(t *testing.T) {
	account, installs := pluginAccount(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	os.WriteFile(p, []byte("frontend: tui\nworkspace_root: "+dir+"\nclaude_config_dir: "+account+"\n"+
		"skill_dirs: [plugin:eng, plugin:pstack@pstack-claude]\nagents:\n  engineer: {skills: [review]}\n"), 0o644)
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(installs["eng@skills"], "skills"), filepath.Join(installs["pstack@pstack-claude"], "skills")}; !slices.Equal(cfg.SkillDirs, want) {
		t.Errorf("skill_dirs resolved to %q, want %q", cfg.SkillDirs, want)
	}
	// A plugin's skill may read its siblings and the plugin's own files, so its root is the
	// plugin's folder, not its skills folder.
	if s := cfg.Agents["engineer"].Skills; len(s) != 1 || s[0].Path != filepath.Join(installs["eng@skills"], "skills", "review", "SKILL.md") ||
		s[0].Root != installs["eng@skills"] {
		t.Errorf("engineer's skills: %+v", s)
	}
}

func TestSkillDirsRejectAPluginTheyCannotPick(t *testing.T) {
	account, _ := pluginAccount(t)
	for entry, want := range map[string]string{
		"plugin:pstack": "plugin:pstack: more than one plugin is named pstack: write plugin:pstack@cursor-plugins or plugin:pstack@pstack-claude",
		"plugin:nope":   "plugin:nope: not installed in " + account,
		"plugin:solo":   "plugin:solo: solo@skills is installed only for a project, not for the user",
	} {
		_, err := skillConfig(t, "claude_config_dir: "+account+"\nskill_dirs: ["+entry+"]\nagents:\n  engineer: {}\n")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want it to say %q", entry, err, want)
		}
	}
}

// /skills shows each agent's skills, from config.yaml, with the provider that runs it: what
// every turn's index holds. /skills <agent> shows one; an unknown name gets the agent list.
func TestSkillsCommandShowsEachAgentsSkills(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.cfg.Agents["ops"] = &AgentConfig{Name: "ops", Provider: "grok"}
	h.ui.bots["ops"] = h.ui.bots["product"]
	h.room.cfg.Agents["product"].Skills = []Skill{
		{Name: "prove", Description: "Verify against the real artifact.", Path: "/skills/prove/SKILL.md", Root: "/skills"},
		{Name: "tdd", Description: "Write the failing test first.", Path: "/skills/tdd/SKILL.md", Root: "/skills"},
	}
	say := func(text string) string {
		h.ui.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		if msgs := h.tg.messages(); len(msgs) > 0 {
			return msgs[len(msgs)-1]
		}
		return ""
	}

	all := say("/skills")
	for _, want := range []string{"ops · grok\nno skills", "product · claude\n• prove: Verify against the real artifact.\n  /skills/prove/SKILL.md\n• tdd:"} {
		if !strings.Contains(all, want) {
			t.Errorf("/skills lacks %q:\n%s", want, all)
		}
	}
	if strings.Index(all, "ops ·") > strings.Index(all, "product ·") {
		t.Errorf("/skills isn't in name order:\n%s", all)
	}
	if one := say("/skills ops"); strings.Contains(one, "product") || !strings.Contains(one, "ops · grok") {
		t.Errorf("/skills ops:\n%s", one)
	}
	if bad := say("/skills nobody"); !strings.Contains(bad, "Usage: /skills [agent]") || !strings.Contains(bad, "ops, product") {
		t.Errorf("/skills nobody: %q", bad)
	}
}
