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
	// Open shows room (Chat.Key) now.
	Open(room string)
}

// nobodyHere is what an empty group says to a message: in its room, where it draws in place of
// its members' messages, and as a notice to a message typed there. Groups are the terminal's,
// where i invites.
const nobodyHere = "Nobody here yet. i invites agents."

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
// marks, and its transcript lines. With to "", it deletes them all. A deleted line keeps its
// place, emptied, so the read marks of other rooms still point at the right line.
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
func (r *Room) members(group string) []string { return groupMembers(r.cfg, r.state, group) }

func groupMembers(cfg *Config, state *State, group string) []string {
	members, _ := state.Members(group)
	return slices.DeleteFunc(members, func(name string) bool { return cfg.Agents[name] == nil })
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

// agentNamed is the agent tok names: its name or its handle, with or without an @, in any case.
func (r *Room) agentNamed(tok string) (string, bool) {
	tok = strings.TrimPrefix(tok, "@")
	if r.cfg.Agents[tok] != nil {
		return tok, true
	}
	for _, name := range r.agentNames() {
		if strings.EqualFold(name, tok) || strings.EqualFold(r.cfg.Agents[name].Handle(), tok) {
			return name, true
		}
	}
	return "", false
}

// handle is how the chat names agent: an @ and its handle.
func (r *Room) handle(agent string) string { return "@" + r.cfg.Agents[agent].Handle() }

// handles are agents as the chat names them, joined by ", ".
func (r *Room) handles(agents []string) string {
	named := make([]string, len(agents))
	for i, a := range agents {
		named[i] = r.handle(a)
	}
	return strings.Join(named, ", ")
}

// groupCmd answers /group <name> [agent …], which makes a group or adds to one and opens it;
// /invite and /remove <agent …> in a group; /rename <group> <name>; /ungroup <group>; and
// /members. An agent is its name or its @handle. Only a group's own room hears who its members
// are: from elsewhere, /group with an existing group's name changes nothing.
func (r *Room) groupCmd(ctx context.Context, ui rooms, ans answer, cmd, arg string, here Chat, replyTo int) {
	args := strings.Fields(arg)
	switch cmd {
	case "/rename", "/ungroup":
		r.moveGroup(ctx, ui, ans, cmd, args, replyTo)
		return
	case "/members":
		r.listMembers(ctx, ans, here, replyTo)
		return
	case "/group":
		if len(args) == 0 || !projectName.MatchString(args[0]) {
			ans.say(ctx, "Usage: /group <name> [agent …]. A name is letters, digits, '.', '_' and '-'.", replyTo)
			return
		}
		group := Chat{GroupChat, args[0]}
		if _, exists := r.state.Members(group.Name); exists && group != here {
			ans.say(ctx, "There is a group "+group.Name+" already. Open it to invite agents.", replyTo)
			return
		}
		here, args = group, args[1:]
	default:
		if here.Kind != GroupChat || len(args) == 0 {
			ans.say(ctx, "Usage: "+cmd+" <agent> … in a group. /group <name> makes one.", replyTo)
			return
		}
	}
	var agents []string
	for _, tok := range args {
		name, ok := r.agentNamed(tok)
		if !ok {
			ans.say(ctx, "❌ No agent "+tok+". Agents: "+r.handles(r.agentNames()), replyTo)
			return
		}
		agents = append(agents, name)
	}
	members, _ := r.state.Members(here.Name)
	if cmd == "/remove" {
		members = slices.DeleteFunc(members, func(m string) bool { return slices.Contains(agents, m) })
	} else {
		members = append(members, agents...)
	}
	r.state.SetMembers(here.Name, members)
	if cmd == "/group" {
		ui.Open(here.Key())
	}
	if members := r.members(here.Name); len(members) > 0 {
		ans.say(ctx, "👥 "+here.Name+": "+r.handles(members)+". @name asks one.", replyTo)
	} else {
		ans.say(ctx, "👥 "+here.Name+" has nobody yet.", replyTo)
	}
}

// listMembers answers /members in a group's room: a line per member, as "@handle (name)" when
// they differ, marked while its turn runs there, then where the group works, with a button per
// member that removes it. It lists only the group it's typed in, so it takes no name, and
// anywhere else it names no group or agent.
func (r *Room) listMembers(ctx context.Context, ans answer, here Chat, replyTo int) {
	if here.Kind != GroupChat {
		ans.as(asNotice).say(ctx, "/members works in a group room.", replyTo)
		return
	}
	lines := []string{"👥 " + here.Name + ":"}
	var buttons []Button
	for _, name := range r.members(here.Name) {
		line := r.handle(name)
		if r.cfg.Agents[name].Handle() != name {
			line += " (" + name + ")"
		}
		if r.busy(name, here.Key()) {
			line += " ⏳ working"
		}
		lines = append(lines, line)
		if b, ok := tap("➖ "+r.handle(name), "-", "remove."+name); ok {
			buttons = append(buttons, b)
		}
	}
	if len(lines) == 1 {
		lines = append(lines, "Nobody yet. /invite <agent> … adds agents.")
	}
	lines = append(lines, "Works in "+cmp(r.state.RoomProject(here.Key()), "the workspace")+".")
	ans.about("members · "+here.Name, true).sayWith(ctx, strings.Join(lines, "\n"), tapRows(3, buttons...), replyTo)
}

// moveGroup answers /rename <group> <name> and /ungroup <group>. Neither runs while an agent works
// in the group, so no answer lands in a room that is gone.
func (r *Room) moveGroup(ctx context.Context, ui rooms, ans answer, cmd string, args []string, replyTo int) {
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
	busy := r.working(from.Key()) != ""
	switch {
	case from.Name == "":
		ans.say(ctx, usage, replyTo)
	case !exists:
		ans.say(ctx, "❌ No group "+from.Name+".", replyTo)
	case taken:
		ans.say(ctx, "❌ There is a group "+to.Name+" already.", replyTo)
	case busy: // it may be typed outside the group, so it names no member
		ans.say(ctx, "An agent is still working in "+from.Name+", try again when it's done.", replyTo)
	case to.Name == "":
		r.relocate(ui, from, "")
		ans.say(ctx, "🗑 Deleted the group "+from.Name+".", replyTo)
	default:
		r.relocate(ui, from, to.Name)
		ans.say(ctx, "✏️ "+from.Name+" is "+to.Name+" now.", replyTo)
	}
}

// relocate moves group from's room to the group named to, or deletes it when to is "". The
// terminal applies that and the open room under one lock. Another front end moves its messages
// first, while from is still in the room list, and then forgets from.
func (r *Room) relocate(ui rooms, from Chat, to string) {
	key := ""
	if to != "" {
		key = Chat{GroupChat, to}.Key()
	}
	if screen, ok := ui.(*tui); ok {
		screen.move(from.Key(), key, func() { r.state.MoveGroup(from.Name, to) })
		return
	}
	ui.Move(from.Key(), key)
	r.state.MoveGroup(from.Name, to)
}
