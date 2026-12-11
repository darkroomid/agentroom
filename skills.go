package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// An agent's skills reach it through agentroom, the same on every provider: config load finds
// each skill its skills: lists, and every turn's system prompt indexes them. The agent reads a
// skill's SKILL.md with its own file tool when a task matches.

// Skill is one skill an agent is given, as config load found it.
type Skill struct {
	Name        string // its folder's name, as the agent's skills: lists it
	Description string // the first line of its frontmatter description: the index line
	Path        string // its SKILL.md, absolute
	// Root is what a provider that reads only the folders it is given gets: the skill_dirs
	// folder it was found in, or a plugin's own folder, since a skill may point at its
	// siblings and at its plugin's files (pstack's ../<name>/SKILL.md, ../../docs).
	Root string
}

// skillDescriptionMax caps an index line's description, so a long one doesn't swell every turn.
const skillDescriptionMax = 200

// findSkills looks each name up in dirs, in order: <dir>/<name>/SKILL.md. The first hit wins.
// roots gives a dir's root when it isn't the dir itself (a plugin's skills folder).
func findSkills(dirs []string, roots map[string]string, names []string) ([]Skill, error) {
	var out []Skill
	for _, name := range names {
		s, err := findSkill(dirs, roots, name)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", name, err)
		}
		out = append(out, s)
	}
	return out, nil
}

func findSkill(dirs []string, roots map[string]string, name string) (Skill, error) {
	if name == "" || filepath.Base(name) != name || name == "." || name == ".." {
		return Skill{}, errors.New("not a skill name: give its folder's name")
	}
	for _, d := range dirs {
		p := filepath.Join(d, name, "SKILL.md")
		raw, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Skill{}, err
		}
		desc := skillDescription(raw)
		if desc == "" {
			return Skill{}, fmt.Errorf("%s has no description in its frontmatter", p)
		}
		return Skill{Name: name, Description: desc, Path: p, Root: cmp(roots[d], d)}, nil
	}
	return Skill{}, fmt.Errorf("not in skill_dirs (%s)", cmp(strings.Join(dirs, ", "), "none set"))
}

// skillDescription is the first line of a SKILL.md's frontmatter description, cut to
// skillDescriptionMax characters; "" when it has none.
func skillDescription(raw []byte) string {
	front, ok := strings.CutPrefix(string(raw), "---\n")
	if !ok {
		return ""
	}
	front, _, _ = strings.Cut(front, "\n---")
	var meta struct {
		Description string `yaml:"description"`
	}
	if yaml.Unmarshal([]byte(front), &meta) != nil {
		return ""
	}
	desc, _, _ := strings.Cut(strings.TrimSpace(meta.Description), "\n")
	if r := []rune(desc); len(r) > skillDescriptionMax {
		desc = string(r[:skillDescriptionMax-1]) + "…"
	}
	return desc
}

// skillIndex is the system prompt's list of the agent's skills, "" for none.
func skillIndex(skills []Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nSkills. When a task matches one, read its SKILL.md first and follow it:")
	for _, s := range skills {
		fmt.Fprintf(&b, "\n- %s: %s (%s)", s.Name, s.Description, s.Path)
	}
	return b.String()
}

// skillFolders are the roots of the agent's skills, each once, for a provider that reads only
// the folders it is given.
func skillFolders(skills []Skill) []string {
	var out []string
	for _, s := range skills {
		if !slices.Contains(out, s.Root) {
			out = append(out, s.Root)
		}
	}
	return out
}

// pluginSkills is the skills folder of the plugin a skill_dirs entry "plugin:<name>" names, as
// account's Claude Code installed it for the user. <name>@<marketplace> picks one of several
// plugins with the same name. The folder follows the plugin's updates: nothing names a version.
func pluginSkills(account, entry string) (string, error) {
	ref := strings.TrimPrefix(entry, "plugin:")
	raw, err := os.ReadFile(filepath.Join(account, "plugins", "installed_plugins.json"))
	if err != nil {
		return "", fmt.Errorf("%s: %w", entry, err)
	}
	var installed struct {
		Plugins map[string][]struct {
			Scope       string `json:"scope"`
			InstallPath string `json:"installPath"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &installed); err != nil {
		return "", fmt.Errorf("%s: %s: %w", entry, filepath.Join(account, "plugins", "installed_plugins.json"), err)
	}
	var keys []string
	for k := range installed.Plugins {
		if name, _, _ := strings.Cut(k, "@"); k == ref || name == ref {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	switch {
	case len(keys) == 0:
		return "", fmt.Errorf("%s: not installed in %s", entry, account)
	case len(keys) > 1:
		return "", fmt.Errorf("%s: more than one plugin is named %s: write plugin:%s", entry, ref, strings.Join(keys, " or plugin:"))
	}
	for _, in := range installed.Plugins[keys[0]] {
		if in.Scope == "user" {
			return filepath.Join(in.InstallPath, "skills"), nil
		}
	}
	return "", fmt.Errorf("%s: %s is installed only for a project, not for the user", entry, keys[0])
}

// skillsCmd answers /skills [agent]: each agent's skills, as every turn's index lists them,
// with the provider that runs it.
func (r *Room) skillsCmd(ctx context.Context, ans answer, arg string, replyTo int) {
	names := slices.Sorted(maps.Keys(r.cfg.Agents))
	if arg = strings.TrimSpace(arg); arg != "" {
		if _, ok := r.cfg.Agents[arg]; !ok {
			ans.say(ctx, "Usage: /skills [agent]. Agents: "+strings.Join(names, ", "), replyTo)
			return
		}
		names = []string{arg}
	}
	var b strings.Builder
	for i, name := range names {
		a := r.cfg.Agents[name]
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(name + " · " + a.runsOn())
		if len(a.Skills) == 0 {
			b.WriteString("\nno skills (skills: in config.yaml)")
		}
		for _, s := range a.Skills {
			b.WriteString("\n• " + s.Name + ": " + s.Description + "\n  " + s.Path)
		}
	}
	ans.about("skills", false).say(ctx, b.String(), replyTo)
}
