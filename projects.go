package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// A project is any direct subfolder of workspace_root. Names are restricted so a chat
// message can never point an agent outside the workspace ("../", absolute paths, symlinks).
var projectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// ProjectDir returns the absolute, symlink-resolved path of a project, or an error
// if the name is invalid, the folder doesn't exist, or it resolves outside the root.
func (c *Config) ProjectDir(name string) (string, error) {
	if !projectName.MatchString(name) {
		return "", fmt.Errorf("invalid project name %q", name)
	}
	p, err := filepath.EvalSymlinks(filepath.Join(c.WorkspaceRoot, name))
	if err != nil {
		return "", fmt.Errorf("project %q not found in %s", name, c.WorkspaceRoot)
	}
	if filepath.Dir(p) != c.WorkspaceRoot {
		return "", fmt.Errorf("project %q points outside the workspace", name)
	}
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		return "", fmt.Errorf("project %q is not a directory", name)
	}
	return p, nil
}

// Projects lists subfolders of the workspace, marking git repos and running Noodle loops.
func (c *Config) Projects() []string {
	entries, _ := os.ReadDir(c.WorkspaceRoot)
	var out []string
	for _, e := range entries {
		if e.IsDir() && projectName.MatchString(e.Name()) && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// OutboxDir is where Noodle agents in that project drop Telegram messages.
func (c *Config) OutboxDir(project string) (string, error) {
	dir, err := c.ProjectDir(project)
	if err != nil {
		return "", err
	}
	out := filepath.Join(dir, ".agentroom", "outbox")
	return out, os.MkdirAll(out, 0o755)
}

// CreateProject makes a new folder with git init and a .gitignore entry for .agentroom/.
func (c *Config) CreateProject(name string) (string, error) {
	if !projectName.MatchString(name) {
		return "", fmt.Errorf("invalid project name %q", name)
	}
	dir := filepath.Join(c.WorkspaceRoot, name)
	if _, err := os.Stat(dir); err == nil {
		return "", fmt.Errorf("project %q already exists", name)
	}
	if err := os.MkdirAll(filepath.Join(dir, "docs", "features"), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".agentroom/\n"), 0o644); err != nil {
		return "", err
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		return "", fmt.Errorf("git init: %s", out)
	}
	return dir, nil
}

// ensureIgnored adds .agentroom/ to an existing repo's .gitignore once.
func ensureIgnored(dir string) {
	gi := filepath.Join(dir, ".gitignore")
	raw, _ := os.ReadFile(gi)
	if strings.Contains(string(raw), ".agentroom") {
		return
	}
	f, err := os.OpenFile(gi, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	if len(raw) > 0 && !strings.HasSuffix(string(raw), "\n") {
		f.WriteString("\n")
	}
	f.WriteString(".agentroom/\n")
}
