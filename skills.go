package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
}

// skillDescriptionMax caps an index line's description, so a long one doesn't swell every turn.
const skillDescriptionMax = 200

// findSkills looks each name up in dirs, in order: <dir>/<name>/SKILL.md. The first hit wins.
func findSkills(dirs, names []string) ([]Skill, error) {
	var out []Skill
	for _, name := range names {
		s, err := findSkill(dirs, name)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", name, err)
		}
		out = append(out, s)
	}
	return out, nil
}

func findSkill(dirs []string, name string) (Skill, error) {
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
		return Skill{Name: name, Description: desc, Path: p}, nil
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

// skillFolders are the folders holding the agent's skills, for a provider that reads only the
// folders it is given.
func skillFolders(skills []Skill) []string {
	var out []string
	for _, s := range skills {
		out = append(out, filepath.Dir(s.Path))
	}
	return out
}
