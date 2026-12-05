package main

import (
	"context"
	"slices"
	"sort"
	"strings"
)

// A group is a named room of agents the person invited. Like a DM, it works in the workspace,
// or in the project /use picked for it. Only a front end with rooms besides projects' has
// groups: the terminal's.

// rooms is a front end with DMs and groups.
type rooms interface {
	// Move moves room from's messages to room to, or drops them when to is "". The room calls
	// it before its state forgets from.
	Move(from, to string)
}

// GroupNames are the groups, sorted.
func (s *State) GroupNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.Groups))
	for name := range s.Groups {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Members are a group's agents, sorted, and whether the group exists.
func (s *State) Members(group string) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	members, ok := s.Groups[group]
	return slices.Clone(members), ok
}

// SetMembers makes group hold agents, creating it if it's new.
func (s *State) SetMembers(group string, agents []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Groups == nil {
		s.Groups = map[string][]string{}
	}
	agents = append([]string{}, agents...)
	sort.Strings(agents)
	s.Groups[group] = slices.Compact(agents)
	s.save()
}

// MoveGroup renames group from to to: its members, its project, its agents' sessions and read
// marks, and its transcript lines. With to "", it deletes them all. A deleted line keeps its place, emptied, so
// the read marks of other rooms still point at the right line.
func (s *State) MoveGroup(from, to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fromKey, toKey := Chat{GroupChat, from}.Key(), ""
	if to != "" {
		toKey = Chat{GroupChat, to}.Key()
		s.Groups[to] = s.Groups[from]
	}
	delete(s.Groups, from)
	if project, ok := s.Rooms[fromKey]; ok && to != "" {
		s.Rooms[toKey] = project
	}
	delete(s.Rooms, fromKey)
	rekey(s.Sessions, fromKey, toKey)
	rekey(s.LastSeen, fromKey, toKey)
	for i, e := range s.Log {
		switch {
		case e.Project != fromKey:
		case to == "":
			s.Log[i] = Entry{At: e.At}
		default:
			s.Log[i].Project = toKey
		}
	}
	s.save()
}

// RoomProject is the project a DM's or a group's room works in, "" for the workspace.
func (s *State) RoomProject(room string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Rooms[room]
}

// SetRoomProject makes a DM's or a group's room work in project, "" for the workspace. When that
// changes, the room's sessions go: Claude Code keeps a session per folder, so none would resume
// in the new one. The transcript and read marks stay, so the next turn still reads what's new.
func (s *State) SetRoomProject(room, project string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Rooms[room] == project {
		return
	}
	if s.Rooms == nil {
		s.Rooms = map[string]string{}
	}
	s.Rooms[room] = project
	if project == "" {
		delete(s.Rooms, room)
	}
	rekey(s.Sessions, room, "")
	s.save()
}

// rekey moves m's "agent@from" entries to "agent@to", or drops them when to is "".
func rekey[V any](m map[string]V, from, to string) {
	for k, v := range m {
		if agent, ok := strings.CutSuffix(k, "@"+from); ok {
			delete(m, k)
			if to != "" {
				m[key(agent, to)] = v
			}
		}
	}
}

// members are a group's agents that are still configured, sorted.
func (r *Room) members(group string) []string {
	members, _ := r.state.Members(group)
	return slices.DeleteFunc(members, func(name string) bool { return r.cfg.Agents[name] == nil })
}

// inChat reports whether agent takes part in chat: every agent does in a project's room, the
// one agent of a DM, a group's members.
func (r *Room) inChat(chat Chat, agent string) bool {
	switch chat.Kind {
	case DMChat:
		return agent == chat.Name
	case GroupChat:
		return slices.Contains(r.members(chat.Name), agent)
	}
	return true
}

// groupCmd answers /group <name> [agent …], which makes a group or adds to one and opens it;
// /invite and /remove <agent …> in a group; /rename <group> <name>; and /ungroup <group>.
func (r *Room) groupCmd(ctx context.Context, ui rooms, cmd, arg string, here Chat, replyTo int) {
	args := strings.Fields(arg)
	switch cmd {
	case "/rename", "/ungroup":
		r.moveGroup(ctx, ui, cmd, args, replyTo)
		return
	case "/group":
		if len(args) == 0 || !projectName.MatchString(args[0]) {
			r.say(ctx, "Usage: /group <name> [agent …]. A name is letters, digits, '.', '_' and '-'.", replyTo)
			return
		}
		here, args = Chat{GroupChat, args[0]}, args[1:]
	default:
		if here.Kind != GroupChat || len(args) == 0 {
			r.say(ctx, "Usage: "+cmd+" <agent> … in a group. /group <name> makes one.", replyTo)
			return
		}
	}
	for _, name := range args {
		if r.cfg.Agents[name] == nil {
			r.say(ctx, "❌ No agent "+name+". Agents: "+strings.Join(r.agentNames(), ", "), replyTo)
			return
		}
	}
	members, _ := r.state.Members(here.Name)
	if cmd == "/remove" {
		members = slices.DeleteFunc(members, func(m string) bool { return slices.Contains(args, m) })
	} else {
		members = append(members, args...)
	}
	r.state.SetMembers(here.Name, members)
	text := "👥 " + here.Name + ": " + strings.Join(r.members(here.Name), ", ") + ". @name picks one; else the default agent answers, or the first."
	if len(r.members(here.Name)) == 0 {
		text = "👥 " + here.Name + " has nobody yet. /invite <agent> … adds agents."
	}
	r.ui.Post(ctx, Post{As: r.cfg.Listener, Project: here.Key(), Text: text, Open: cmd == "/group"})
}

// moveGroup answers /rename <group> <name> and /ungroup <group>. Neither runs while an agent works
// in the group, so no answer lands in a room that is gone.
func (r *Room) moveGroup(ctx context.Context, ui rooms, cmd string, args []string, replyTo int) {
	usage := "Usage: /ungroup <group>"
	from, to := Chat{GroupChat, ""}, Chat{GroupChat, ""}
	if cmd == "/rename" {
		usage = "Usage: /rename <group> <new name>. A name is letters, digits, '.', '_' and '-'."
		if len(args) == 2 && projectName.MatchString(args[1]) {
			from.Name, to.Name = args[0], args[1]
		}
	} else if len(args) == 1 {
		from.Name = args[0]
	}
	_, exists := r.state.Members(from.Name)
	_, taken := r.state.Members(to.Name)
	busy := r.working(from.Key())
	switch {
	case from.Name == "":
		r.say(ctx, usage, replyTo)
	case !exists:
		r.say(ctx, "❌ No group "+from.Name+".", replyTo)
	case taken:
		r.say(ctx, "❌ There is a group "+to.Name+" already.", replyTo)
	case busy != "":
		r.say(ctx, busy+" is still working in "+from.Name+", try again when it's done.", replyTo)
	case to.Name == "":
		ui.Move(from.Key(), "")
		r.state.MoveGroup(from.Name, "")
		r.say(ctx, "🗑 Deleted the group "+from.Name+".", replyTo)
	default:
		ui.Move(from.Key(), to.Key())
		r.state.MoveGroup(from.Name, to.Name)
		r.say(ctx, "✏️ "+from.Name+" is "+to.Name+" now.", replyTo)
	}
}
