package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

// Loops runs one Noodle loop per project. A loop lives in its own process group and is
// recorded in <project>/.agentroom/noodle.pid, so it keeps working while agentroom
// restarts and any agentroom instance can see or stop it. Whether a loop is running is
// always read from the live process, never from memory.
type Loops struct {
	cfg *Config
	mu  sync.Mutex // serializes Start so two taps can't launch two loops
}

func NewLoops(cfg *Config) *Loops { return &Loops{cfg: cfg} }

func (l *Loops) Running(project string) bool {
	dir, outbox, err := l.paths(project)
	return err == nil && loopPID(dir, outbox) != 0
}

// Since is when the project's loop started, as its pid file was written then, and whether one
// runs.
func (l *Loops) Since(project string) (time.Time, bool) {
	dir, outbox, err := l.paths(project)
	if err != nil || loopPID(dir, outbox) == 0 {
		return time.Time{}, false
	}
	fi, err := os.Stat(pidFile(dir))
	if err != nil {
		return time.Time{}, true
	}
	return fi.ModTime(), true
}

func (l *Loops) Start(project string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	dir, outbox, err := l.paths(project)
	if err != nil {
		return "", err
	}
	if loopPID(dir, outbox) != 0 {
		return "", fmt.Errorf("noodle is already running for %s", project)
	}
	ensureIgnored(dir)
	logPath := filepath.Join(dir, ".agentroom", "noodle.log")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(l.cfg.NoodleCmd[0], l.cfg.NoodleCmd[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "AGENTROOM_OUTBOX="+outbox, "AGENTROOM_PROJECT="+project,
		"NOODLE_NO_BROWSER=1", // a headless loop has nobody to open a browser for
		// The build stage runs it to land its item as one commit (skills/execute).
		"AGENTROOM_BACKLOG_BUNDLE="+filepath.Join(l.cfg.WorkspaceRoot, ".shared-adapters", "backlog-bundle"))
	if self, err := os.Executable(); err == nil { // the backlog adapters run this agentroom
		cmd.Env = append(cmd.Env, "AGENTROOM_BIN="+self)
	}
	// Noodle passes them on to its agents. Both go: a stage's `with` can pick either provider.
	cmd.Env = append(append(cmd.Env, l.cfg.ClaudeEnv(project)...), l.cfg.CodexEnv(project)...)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // so Stop also stops its agents
	if err := cmd.Start(); err != nil {
		logf.Close()
		return "", err
	}
	exited := make(chan struct{})
	go func() { // reap it if it exits while this agentroom is alive
		_ = cmd.Wait()
		close(exited)
		logf.Close()
	}()
	pid := strconv.Itoa(cmd.Process.Pid)
	if err := writeFileAtomic(pidFile(dir), []byte(pid)); err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // untracked loops are worse than none
		return "", fmt.Errorf("record noodle pid: %w", err)
	}
	// Until the child has exec'd, /proc still shows agentroom's own environment, so loopPID
	// can't recognize the loop yet. A child that dies in this window (a bad command, a loop
	// that refuses the repo) must not be reported as started: Kill 0 still succeeds on a
	// zombie the Wait above has not reaped, so the exit itself is the signal.
	died := func() bool {
		select {
		case <-exited:
			return true
		default:
			return false
		}
	}
	for deadline := time.Now().Add(2 * time.Second); loopPID(dir, outbox) == 0 && time.Now().Before(deadline); {
		if died() {
			return "", fmt.Errorf("noodle for %s exited. Log: %s", project, logPath)
		}
		time.Sleep(5 * time.Millisecond)
	}
	for deadline := time.Now().Add(200 * time.Millisecond); time.Now().Before(deadline); {
		if died() {
			return "", fmt.Errorf("noodle for %s exited. Log: %s", project, logPath)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if died() {
		return "", fmt.Errorf("noodle for %s exited. Log: %s", project, logPath)
	}
	return logPath, nil
}

// Stop asks the loop's whole process group to exit, and kills it if it's still the same
// loop 30 seconds later.
func (l *Loops) Stop(project string) error {
	dir, outbox, err := l.paths(project)
	if err != nil {
		return err
	}
	pid := loopPID(dir, outbox)
	if pid == 0 {
		return fmt.Errorf("noodle is not running for %s", project)
	}
	_ = syscall.Kill(-pid, syscall.SIGINT)
	go func() {
		time.Sleep(30 * time.Second)
		if loopPID(dir, outbox) == pid {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	}()
	return nil
}

var errNoAck = errors.New("Noodle hasn't confirmed it yet")

// ackTimeout is how long Review waits for the loop to confirm a decision.
var ackTimeout = 60 * time.Second

// Review sends a review decision ("merge" or "reject") for an order to the project's
// Noodle loop, the same way Noodle's web UI does: one JSON line appended to
// .noodle/control.ndjson while holding the lock the loop takes to read and clear that
// file. id must be unique per decision; Review returns the loop's verdict from
// control-ack.ndjson.
func (l *Loops) Review(ctx context.Context, project, action, orderID, id string) error {
	dir, outbox, err := l.paths(project)
	if err != nil {
		return err
	}
	if loopPID(dir, outbox) == 0 {
		return fmt.Errorf("Noodle isn't running for %s. Start it with /noodle start %s, then tap again", project, project)
	}
	runtime := filepath.Join(dir, ".noodle")
	line, _ := json.Marshal(map[string]any{"id": id, "action": action, "order_id": orderID, "at": time.Now().UTC()})
	if err := appendLocked(filepath.Join(runtime, "control.lock"), filepath.Join(runtime, "control.ndjson"), append(line, '\n')); err != nil {
		return err
	}

	deadline := time.Now().Add(ackTimeout)
	for {
		if ack, ok := findAck(filepath.Join(runtime, "control-ack.ndjson"), id); ok {
			if ack.Status != "ok" {
				return errors.New(ack.Message)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return errNoAck
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func appendLocked(lockPath, path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { // a just-started loop may not have made it yet
		return err
	}
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

type controlAck struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

func findAck(path, id string) (controlAck, bool) {
	raw, _ := os.ReadFile(path)
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var a controlAck
		if json.Unmarshal(line, &a) == nil && a.ID == id {
			return a, true
		}
	}
	return controlAck{}, false
}

func (l *Loops) paths(project string) (dir, outbox string, err error) {
	if dir, err = l.cfg.ProjectDir(project); err != nil {
		return "", "", err
	}
	outbox, err = l.cfg.OutboxDir(project)
	return dir, outbox, err
}

func pidFile(dir string) string { return filepath.Join(dir, ".agentroom", "noodle.pid") }

// loopPID returns the pid of the project's running Noodle loop, or 0. A pid file can be
// stale (the loop died, the machine rebooted and the pid was reused), so the pid only
// counts if that process still leads its own group and was started by agentroom for
// this outbox. Its environment is fixed at start, so it's a reliable fingerprint.
func loopPID(dir, outbox string) int {
	raw, err := os.ReadFile(pidFile(dir))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0
	}
	if pgid, err := syscall.Getpgid(pid); err != nil || pgid != pid {
		return 0
	}
	env, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	env = append([]byte{0}, env...) // so the first variable also matches "\x00NAME=…\x00"
	if err != nil || !bytes.Contains(env, []byte("\x00AGENTROOM_OUTBOX="+outbox+"\x00")) {
		return 0
	}
	return pid
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// noodleProvider is the provider the project's .noodle.toml routes Noodle's stages to by
// default: [routing.defaults] provider, or Claude, Noodle's own default, when it names none.
// agentroom only reads the file; it stays the one place Noodle's provider is set.
func (r *Room) noodleProvider(project string) (string, error) {
	dir, err := r.cfg.ProjectDir(project)
	if err != nil {
		return "", err
	}
	var conf struct {
		Routing struct {
			Defaults struct {
				Provider string `toml:"provider"`
			} `toml:"defaults"`
		} `toml:"routing"`
	}
	path := filepath.Join(dir, ".noodle.toml")
	if _, err := toml.DecodeFile(path, &conf); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s: %v", path, err)
	}
	return cmp(conf.Routing.Defaults.Provider, "claude"), nil
}

// noodleAccount says which provider and account the project's loop runs its stages on.
func (r *Room) noodleAccount(project, provider string) string {
	var env []string
	switch provider {
	case "claude":
		env = r.cfg.ClaudeEnv(project)
	case "codex":
		env = r.cfg.CodexEnv(project)
	default:
		return provider + ", with its own account"
	}
	name := map[string]string{"claude": "Claude", "codex": "Codex"}[provider]
	if env == nil {
		return "agentroom's default " + name + " account"
	}
	_, dir, _ := strings.Cut(env[0], "=")
	return name + " account " + dir
}
