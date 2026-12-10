package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// An agent's memory is one file of facts, one non-empty line each. It outlives the
// session. The CLI is the only writer. A turn reads the file into its system prompt.
const memoryCap = 200

const memoryBash = "Bash(agentroom memory:*)"

var memoryAgent = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func validMemoryAgent(name string) bool {
	return memoryAgent.MatchString(name) && !strings.Contains(name, "..")
}

func memoryPath(root, agent string) string {
	return filepath.Join(root, ".agentroom", "memory", agent+".md")
}

func readMemory(root, agent string) string {
	if !validMemoryAgent(agent) {
		return ""
	}
	b, err := os.ReadFile(memoryPath(root, agent))
	if err != nil {
		return ""
	}
	return string(b)
}

func memoryLines(body string) []string {
	var out []string
	for _, l := range strings.Split(body, "\n") {
		l = strings.TrimSpace(l)
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func writeMemory(path string, lines []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body := ""
	if len(lines) > 0 {
		body = strings.Join(lines, "\n") + "\n"
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".memory-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.WriteString(body); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// memoryPrompt is the block every turn's system prompt carries, including a read-only one.
func memoryPrompt(root, agent string) string {
	lines := memoryLines(readMemory(root, agent))
	body := "none yet"
	if len(lines) > 0 {
		body = strings.Join(lines, "\n")
	}
	return "\n\nYour memory is " + memoryPath(root, agent) + ". It survives a fresh session.\n" +
		"Save a fact with agentroom memory add \"fact\". Forget with agentroom memory forget \"text\". " +
		"Merge with agentroom memory replace, one line per argument. The file holds at most 200 lines. Past that, add refuses.\n" +
		"Current memory:\n" + body
}

// withMemoryTool adds the memory CLI to a writable turn's allow list, once.
func withMemoryTool(allowed string) string {
	if strings.Contains(allowed, memoryBash) {
		return allowed
	}
	allowed = strings.TrimSpace(allowed)
	if allowed == "" {
		return memoryBash
	}
	return allowed + "," + memoryBash
}

// memoryChange is the one room line for a writable turn that edited its memory. "" when it
// did not. A long list keeps the first few lines.
func memoryChange(agent, before, after string) string {
	if before == after {
		return ""
	}
	old, now := memoryLines(before), memoryLines(after)
	added, removed := extraLines(now, old), extraLines(old, now)
	switch {
	case len(added) > 0 && len(removed) == 0:
		return "🧠 " + agent + " saved: " + joinCap(added)
	case len(removed) > 0 && len(added) == 0:
		return "🧠 " + agent + " forgot: " + joinCap(removed)
	default:
		return fmt.Sprintf("🧠 %s rewrote its memory (%d lines).", agent, len(now))
	}
}

func extraLines(have, other []string) []string {
	n := map[string]int{}
	for _, l := range other {
		n[l]++
	}
	var out []string
	for _, l := range have {
		if n[l] > 0 {
			n[l]--
			continue
		}
		out = append(out, l)
	}
	return out
}

func joinCap(lines []string) string {
	const max = 5
	if len(lines) <= max {
		return strings.Join(lines, "; ")
	}
	return strings.Join(lines[:max], "; ") + fmt.Sprintf(" and %d more", len(lines)-max)
}

// agentroom memory add|forget|replace. The agent is $AGENTROOM_AGENT. A read-only turn
// ($AGENTROOM_READONLY=1) cannot write. The workspace is --workspace, else
// $AGENTROOM_WORKSPACE, else the folder above the current git checkout.
func memoryCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: agentroom memory add|forget|replace …")
		return 2
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet("memory "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	workspace := fs.String("workspace", os.Getenv("AGENTROOM_WORKSPACE"), "the workspace folder")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *workspace == "" {
		if main := mainCheckout("."); main != "" {
			*workspace = filepath.Dir(main)
		}
	}
	if *workspace == "" {
		fmt.Fprintln(stderr, "agentroom memory: no workspace; pass --workspace")
		return 2
	}
	agent := os.Getenv("AGENTROOM_AGENT")
	if !validMemoryAgent(agent) {
		fmt.Fprintln(stderr, "agentroom memory: AGENTROOM_AGENT is not set")
		return 2
	}
	if os.Getenv("AGENTROOM_READONLY") == "1" {
		fmt.Fprintln(stderr, "agentroom memory: this turn is read-only")
		return 1
	}
	path := memoryPath(*workspace, agent)
	lines := memoryLines(readMemory(*workspace, agent))
	note := func(format string, a ...any) { fmt.Fprintf(stderr, format+"\n", a...) }

	switch cmd {
	case "add":
		fact := strings.Join(strings.Fields(strings.Join(fs.Args(), " ")), " ")
		if fact == "" {
			note("agentroom memory add: give the fact")
			return 2
		}
		if len(lines) >= memoryCap {
			note("agentroom memory: %s is at %d lines. Merge with forget or replace.", agent, memoryCap)
			return 1
		}
		lines = append(lines, fact)
		if err := writeMemory(path, lines); err != nil {
			note("agentroom memory: %v", err)
			return 1
		}
		fmt.Fprintf(stdout, "saved: %s\n", fact)
		return 0
	case "forget":
		needle := strings.TrimSpace(strings.Join(fs.Args(), " "))
		if needle == "" {
			note("agentroom memory forget: give the text")
			return 2
		}
		var keep, gone []string
		for _, l := range lines {
			if strings.Contains(l, needle) {
				gone = append(gone, l)
			} else {
				keep = append(keep, l)
			}
		}
		if len(gone) == 0 {
			note("agentroom memory: no line contains %q", needle)
			return 1
		}
		if err := writeMemory(path, keep); err != nil {
			note("agentroom memory: %v", err)
			return 1
		}
		for _, l := range gone {
			fmt.Fprintf(stdout, "forgot: %s\n", l)
		}
		return 0
	case "replace":
		var next []string
		for _, a := range fs.Args() {
			a = strings.TrimSpace(strings.ReplaceAll(a, "\n", " "))
			if a != "" {
				next = append(next, a)
			}
		}
		if len(next) > memoryCap {
			note("agentroom memory: %d lines is over %d. Merge further.", len(next), memoryCap)
			return 1
		}
		if err := writeMemory(path, next); err != nil {
			note("agentroom memory: %v", err)
			return 1
		}
		fmt.Fprintf(stdout, "rewrote %d lines\n", len(next))
		return 0
	default:
		note("usage: agentroom memory add|forget|replace …")
		return 2
	}
}

// memoryCmd answers /memory [agent]. A DM with no name shows that agent. Any other room
// with no name shows every agent. A file left after an agent left config still shows.
func (r *Room) memoryCmd(ctx context.Context, ans answer, arg string, chat Chat, replyTo int) {
	name := strings.TrimSpace(arg)
	if name == "" && chat.Kind == DMChat {
		name = chat.Name
	}
	if name == "" {
		var b strings.Builder
		names := r.agentNames()
		if len(names) == 0 {
			ans.about("memory", false).say(ctx, "No agents.", replyTo)
			return
		}
		for i, n := range names {
			if i > 0 {
				b.WriteString("\n\n")
			}
			fmt.Fprintf(&b, "%s\n%s", n, memoryText(r.cfg.WorkspaceRoot, n))
		}
		ans.about("memory", false).say(ctx, b.String(), replyTo)
		return
	}
	if !validMemoryAgent(name) {
		ans.about("memory", false).say(ctx, "No agent "+name+". Agents: "+strings.Join(r.agentNames(), ", ")+".", replyTo)
		return
	}
	_, configured := r.cfg.Agents[name]
	lines := memoryLines(readMemory(r.cfg.WorkspaceRoot, name))
	if !configured && len(lines) == 0 {
		ans.about("memory", false).say(ctx, "No agent "+name+". Agents: "+strings.Join(r.agentNames(), ", ")+".", replyTo)
		return
	}
	var text string
	if len(lines) == 0 {
		text = name + " has no memory yet. An agent saves with agentroom memory add \"fact\"."
	} else {
		text = strings.Join(lines, "\n")
	}
	if !configured {
		text = name + " is not in config.\n" + text
	}
	ans.about("memory · "+name, false).say(ctx, text, replyTo)
}

func memoryText(root, agent string) string {
	lines := memoryLines(readMemory(root, agent))
	if len(lines) == 0 {
		return "no memory yet"
	}
	return strings.Join(lines, "\n")
}
