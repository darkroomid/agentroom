package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
)

// agentroom with the terminal front end runs in the background, and screens attach to it at
// its socket. Quitting a screen leaves agentroom and its agents' turns running.

// tuiSocket is where screens attach to agentroom for cfg: next to its state.
func tuiSocket(cfg *Config) string {
	return filepath.Join(filepath.Dir(cfg.StateFile), "agentroom.sock")
}

// tuiLockFile is held by the agentroom serving cfg for as long as it runs.
func tuiLockFile(cfg *Config) string {
	return filepath.Join(filepath.Dir(cfg.StateFile), "agentroom.lock")
}

var errAlreadyServing = errors.New("agentroom is already running in the background")

// listenTUI takes the lock only one agentroom serving cfg can hold, and listens at the socket.
// The lock lasts until lock is closed, which the caller does as it exits. A socket left by an
// agentroom that died is replaced. Only this user can attach.
func listenTUI(cfg *Config) (ln net.Listener, lock *os.File, err error) {
	lock, err = os.OpenFile(tuiLockFile(cfg), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil, errAlreadyServing
		}
		return nil, nil, err
	}
	path := tuiSocket(cfg)
	os.Remove(path)
	if ln, err = net.Listen("unix", path); err == nil {
		if err = os.Chmod(path, 0o600); err == nil {
			return ln, lock, nil
		}
		ln.Close()
	}
	lock.Close()
	return nil, nil, err
}

// serve shows the room to each screen that attaches at ln, until ctx ends. Then it waits for
// the turns the screens started, and lets them go: a screen sees its agentroom has stopped once
// nothing is left running.
func (t *tui) serve(ctx context.Context, ln net.Listener) {
	build := buildID()
	var mu sync.Mutex
	screens := map[*tuiScreen]bool{}
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	go func() { // every screen redraws on a change
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.dirty:
			}
			mu.Lock()
			for s := range screens {
				s.wake()
			}
			mu.Unlock()
		}
	}()
	var conns sync.WaitGroup
	for {
		conn, err := ln.Accept()
		if err != nil {
			break
		}
		s := &tuiScreen{conn: conn, woken: make(chan struct{}, 1)}
		mu.Lock()
		screens[s] = true
		mu.Unlock()
		conns.Go(func() {
			s.run(ctx, t, build)
			mu.Lock()
			delete(screens, s)
			mu.Unlock()
		})
	}
	t.ins.Wait()
	mu.Lock()
	for s := range screens {
		s.conn.Close()
	}
	mu.Unlock()
	conns.Wait()
	os.Remove(ln.Addr().String())
}

// tuiScreen is a screen attached to agentroom.
type tuiScreen struct {
	conn  net.Conn
	woken chan struct{} // something changed since the last snapshot it got
	ack   atomic.Int64  // the last op taken in from it
}

func (s *tuiScreen) wake() {
	select {
	case s.woken <- struct{}{}:
	default:
	}
}

// run sends the screen its snapshots while it takes in its ops, until it goes or agentroom
// stops.
func (s *tuiScreen) run(ctx context.Context, t *tui, build string) {
	defer s.conn.Close()
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		in := bufio.NewScanner(s.conn)
		in.Buffer(make([]byte, 64<<10), 16<<20)
		for in.Scan() {
			var op tuiOp
			if err := json.Unmarshal(in.Bytes(), &op); err != nil {
				log.Printf("screen: %v", err)
				return
			}
			if starts := op.Op == "say" || op.Op == "tap"; !starts || ctx.Err() == nil { // no new turn once stopping
				op.apply(t, t.stop)
			}
			s.ack.Store(int64(op.Seq))
			s.wake() // so the screen hears it was taken in
		}
	}()
	out := json.NewEncoder(s.conn)
	if err := out.Encode(tuiFrame{Build: build}); err != nil {
		return
	}
	for {
		ack := int(s.ack.Load()) // before the snapshot, which then has at least what it acks
		if err := out.Encode(tuiFrame{Snap: toWireSnap(t.snapshot(), ack)}); err != nil {
			return
		}
		select {
		case <-s.woken:
		case <-gone:
			return
		}
	}
}

// stopTUI asks the agentroom serving cfg to stop, and waits until it has exited: its agents'
// turns end first.
func stopTUI(cfg *Config) error {
	c, err := dialTUI(cfg)
	if err != nil {
		return fmt.Errorf("agentroom isn't running in the background")
	}
	c.send(tuiOp{Op: "stop"})
	fmt.Fprintln(os.Stderr, "agentroom: stopping; waiting for agent turns to end")
	<-c.gone
	return waitUnlocked(cfg) // it has exited
}
