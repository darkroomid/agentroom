package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Entry is one line of the shared group transcript (humans and agents).
type Entry struct {
	At      time.Time `json:"at"`
	Project string    `json:"project"`
	Author  string    `json:"author"` // "@alice" or "product"
	Text    string    `json:"text"`
}

// State keeps the active project, per-(agent,project) Claude sessions, and a rolling
// transcript so each agent is told what was said since its last turn in that project.
type State struct {
	mu       sync.Mutex
	path     string
	Active   string            `json:"active"`    // project the team is working on now
	Sessions map[string]string `json:"sessions"`  // "agent@project" -> claude session_id
	LastSeen map[string]int    `json:"last_seen"` // "agent@project" -> transcript index
	Log      []Entry           `json:"log"`
	Offset   int               `json:"offset"`           // index of Log[0] in the full history
	Topics   map[string]int    `json:"topics,omitempty"` // project -> its forum topic (thread ID)
}

const maxLog = 500

func key(agent, project string) string { return agent + "@" + project }

func LoadState(path string) *State {
	s := &State{Sessions: map[string]string{}, LastSeen: map[string]int{}}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, s)
	}
	if s.Sessions == nil {
		s.Sessions = map[string]string{}
	}
	if s.LastSeen == nil {
		s.LastSeen = map[string]int{}
	}
	if s.Topics == nil {
		s.Topics = map[string]int{}
	}
	s.path = path
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		log.Printf("state: %v", err)
	}
	return s
}

func (s *State) ActiveProject() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Active
}

func (s *State) SetActive(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Active = p
	s.save()
}

func (s *State) Append(project, author, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Log = append(s.Log, Entry{At: time.Now(), Project: project, Author: author, Text: text})
	if len(s.Log) > maxLog {
		drop := len(s.Log) - maxLog
		s.Log = s.Log[drop:]
		s.Offset += drop
	}
	s.save()
}

// Pending returns this project's transcript lines the agent hasn't seen yet, plus the
// position to pass to MarkSeen once the agent has actually answered them. Nothing is
// marked here, so a failed run shows the same lines again next turn.
func (s *State) Pending(agent, project string) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := s.LastSeen[key(agent, project)] - s.Offset
	if start < 0 {
		start = 0
	}
	out := ""
	for _, e := range s.Log[start:] {
		if e.Project == project {
			out += fmt.Sprintf("[%s] %s: %s\n", e.At.Format("15:04"), e.Author, e.Text)
		}
	}
	return out, s.Offset + len(s.Log)
}

// Seen is the last n lines of this project's transcript the agent has already seen: what a
// fresh session starts from, so it doesn't lose the thread.
func (s *State) Seen(agent, project string, n int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	end := min(s.LastSeen[key(agent, project)]-s.Offset, len(s.Log))
	var lines []string
	for i := end - 1; i >= 0 && len(lines) < n; i-- {
		if e := s.Log[i]; e.Project == project {
			lines = append(lines, fmt.Sprintf("[%s] %s: %s\n", e.At.Format("Jan 2 15:04"), e.Author, e.Text))
		}
	}
	slices.Reverse(lines)
	return strings.Join(lines, "")
}

func (s *State) MarkSeen(agent, project string, upto int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(agent, project)
	if upto > s.LastSeen[k] {
		s.LastSeen[k] = upto
		s.save()
	}
}

func (s *State) Session(agent, project string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Sessions[key(agent, project)]
}

func (s *State) SetSession(agent, project, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" {
		delete(s.Sessions, key(agent, project))
	} else {
		s.Sessions[key(agent, project)] = id
	}
	s.save()
}

func (s *State) save() {
	raw, _ := json.MarshalIndent(s, "", "  ")
	tmp := s.path + ".tmp"
	err := os.WriteFile(tmp, raw, 0o600)
	if err == nil {
		err = os.Rename(tmp, s.path)
	}
	if err != nil { // sessions and the active project would be lost on restart
		log.Printf("state: save %s: %v", s.path, err)
	}
}

// Transcript is a copy of the rolling transcript, oldest first.
func (s *State) Transcript() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Entry(nil), s.Log...)
}
