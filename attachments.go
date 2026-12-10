package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// maxAttach is the largest file the room will keep. A bigger one is refused before it
// lands in the inbox, and the room is told.
const maxAttach = 20 << 20

var errTooBig = errors.New("file is over 20 MB")

func overSizeLine(name string) string {
	return "❌ " + name + " is over 20 MB."
}

// safeFileName is the base name, so a name cannot climb out of the inbox folder.
// A photo arrives with no name; the caller passes photo.jpg for that.
func safeFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}

// inboxPath is <workspace>/.agentroom/inbox/<room>/<message id>-<name>.
// room is a chat key. A slash or ".." in it is refused, so the file stays in that folder.
func inboxPath(root, room string, msgID int, name string) (string, error) {
	if room == "" || strings.Contains(room, "/") || strings.Contains(room, "\\") || strings.Contains(room, "..") {
		return "", errors.New("no room for the attachment")
	}
	return filepath.Join(root, ".agentroom", "inbox", room, strconv.Itoa(msgID)+"-"+safeFileName(name)), nil
}

// saveInbox writes src into the room's inbox. declared is a size the sender already
// stated: over the cap, nothing is read and nothing is written. A body that crosses
// the cap is deleted, partial file included.
func saveInbox(root, room string, msgID int, name string, declared int64, src io.Reader) (string, error) {
	if declared > maxAttach {
		return "", errTooBig
	}
	dest, err := inboxPath(root, room, msgID, name)
	if err != nil {
		return "", err
	}
	if err := writeLimited(dest, src, maxAttach); err != nil {
		return "", err
	}
	return dest, nil
}

// writeLimited writes src to dest by a temp file and a rename. Over limit, the temp
// file is removed and dest is left untouched.
func writeLimited(dest string, src io.Reader, limit int64) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := dest + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(src, limit+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || n > limit {
		os.Remove(tmp)
		if n > limit {
			return errTooBig
		}
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	return os.Rename(tmp, dest)
}

// copyInbox copies a local file into the inbox. A size over the cap is refused
// from the directory entry, so a sparse file is not read.
func copyInbox(root, room string, msgID int, srcPath string) (string, error) {
	st, err := os.Stat(srcPath)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("not a file")
	}
	if st.Size() > maxAttach {
		return "", errTooBig
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return saveInbox(root, room, msgID, filepath.Base(srcPath), st.Size(), f)
}

// attachCmd is /attach <path> [text]. The file is copied into the inbox and the
// remaining text starts a turn the way a typed message does. Errors are notices.
// The agent's reply is the only success.
func (r *Room) attachCmd(ctx context.Context, ans answer, arg string, chat Chat, who string, replyTo int) {
	path, text, _ := strings.Cut(strings.TrimSpace(arg), " ")
	path = strings.TrimSpace(path)
	text = strings.TrimSpace(text)
	if path == "" {
		ans.say(ctx, "Usage: /attach <path> [text]", replyTo)
		return
	}
	room := r.attachRoom(chat, replyTo, text)
	if room.Name == "" && room.Kind == ProjectChat {
		ans.say(ctx, r.noProject(), replyTo)
		return
	}
	base := r.cfg.WorkspaceRoot
	if room.Kind == ProjectChat {
		dir, err := r.cfg.ProjectDir(room.Name)
		if err != nil {
			ans.say(ctx, "❌ "+err.Error(), replyTo)
			return
		}
		base = dir
	}
	src := path
	if !filepath.IsAbs(path) {
		src = filepath.Join(base, path)
	}
	saved, err := copyInbox(r.cfg.WorkspaceRoot, room.Key(), replyTo, src)
	if err != nil {
		ans.say(ctx, attachErr(path, err), replyTo)
		return
	}
	in := Inbound{Msg: replyTo, From: who, Text: text, Files: []string{saved}, Chat: room}
	r.noteFiles(room, in)
	r.routeMessage(ctx, in, room)
}

// attachRoom is the room the attached file belongs to: the room the command was
// typed in, or the project a #tag in the message names.
func (r *Room) attachRoom(chat Chat, msg int, text string) Chat {
	if chat.Kind != ProjectChat {
		return chat
	}
	chat.Name = r.projectHere(msg)
	if mt := projectTag.FindStringSubmatch(text); mt != nil {
		if _, err := r.cfg.ProjectDir(mt[1]); err == nil {
			chat.Name = mt[1]
		}
	}
	return chat
}

func attachErr(path string, err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "❌ No file " + path + "."
	case errors.Is(err, errTooBig):
		return overSizeLine(safeFileName(path))
	case err.Error() == "not a file":
		return "❌ " + path + " is not a file."
	default:
		return "❌ " + err.Error()
	}
}
