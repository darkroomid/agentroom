package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// tuiClient is the room as a screen attached to agentroom in the background sees it: the last
// snapshot agentroom sent, with the ops it hasn't taken in yet applied on top.
type tuiClient struct {
	conn  net.Conn
	build string        // the build of the agentroom attached to
	dirty chan struct{} // a snapshot came
	gone  chan struct{} // closed once the connection has ended
	left  atomic.Bool   // the screen ended it

	mu      sync.Mutex
	snap    tuiSnapshot
	pending []tuiOp // sent, not taken in yet, and showing on screen
	seq     int
	looked  tuiOp // the last look sent: one that says the same again isn't sent
	out     *json.Encoder
}

// dialTUI attaches to the agentroom serving cfg. It returns once the first snapshot has come.
func dialTUI(cfg *Config) (*tuiClient, error) {
	conn, err := net.Dial("unix", tuiSocket(cfg))
	if err != nil {
		return nil, err
	}
	c := &tuiClient{conn: conn, dirty: make(chan struct{}, 1), gone: make(chan struct{}), out: json.NewEncoder(conn)}
	in := bufio.NewScanner(conn)
	in.Buffer(make([]byte, 64<<10), 256<<20)
	var hello tuiFrame
	if !in.Scan() || json.Unmarshal(in.Bytes(), &hello) != nil || !in.Scan() || c.take(in.Bytes()) != nil {
		conn.Close()
		return nil, errors.New("agentroom in the background didn't answer")
	}
	c.build = hello.Build
	go func() {
		defer close(c.gone)
		defer c.signal()
		for in.Scan() && c.take(in.Bytes()) == nil {
			c.signal()
		}
	}()
	return c, nil
}

// take keeps the snapshot in frame, and the ops it doesn't ack yet.
func (c *tuiClient) take(frame []byte) error {
	var f tuiFrame
	if err := json.Unmarshal(frame, &f); err != nil || f.Snap == nil {
		return errors.New("not a snapshot")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snap = f.Snap.snapshot()
	kept := c.pending[:0]
	for _, op := range c.pending {
		if op.Seq > f.Snap.Ack {
			kept = append(kept, op)
		}
	}
	c.pending = kept
	return nil
}

func (c *tuiClient) signal() {
	select {
	case c.dirty <- struct{}{}:
	default:
	}
}

// send sends op to agentroom. One that shows on screen shows at once.
func (c *tuiClient) send(op tuiOp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	op.Seq = c.seq
	if op.local(&tuiSnapshot{seen: map[string]int{}}) {
		c.pending = append(c.pending, op)
	}
	_ = c.out.Encode(op) // a write that fails means agentroom has gone, which gone says
}

func (c *tuiClient) snapshot() tuiSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.snap
	s.seen = maps.Clone(s.seen) // the screen writes it
	if s.seen == nil {
		s.seen = map[string]int{}
	}
	for _, op := range c.pending {
		op.local(&s)
	}
	if time.Now().After(s.until) {
		s.status = ""
	}
	return s
}

func (c *tuiClient) changed() <-chan struct{} { return c.dirty }
func (c *tuiClient) sayTo(pane, text string, to int) {
	c.send(tuiOp{Op: "say", Pane: pane, Text: text, To: to})
}
func (c *tuiClient) tap(id int, data string) { c.send(tuiOp{Op: "tap", ID: id, Data: data}) }
func (c *tuiClient) answer(text string)      { c.send(tuiOp{Op: "answer", Text: text}) }
func (c *tuiClient) hush()                   { c.send(tuiOp{Op: "hush"}) }
func (c *tuiClient) show(pane string)        { c.send(tuiOp{Op: "show", Pane: pane}) }
func (c *tuiClient) closePanel()             { c.send(tuiOp{Op: "close"}) }
func (c *tuiClient) remove(id int)           { c.send(tuiOp{Op: "remove", ID: id}) }
func (c *tuiClient) menu()                   { c.send(tuiOp{Op: "menu"}) }
func (c *tuiClient) notice(text string)      { c.send(tuiOp{Op: "notice", Text: text}) }
func (c *tuiClient) leave() {
	c.left.Store(true)
	c.conn.Close()
}

func (c *tuiClient) look(pane string, n int) {
	op := tuiOp{Op: "look", Pane: pane, N: n}
	c.mu.Lock()
	same := c.looked == op
	c.looked = op
	c.mu.Unlock()
	if !same {
		c.send(op)
	}
}

// attachTUI shows the room of the agentroom serving cfg, which it starts in the background if
// none runs. Quitting the screen leaves that agentroom running.
func attachTUI(cfgPath string, cfg *Config) error {
	c, err := dialTUI(cfg)
	if err != nil {
		if err := startTUI(cfgPath, cfg); err != nil {
			return err
		}
		if c, err = dialTUI(cfg); err != nil {
			return err
		}
	}
	if own := buildID(); c.build != own {
		c.notice("⚠ The agentroom in the background is another build than this one. agentroom restart runs this one; its running turns end.")
	}
	p := tea.NewProgram(newTUIModel(c, cfg), tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus())
	go func() {
		<-c.gone
		p.Quit()
	}()
	_, err = p.Run()
	stopped := !c.left.Load() // the screen closed because agentroom went
	c.leave()
	if err != nil {
		return err
	}
	if stopped {
		fmt.Fprintln(os.Stderr, "agentroom has stopped.")
	} else {
		fmt.Fprintln(os.Stderr, "agentroom keeps running in the background, with its agents. agentroom stop stops it.")
	}
	return nil
}

// startTUI starts agentroom for cfg in the background, in a session of its own so closing this
// terminal doesn't stop it, and waits until a screen can attach. Its output goes to its log.
func startTUI(cfgPath string, cfg *Config) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(cfgPath)
	if err != nil {
		return err
	}
	logPath := filepath.Join(filepath.Dir(cfg.StateFile), "agentroom.log")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(self, "serve", abs)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if conn, err := net.Dial("unix", tuiSocket(cfg)); err == nil {
			conn.Close()
			return nil
		}
		select {
		case err := <-exited:
			return fmt.Errorf("agentroom stopped as it started (%v); its log is %s", err, logPath)
		case <-time.After(50 * time.Millisecond):
		}
	}
	return fmt.Errorf("agentroom didn't start within 15s; its log is %s", logPath)
}

// waitUnlocked waits until no agentroom holds cfg's lock: the one stopping has exited.
func waitUnlocked(cfg *Config) error {
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		f, err := os.OpenFile(tuiLockFile(cfg), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		f.Close() // closing lets the lock go
		if err == nil {
			return nil
		}
	}
	return errors.New("the agentroom stopping still runs after 60s")
}
