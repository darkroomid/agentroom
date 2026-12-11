package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// fakeTelegram records sendMessage texts and setMyCommands calls. When failing is set
// it rejects both.
type fakeTelegram struct {
	mu         sync.Mutex
	failing    bool
	sent       []string
	markups    []string            // reply_markup of each sent message ("" if none)
	replyTo    []int               // message each sent message replies to (0 if none); message N gets ID 1000+N
	threads    []int               // forum topic each sent message went to (0 if none)
	myCommands []map[string]string // form fields of each setMyCommands call
	answers    []string            // text of each answerCallbackQuery ("" for a silent one)
	cleared    []string            // message_id of each editMessageReplyMarkup without reply_markup
	forum      bool                // getChat reports Topics on
	topics     []string            // name of each createForumTopic call; topic N gets thread 900+N
	noTopics   bool                // createForumTopic is refused (no "Manage topics" right)
	gone       map[int]string      // thread -> the error sendMessage gets there ("thread not found", "TOPIC_CLOSED")
	parseModes []string            // parse_mode of each sent message ("" for plain text)
	rejectHTML bool                // sendMessage refuses parse_mode=HTML as unparsable
	docs       []fakeDoc           // each sendDocument; document N gets message ID 5000+N
	files      map[string]fakeFile // file_id -> the bytes getFile and the file URL serve
	gotFile    []string            // file_id of each getFile call
	served     []string            // file_path of each file download
}

// fakeFile is one Telegram file. huge streams past the 20 MB cap without storing it.
type fakeFile struct {
	path string
	body []byte
	huge bool
}

type fakeDoc struct {
	name, content, caption, markup string
	thread, replyTo                int
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/getUpdates") { // a long poll that finds nothing
		time.Sleep(50 * time.Millisecond)
		w.Write([]byte(`{"ok":true,"result":[]}`))
		return
	}
	if strings.Contains(r.URL.Path, "/file/bot") {
		f.serveFile(w, r)
		return
	}
	_ = r.ParseMultipartForm(1 << 20)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case (strings.HasSuffix(r.URL.Path, "/sendMessage") || strings.HasSuffix(r.URL.Path, "/setMyCommands")) && f.failing:
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: boom"}`))
	case strings.HasSuffix(r.URL.Path, "/sendMessage") && f.gone[atoi(r.FormValue("message_thread_id"))] != "":
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"ok":false,"error_code":400,"description":"Bad Request: %s"}`, f.gone[atoi(r.FormValue("message_thread_id"))])
	case strings.HasSuffix(r.URL.Path, "/createForumTopic") && f.noTopics:
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: not enough rights to create a topic"}`))
	case strings.HasSuffix(r.URL.Path, "/createForumTopic"):
		f.topics = append(f.topics, r.FormValue("name"))
		fmt.Fprintf(w, `{"ok":true,"result":{"message_thread_id":%d,"name":%q,"icon_color":0}}`, 900+len(f.topics), r.FormValue("name"))
	case strings.HasSuffix(r.URL.Path, "/getChat"):
		fmt.Fprintf(w, `{"ok":true,"result":{"id":1,"type":"supergroup","is_forum":%t}}`, f.forum)
	case strings.HasSuffix(r.URL.Path, "/sendMessage") && f.rejectHTML && r.FormValue("parse_mode") == "HTML":
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities: unexpected end tag"}`))
	case strings.HasSuffix(r.URL.Path, "/sendMessage"):
		f.sent = append(f.sent, r.FormValue("text"))
		f.parseModes = append(f.parseModes, r.FormValue("parse_mode"))
		f.markups = append(f.markups, r.FormValue("reply_markup"))
		var reply struct {
			MessageID int `json:"message_id"`
		}
		json.Unmarshal([]byte(r.FormValue("reply_parameters")), &reply)
		f.replyTo = append(f.replyTo, reply.MessageID)
		thread, _ := strconv.Atoi(r.FormValue("message_thread_id"))
		f.threads = append(f.threads, thread)
		fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"date":0,"chat":{"id":1,"type":"group"}}}`, 1000+len(f.sent))
	case strings.HasSuffix(r.URL.Path, "/sendDocument"):
		d := fakeDoc{caption: r.FormValue("caption"), markup: r.FormValue("reply_markup"), thread: atoi(r.FormValue("message_thread_id"))}
		var reply struct {
			MessageID int `json:"message_id"`
		}
		json.Unmarshal([]byte(r.FormValue("reply_parameters")), &reply)
		d.replyTo = reply.MessageID
		if fh := r.MultipartForm.File["document"]; len(fh) > 0 {
			d.name = fh[0].Filename
			if f, err := fh[0].Open(); err == nil {
				raw, _ := io.ReadAll(f)
				d.content = string(raw)
				f.Close()
			}
		}
		f.docs = append(f.docs, d)
		fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"date":0,"chat":{"id":1,"type":"group"}}}`, 5000+len(f.docs))
	case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
		f.answers = append(f.answers, r.FormValue("text"))
		w.Write([]byte(`{"ok":true,"result":true}`))
	case strings.HasSuffix(r.URL.Path, "/editMessageReplyMarkup"):
		if r.FormValue("reply_markup") == "" {
			f.cleared = append(f.cleared, r.FormValue("message_id"))
		}
		w.Write([]byte(`{"ok":true,"result":true}`))
	case strings.HasSuffix(r.URL.Path, "/getFile"):
		id := r.FormValue("file_id")
		f.gotFile = append(f.gotFile, id)
		file, ok := f.files[id]
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: file not found"}`))
			break
		}
		fmt.Fprintf(w, `{"ok":true,"result":{"file_id":%q,"file_path":%q}}`, id, file.path)
	case strings.HasSuffix(r.URL.Path, "/setMyCommands"):
		f.myCommands = append(f.myCommands, map[string]string{
			"commands": r.FormValue("commands"), "scope": r.FormValue("scope")})
		w.Write([]byte(`{"ok":true,"result":true}`))
	default:
		w.Write([]byte(`{"ok":true,"result":true}`))
	}
}

// addFile makes getFile return path and serves body where FileDownloadLink fetches it.
func (f *fakeTelegram) addFile(id, path string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[string]fakeFile{}
	}
	f.files[id] = fakeFile{path: path, body: body}
}

// addHugeFile is addFile whose download streams past the 20 MB cap, a chunk at a time.
func (f *fakeTelegram) addHugeFile(id, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[string]fakeFile{}
	}
	f.files[id] = fakeFile{path: path, huge: true}
}

func (f *fakeTelegram) fileGets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.gotFile...)
}

func (f *fakeTelegram) servedFiles() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.served...)
}

func (f *fakeTelegram) serveFile(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	var found fakeFile
	var ok bool
	for _, file := range f.files {
		if strings.HasSuffix(r.URL.Path, "/"+file.path) {
			found = file
			ok = true
			break
		}
	}
	if ok {
		f.served = append(f.served, found.path)
	}
	f.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !found.huge {
		w.Write(found.body)
		return
	}
	buf := make([]byte, 32<<10)
	left := int64(maxAttach) + 1
	for left > 0 {
		n := int64(len(buf))
		if n > left {
			n = left
		}
		if _, err := w.Write(buf[:n]); err != nil {
			return
		}
		left -= n
	}
}

func (f *fakeTelegram) setFailing(v bool) { f.mu.Lock(); f.failing = v; f.mu.Unlock() }
func (f *fakeTelegram) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

// fakeClaude stands in for the claude binary. It reads its behaviour from a "mode" file:
// "fail" exits with an error; "result" fails as Claude Code does, printing "failure.json"; "slow" leaves a "started" file and answers a second later;
// "wait" answers once a "go" file exists; otherwise a --resume of session "dead" fails the way
// Claude Code does, and anything else logs the prompt, the --setting-sources value ("unset"
// without the flag) and the tool flags, and answers with the agent's "reply.<agent>" file,
// or "on it" when there is none. Each run leaves its folder in "cwd", its AGENTROOM_ variables
// in "env", its arguments, one per line, in "claude.args", and adds the session it resumed
// ("" for none) to "resumes".
const fakeClaude = `#!/bin/sh
dir=$(dirname "$0")
printf '%s\n' "$@" > "$dir/claude.args"
printf '%s' "${CLAUDE_CONFIG_DIR:-unset}" > "$dir/account"
prompt=""; system=""; resume=""; allowed=""; disallowed=""; settings=unset
while [ $# -gt 0 ]; do
  case "$1" in -p) prompt="$2"; shift;; --append-system-prompt) printf '%s' "$2" > "$dir/system.txt"; shift;; --resume) resume="$2"; shift;;
    --allowedTools) allowed="$2"; shift;; --disallowedTools) disallowed="$2"; shift;;
    --setting-sources) settings="$2"; shift;; --settings) printf '%s' "$2" > "$dir/settings.json"; shift;; esac
  shift
done
pwd -P > "$dir/cwd"; env | grep '^AGENTROOM_' | sort > "$dir/env"; printf '%s\n' "$resume" >> "$dir/resumes"
if [ "$(cat "$dir/mode")" = fail ]; then echo "boom" >&2; exit 1; fi
if [ "$(cat "$dir/mode")" = result ]; then echo "[claude-code:api_error] {}" >&2; cat "$dir/failure.json"; exit 1; fi
if [ "$(cat "$dir/mode")" = hang ]; then sleep 300 & echo $! > "$dir/child.pid"; wait; fi
if [ "$(cat "$dir/mode")" = slow ]; then touch "$dir/started"; sleep 1; fi
if [ "$(cat "$dir/mode")" = wait ]; then while [ ! -f "$dir/go" ]; do sleep 0.05; done; fi
if [ "$resume" = dead ]; then echo "No conversation found with session ID: dead" >&2; exit 1; fi
printf '%s\nsettings: %s\nallowed: %s\ndisallowed: %s\n----\n' "$prompt" "$settings" "$allowed" "$disallowed" >> "$dir/prompts.log"
answer="on it"
if [ -f "$dir/reply.$AGENTROOM_AGENT" ]; then answer=$(cat "$dir/reply.$AGENTROOM_AGENT"); fi
size=1000; [ -f "$dir/context" ] && size=$(cat "$dir/context")
printf '{"result":"%s","session_id":"fresh-1","is_error":false,"usage":{"iterations":[{"input_tokens":5,"cache_read_input_tokens":%s}]}}\n' "$answer" "$size"
`

type harness struct {
	room    *Room
	ui      *telegram // the room's front end, talking to tg
	tg      *fakeTelegram
	project string
	bin     string // folder holding the fake claude, its mode file and prompts.log
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	bin := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir()) // an empty account, not the one running the tests
	if err := os.Mkdir(filepath.Join(root, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(bin, "role.md")
	os.WriteFile(prompt, []byte("role"), 0o644)
	os.WriteFile(filepath.Join(bin, "mode"), []byte("ok"), 0o644)

	tg := &fakeTelegram{}
	srv := httptest.NewServer(tg)
	t.Cleanup(srv.Close)
	b, err := bot.New("1:x", bot.WithServerURL(srv.URL), bot.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{ChatID: 1, WorkspaceRoot: root, Listener: "product", ClaudeBin: filepath.Join(bin, "claude"),
		TimeoutMin: 1, Agents: map[string]*AgentConfig{"product": {Name: "product", ID: 100, Username: "pm_bot", PromptFile: prompt}}}
	state := LoadState(filepath.Join(bin, "state.json"))
	ui := &telegram{cfg: cfg, state: state, bots: map[string]*bot.Bot{"product": b}}
	room := NewRoom(cfg, state, ui)
	ui.in = room.onInbound
	return &harness{room: room, ui: ui, tg: tg, project: "proj", bin: bin}
}

func (h *harness) setMode(m string) { os.WriteFile(filepath.Join(h.bin, "mode"), []byte(m), 0o644) }
func (h *harness) prompts() string {
	raw, _ := os.ReadFile(filepath.Join(h.bin, "prompts.log"))
	return string(raw)
}

// turns is each Claude call's prompt and tool flags, in call order.
func (h *harness) turns() []string {
	t := strings.Split(h.prompts(), "----\n")
	return t[:len(t)-1]
}

// addAgent adds an agent whose bot posts to the same fake Telegram.
func (h *harness) addAgent(a *AgentConfig) {
	a.PromptFile = h.room.cfg.Agents["product"].PromptFile
	h.room.cfg.Agents[a.Name] = a
	h.ui.bots[a.Name] = h.ui.bots["product"]
}

// replyAs makes the fake claude answer with text whenever it runs as agent.
func (h *harness) replyAs(agent, text string) {
	os.WriteFile(filepath.Join(h.bin, "reply."+agent), []byte(text), 0o644)
}

func TestFailedRunShowsMessagesAgainNextTurn(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.room.state.Append(h.project, "@me", "add presigned PUT")

	h.setMode("fail")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	h.setMode("ok")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})

	if !strings.Contains(h.prompts(), "add presigned PUT") {
		t.Fatalf("message lost after a failed run; prompt was:\n%s", h.prompts())
	}
}

func TestAnsweredMessagesAreNotRepeated(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.room.state.Append(h.project, "@me", "first ask")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	h.room.state.Append(h.project, "@me", "second ask")
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})

	turns := strings.Split(h.prompts(), "----")
	if strings.Contains(turns[1], "first ask") || !strings.Contains(turns[1], "second ask") {
		t.Fatalf("second turn should hold only the new message, got:\n%s", turns[1])
	}
}

func TestDeadSessionFallsBackToFreshSession(t *testing.T) {
	h := newHarness(t)
	h.room.state.SetSession("product", h.project, stamped(t, h.room, "product", h.project, "dead"))
	h.room.state.Append(h.project, "@me", "status?")

	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})

	if got := h.room.state.Session("product", h.project); !strings.HasPrefix(got, "fresh-1@") {
		t.Errorf("session = %q, want fresh-1", got)
	}
	if msgs := h.tg.messages(); len(msgs) != 1 || msgs[0] != "[proj] on it" {
		t.Errorf("group got %q, want the agent's reply", msgs)
	}
}

func TestSplitNeverBreaksACharacter(t *testing.T) {
	s := "a" + strings.Repeat("é", 3000) // odd byte offset, no newlines
	var joined string
	for i, c := range split(s, 3900) {
		if !utf8.ValidString(c) {
			t.Errorf("chunk %d is not valid UTF-8", i)
		}
		joined += c
	}
	if joined != s {
		t.Error("chunks don't add back up to the original text")
	}
}

func TestTailNeverBreaksACharacter(t *testing.T) {
	s := strings.Repeat("é", 400) + "a" // odd byte offset from the end
	got := tail(s, 300)
	if !utf8.ValidString(got) || !strings.HasSuffix(s, strings.TrimPrefix(got, "…")) {
		t.Errorf("tail = %q, want a valid UTF-8 suffix of the input", got)
	}
}

func writeOutbox(t *testing.T, h *harness, name, body string) string {
	t.Helper()
	dir, err := h.room.cfg.OutboxDir(h.project)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, name)
	os.WriteFile(f, []byte(body), 0o644)
	old := time.Now().Add(-5 * time.Second) // past the "still being written" guard
	os.Chtimes(f, old, old)
	return dir
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestOutboxKeepsMessagesTelegramRejected(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	dir := writeOutbox(t, h, "1-a.json", `{"agent":"product","text":"PASS feature 4"}`)
	writeOutbox(t, h, "2-b.json", `{"agent":"product","text":"next"}`)

	h.tg.setFailing(true)
	h.room.flushOutbox(ctx, h.project)
	if !exists(filepath.Join(dir, "1-a.json")) || !exists(filepath.Join(dir, "2-b.json")) {
		t.Fatal("messages left the outbox although Telegram rejected them")
	}

	h.tg.setFailing(false)
	h.room.flushOutbox(ctx, h.project)
	if msgs := h.tg.messages(); len(msgs) != 2 || msgs[0] != "[proj] PASS feature 4" || msgs[1] != "[proj] next" {
		t.Fatalf("group got %q, want both messages in order", msgs)
	}
	if !exists(filepath.Join(dir, "sent", "1-a.json")) || !exists(filepath.Join(dir, "sent", "2-b.json")) {
		t.Error("delivered messages should move to sent/")
	}
}

func TestOutboxMovesUnsendableFilesToFailed(t *testing.T) {
	h := newHarness(t)
	dir := writeOutbox(t, h, "1-a.json", `{not json`)
	writeOutbox(t, h, "2-b.json", `{"agent":"product","text":"still delivered"}`)

	h.room.flushOutbox(context.Background(), h.project)

	if !exists(filepath.Join(dir, "failed", "1-a.json")) {
		t.Error("bad JSON should move to failed/")
	}
	if msgs := h.tg.messages(); len(msgs) != 1 || msgs[0] != "[proj] still delivered" {
		t.Errorf("a bad file must not block the queue; group got %q", msgs)
	}
}

func TestConfigRejectsUnknownDefaultAgent(t *testing.T) {
	t.Setenv("TG_TEST_TOKEN", "1:x")
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(cfgPath, []byte(`chat_id: 1
allowed_users: [7]
workspace_root: `+t.TempDir()+`
listener: product
default_agent: prodcut
agents:
  product: {token_env: TG_TEST_TOKEN}
`), 0o644)

	_, err := LoadConfig(cfgPath)
	if err == nil || !strings.Contains(err.Error(), "default_agent") {
		t.Fatalf("LoadConfig error = %v, want a default_agent error", err)
	}
}

func TestNotifyIsOnForTheTerminalUnlessTurnedOff(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	write := func(extra string) {
		os.WriteFile(cfgPath, []byte("frontend: tui\nworkspace_root: "+dir+"\n"+extra+"agents:\n  product: {}\n"), 0o644)
	}
	write("")
	cfg, err := LoadConfig(cfgPath)
	if err != nil || !cfg.notifies() {
		t.Fatalf("a terminal with no notify line: %v notifies %v", err, cfg)
	}
	write("notify: off\n")
	cfg, err = LoadConfig(cfgPath)
	if err != nil || cfg.notifies() {
		t.Fatalf("notify off: %v notifies %v", err, cfg != nil && cfg.notifies())
	}
	write("notify: maybe\n")
	if _, err := LoadConfig(cfgPath); err == nil || !strings.Contains(err.Error(), `notify "maybe"`) {
		t.Fatalf("notify maybe: %v", err)
	}
}

func TestConfigFindsPromptFilesNextToItself(t *testing.T) {
	t.Setenv("TG_TEST_TOKEN", "1:x")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	write := func(prompt string) {
		os.WriteFile(cfgPath, []byte(`chat_id: 1
allowed_users: [7]
workspace_root: `+t.TempDir()+`
listener: product
agents:
  product: {token_env: TG_TEST_TOKEN, prompt_file: `+prompt+`}
`), 0o644)
	}
	os.MkdirAll(filepath.Join(dir, "roles"), 0o755)
	os.WriteFile(filepath.Join(dir, "roles", "product.md"), []byte("you are product"), 0o644)

	write("roles/product.md") // relative to the config, not to where agentroom was started
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Agents["product"].PromptFile; got != filepath.Join(dir, "roles", "product.md") {
		t.Errorf("prompt_file = %q, want it next to the config", got)
	}

	write("roles/missing.md")
	if _, err := LoadConfig(cfgPath); err == nil || !strings.Contains(err.Error(), "missing.md") {
		t.Errorf("a missing prompt file should stop startup, got %v", err)
	}
}

func TestRejectedReplyIsQueuedForRetry(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.room.state.Append(h.project, "@me", "status?")

	h.tg.setFailing(true)
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	dir, _ := h.room.cfg.OutboxDir(h.project)
	queued, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(queued) != 1 {
		t.Fatalf("want the rejected reply queued in the outbox, found %v", queued)
	}

	h.tg.setFailing(false)
	old := time.Now().Add(-5 * time.Second)
	os.Chtimes(queued[0], old, old)
	h.room.flushOutbox(ctx, h.project)
	if msgs := h.tg.messages(); len(msgs) != 1 || msgs[0] != "[proj] on it" {
		t.Fatalf("group got %q, want the agent's reply delivered on retry", msgs)
	}
}

// alive reports whether pid is a live process (a zombie counts as dead).
func alive(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z"
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting until %s", what)
}

func TestClaudeTimeoutKillsItsToolProcesses(t *testing.T) {
	h := newHarness(t)
	h.setMode("hang")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	start := time.Now()
	_, err := askClaude(ctx, h.room.cfg, Turn{Agent: h.room.cfg.Agents["product"], Project: h.project, Prompt: "hi"})
	if err == nil {
		t.Fatal("want an error from a timed-out run")
	}
	if took := time.Since(start); took > 8*time.Second {
		t.Errorf("askClaude returned after %v; a leftover child kept it waiting", took)
	}
	raw, _ := os.ReadFile(filepath.Join(h.bin, "child.pid"))
	child, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	if child == 0 {
		t.Fatal("fake claude didn't record its child")
	}
	waitFor(t, "claude's child process is gone", func() bool { return !alive(child) })
}

// A fresh Loops stands in for a restarted agentroom: it has none of the first one's memory.
func TestNoodleLoopIsFoundAgainAfterRestart(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.NoodleCmd = []string{"sh", "-c", "trap 'exit 0' INT; while :; do sleep 0.1; done"}

	if _, err := NewLoops(h.room.cfg).Start(h.project); err != nil {
		t.Fatal(err)
	}
	restarted := NewLoops(h.room.cfg)
	if !restarted.Running(h.project) {
		t.Fatal("a restarted agentroom doesn't see the running loop")
	}
	if _, err := restarted.Start(h.project); err == nil {
		t.Fatal("a second loop started on the same project")
	}
	if err := restarted.Stop(h.project); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the loop has stopped", func() bool { return !restarted.Running(h.project) })
}

func TestStalePidFileIsNotALoop(t *testing.T) {
	h := newHarness(t)
	dir, _ := h.room.cfg.ProjectDir(h.project)
	h.room.cfg.OutboxDir(h.project) // creates .agentroom/
	l := NewLoops(h.room.cfg)

	// A pid that now belongs to an unrelated process (here: this test) must not count,
	// and Stop must not signal it.
	for _, pid := range []int{os.Getpid(), 1 << 22} {
		os.WriteFile(pidFile(dir), []byte(strconv.Itoa(pid)), 0o644)
		if l.Running(h.project) {
			t.Errorf("pid %d counted as a running loop", pid)
		}
		if err := l.Stop(h.project); err == nil {
			t.Errorf("Stop accepted pid %d", pid)
		}
	}
}

func TestResetOnlyResetsTheNamedAgent(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	for _, name := range []string{"ops", "devops"} {
		h.room.cfg.Agents[name] = &AgentConfig{Name: name}
		h.ui.bots[name] = h.ui.bots["product"]
	}
	h.room.state.SetActive(h.project)
	h.room.state.SetSession("ops", h.project, "keep-me")
	h.room.state.SetSession("devops", h.project, "reset-me")
	say := func(text string) {
		h.ui.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
	}

	say("/reset devops")
	if got := h.room.state.Session("ops", h.project); got != "keep-me" {
		t.Errorf("/reset devops also reset ops (session now %q)", got)
	}
	if got := h.room.state.Session("devops", h.project); got != "" {
		t.Errorf("devops session = %q, want reset", got)
	}

	say("/reset nobody")
	msgs := h.tg.messages()
	if last := msgs[len(msgs)-1]; !strings.Contains(last, "Usage: /reset") || !strings.Contains(last, "devops, ops, product") {
		t.Errorf("unknown agent should get usage with the agent list, got %q", last)
	}
}

func TestStopEndsTheRunningTurnAndKeepsTheSession(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	old := stamped(t, h.room, "product", h.project, "old-sess")
	h.room.state.SetSession("product", h.project, old)
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.setMode("wait")
	say := func(text string) {
		h.ui.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
	}
	go h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	waitFor(t, "product to start", func() bool {
		raw, _ := os.ReadFile(filepath.Join(h.bin, "resumes"))
		return strings.Contains(string(raw), "old-sess")
	})
	go h.room.runAgent(context.Background(), "engineer", Chat{Name: h.project}, 0, caller{})
	waitFor(t, "the engineer to start", func() bool { return h.room.busy("engineer", h.project) })

	say("/stop nobody")
	if last := h.tg.messages()[len(h.tg.messages())-1]; !strings.Contains(last, "Usage: /stop") {
		t.Errorf("an unknown agent: %q", last)
	}
	say("/stop product")
	waitFor(t, "product's turn to end", func() bool { return !h.room.busy("product", h.project) })
	if !h.room.busy("engineer", h.project) {
		t.Error("stopping product stopped the engineer too")
	}
	if got := h.room.state.Session("product", h.project); got != old {
		t.Errorf("session after stop = %q, want it kept", got)
	}
	got := strings.Join(h.tg.messages(), "\n")
	if !strings.Contains(got, "⏹ @me stopped product's turn.") || strings.Contains(got, "couldn't answer") {
		t.Errorf("the room heard:\n%s", got)
	}
	say("/stop product")
	if last := h.tg.messages()[len(h.tg.messages())-1]; !strings.Contains(last, "product isn't working on a turn.") {
		t.Errorf("a second stop: %q", last)
	}

	if err := os.WriteFile(filepath.Join(h.bin, "go"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the engineer to answer", func() bool { return strings.Contains(strings.Join(h.tg.messages(), "\n"), "on it") })
	if n := strings.Count(strings.Join(h.tg.messages(), "\n"), "on it"); n != 1 {
		t.Errorf("answers after the stop: %q", h.tg.messages())
	}
}

func TestStopWithNobodyRunningSaysSo(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.state.SetActive(h.project)
	h.ui.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
		From: &models.User{ID: 7, Username: "me"}, Text: "/stop"})
	if last := h.tg.messages()[len(h.tg.messages())-1]; last != "Nobody is working on a turn here." {
		t.Errorf("/stop with nobody working: %q", last)
	}
}

func TestConfigRejectsAmbiguousRouting(t *testing.T) {
	t.Setenv("TG_TEST_TOKEN", "1:x")
	cases := map[string]string{
		"same command, different case": `
  product: {token_env: TG_TEST_TOKEN, command: pm}
  devops: {token_env: TG_TEST_TOKEN, command: /PM}`,
		"same username": `
  product: {token_env: TG_TEST_TOKEN, username: team_bot}
  devops: {token_env: TG_TEST_TOKEN, username: "@Team_Bot"}`,
		"command shadowed by a workspace command": `
  product: {token_env: TG_TEST_TOKEN, command: new}`,
		"command shadowed by /todos": `
  product: {token_env: TG_TEST_TOKEN, command: todos}`,
	}
	for name, agents := range cases {
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		os.WriteFile(cfgPath, []byte("chat_id: 1\nallowed_users: [7]\nworkspace_root: "+t.TempDir()+"\nlistener: product\nagents:"+agents+"\n"), 0o644)
		if _, err := LoadConfig(cfgPath); err == nil {
			t.Errorf("%s: LoadConfig accepted it", name)
		}
	}

	ok := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(ok, []byte("chat_id: 1\nallowed_users: [7]\nworkspace_root: "+t.TempDir()+"\nlistener: product\nagents:"+`
  product: {token_env: TG_TEST_TOKEN, command: pm, username: pm_bot}
  devops: {token_env: TG_TEST_TOKEN, command: ops, username: ops_bot}
  qa: {token_env: TG_TEST_TOKEN}`+"\n"), 0o644)
	if _, err := LoadConfig(ok); err != nil {
		t.Errorf("distinct commands rejected: %v", err)
	}
}

// TestReviewReachesRealNoodle sends a decision to a real `noodle start` loop and checks
// that Noodle itself answers it. No order is pending, so Noodle's answer is a refusal.
func TestReviewReachesRealNoodle(t *testing.T) {
	if _, err := exec.LookPath("noodle"); err != nil {
		t.Skip("noodle not installed")
	}
	h := newHarness(t)
	dir, _ := h.room.cfg.ProjectDir(h.project)
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	os.WriteFile(filepath.Join(dir, ".noodle.toml"), []byte("[server]\nenabled = false\n"), 0o644)
	h.room.cfg.NoodleCmd = []string{"noodle", "start"}
	t.Setenv("PATH", h.bin+string(os.PathListSeparator)+os.Getenv("PATH")) // its agents get the fake claude, not a paid one
	startLoop(t, h)

	start := time.Now()
	err := h.room.loops.Review(context.Background(), h.project, "merge", "ord-missing", "agentroom-test-1")
	t.Logf("noodle answered in %v: %v", time.Since(start).Round(time.Millisecond), err)
	if err == nil || !strings.Contains(err.Error(), `no pending review for "ord-missing"`) {
		t.Fatalf("want Noodle's own refusal, got %v", err)
	}
}

// fakeNoodle answers control commands like Noodle does: approve order ord-ok, refuse the rest.
const fakeNoodle = `trap 'exit 0' INT
mkdir -p .noodle
while :; do
  if [ -s .noodle/control.ndjson ]; then
    while read -r l; do
      id=$(printf '%s' "$l" | sed 's/.*"id":"\([^"]*\)".*/\1/')
      case "$l" in
        *'"order_id":"ord-ok"'*) printf '{"id":"%s","status":"ok"}\n' "$id" ;;
        *) printf '{"id":"%s","status":"error","message":"no pending review"}\n' "$id" ;;
      esac
    done < .noodle/control.ndjson >> .noodle/control-ack.ndjson
    : > .noodle/control.ndjson
  fi
  sleep 0.1
done`

func startLoop(t *testing.T, h *harness) {
	t.Helper()
	if _, err := h.room.loops.Start(h.project); err != nil {
		t.Fatal(err)
	}
	dir, outbox, _ := h.room.loops.paths(h.project)
	pid := loopPID(dir, outbox)
	t.Cleanup(func() {
		h.room.loops.Stop(h.project)
		waitFor(t, "the loop has stopped", func() bool { return !h.room.loops.Running(h.project) })
		_ = syscall.Kill(-pid, syscall.SIGKILL) // Stop's own kill timer dies with the test binary
	})
}

func TestApproveAndRejectButtonsReportNoodlesVerdict(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.cfg.NoodleCmd = []string{"sh", "-c", fakeNoodle}
	dir, _ := h.room.cfg.ProjectDir(h.project)
	// Noodle holds ord-ok and ord-gone for review; ord-gone is decided outside this card, so
	// Noodle no longer has it when the tap reaches it.
	writeFiles(t, dir, map[string]string{".noodle/pending-review.json": `{"items":[` +
		`{"order_id":"ord-ok","task_key":"execute","session_id":"s1"},` +
		`{"order_id":"ord-gone","task_key":"execute","session_id":"s2"}]}`})
	tap := func(id, data string, msg int) {
		h.ui.onButton(context.Background(), h.ui.bots["product"],
			&models.CallbackQuery{ID: id, From: models.User{ID: 7, Username: "me"}, Data: data,
				Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: msg, Chat: models.Chat{ID: 1}}}})
	}
	lastMessage := func(want string) {
		t.Helper()
		waitFor(t, "the group gets "+want, func() bool {
			msgs := h.tg.messages()
			return len(msgs) > 0 && strings.Contains(msgs[len(msgs)-1], want)
		})
	}
	cleared := func() []string { h.tg.mu.Lock(); defer h.tg.mu.Unlock(); return append([]string(nil), h.tg.cleared...) }

	tap("cb0", "approve:proj:ord-ok", 50)
	lastMessage("Noodle isn't running for proj")
	if c := cleared(); len(c) != 0 {
		t.Errorf("a failed approve removed the buttons: %v", c)
	}

	startLoop(t, h)
	tap("cb1", "approve:proj:ord-ok", 51)
	lastMessage("✅ ord-ok approved by @me")
	waitFor(t, "the approved card loses its buttons", func() bool { return slices.Contains(cleared(), "51") })
	tap("cb2", "reject:proj:ord-gone", 52)
	lastMessage("❌ reject of ord-gone failed: no pending review")

	// A card for an order Noodle no longer holds: a note to the tapper, and the buttons go.
	sent := len(h.tg.messages())
	tap("cb3", "approve:proj:ord-qa", 53)
	if got := h.tg.answers[len(h.tg.answers)-1]; got != "Nothing of order ord-qa is waiting for review any more." {
		t.Errorf("stale card answer: %q", got)
	}
	if !slices.Contains(cleared(), "53") {
		t.Errorf("the stale card kept its buttons: %v", cleared())
	}
	if n := len(h.tg.messages()); n != sent {
		t.Errorf("a stale tap posted to the group: %q", h.tg.messages()[sent:])
	}
}

func TestEachProjectRunsOnItsOwnClaudeAccount(t *testing.T) {
	h := newHarness(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "/inherited")
	ctx := context.Background()
	account := func() string {
		h.room.state.Append(h.project, "@me", "hi")
		h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
		raw, _ := os.ReadFile(filepath.Join(h.bin, "account"))
		return string(raw)
	}

	if got := account(); got != "/inherited" {
		t.Errorf("no setting: agent used %q, want agentroom's own /inherited", got)
	}
	h.room.cfg.ClaudeConfigDir = "/accounts/personal"
	if got := account(); got != "/accounts/personal" {
		t.Errorf("default only: agent used %q", got)
	}
	h.room.cfg.ProjectClaudeConfigDir = map[string]string{h.project: "/accounts/work"}
	if got := account(); got != "/accounts/work" {
		t.Errorf("project override: agent used %q", got)
	}

	// The Noodle loop, and through it Noodle's agents, get the same account.
	dir, _ := h.room.cfg.ProjectDir(h.project)
	h.room.cfg.NoodleCmd = []string{"sh", "-c", `printf '%s' "$CLAUDE_CONFIG_DIR" > .agentroom/account; trap 'exit 0' INT; while :; do sleep 0.1; done`}
	startLoop(t, h)
	waitFor(t, "the loop records its account", func() bool {
		raw, _ := os.ReadFile(filepath.Join(dir, ".agentroom", "account"))
		return string(raw) == "/accounts/work"
	})
}

func TestNoodleAgentsGetTheBacklogBundle(t *testing.T) {
	h := newHarness(t)
	dir, _ := h.room.cfg.ProjectDir(h.project)
	h.room.cfg.NoodleCmd = []string{"sh", "-c", `printf '%s' "$AGENTROOM_BACKLOG_BUNDLE" > .agentroom/bundle; trap 'exit 0' INT; while :; do sleep 0.1; done`}
	startLoop(t, h)
	want := filepath.Join(h.room.cfg.WorkspaceRoot, ".shared-adapters", "backlog-bundle")
	waitFor(t, "the loop records the bundle path", func() bool {
		raw, _ := os.ReadFile(filepath.Join(dir, ".agentroom", "bundle"))
		return string(raw) == want
	})
}

func TestConfigChecksClaudeAccountFolders(t *testing.T) {
	t.Setenv("TG_TEST_TOKEN", "1:x")
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.Mkdir(filepath.Join(home, ".claude-work"), 0o755)
	os.Mkdir(filepath.Join(home, ".claude-personal"), 0o755)
	load := func(extra string) (*Config, error) {
		p := filepath.Join(t.TempDir(), "config.yaml")
		os.WriteFile(p, []byte("chat_id: 1\nallowed_users: [7]\nworkspace_root: "+t.TempDir()+"\nlistener: product\n"+extra+
			"agents:\n  product: {token_env: TG_TEST_TOKEN}\n"), 0o644)
		return LoadConfig(p)
	}

	cfg, err := load("claude_config_dir: ~/.claude-personal\nproject_claude_config_dir:\n  s3gate: ~/.claude-work\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ClaudeEnv("s3gate"); len(got) != 1 || got[0] != "CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude-work") {
		t.Errorf("s3gate env = %v", got)
	}
	if got := cfg.ClaudeEnv("kebun"); len(got) != 1 || got[0] != "CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude-personal") {
		t.Errorf("default env = %v", got)
	}

	for name, extra := range map[string]string{
		"missing default folder": "claude_config_dir: ~/.claude-typo\n",
		"missing project folder": "project_claude_config_dir:\n  s3gate: ~/.claude-wrok\n",
		"bad project name":       "project_claude_config_dir:\n  ../etc: ~/.claude-work\n",
	} {
		if _, err := load(extra); err == nil {
			t.Errorf("%s: LoadConfig accepted it", name)
		}
	}
}

// A project's two todos files, as backlog-sync reads them: items built and committed with
// their code, and pending items in the ignored .agentroom/backlog.
const (
	sampleBuilt = "# Todos\n\n## Features\n" +
		"13. [x] Quote \"this\" and back\\slash\ttab #bug\n" +
		"```\n14. [x] not a real item\n```\n" +
		"16. [ ] Open line left from before the move\n" +
		"## Bugs & fixes\n" +
		"11. [x] [Old fix](features/11-old.md) #bug\n"
	samplePending = "# Todos\n\n<!-- next-id: 17 -->\n\n## Features\n" +
		"12. [ ] [Presigned PUT with TTL policy](features/12-presign-put.md) #feature ~medium\n" +
		"11. [ ] [Old fix](features/11-old.md) #bug\n" +
		"## Bugs & fixes\n" +
		"14. [ ] Fix [docs](https://example.com/a.md) see /docs/x.md#y ~small\n" +
		"15. [ ] [Repo-root link](/notes/15.md) #bug\n"
)

func TestBacklogAddAndEditRefuseClearly(t *testing.T) {
	for _, name := range []string{"backlog-add", "backlog-edit"} {
		out, err := exec.Command(filepath.Join("adapters", name), "1").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "agentroom backlog new") {
			t.Errorf("%s: err=%v output=%q, want a refusal pointing at agentroom backlog new", name, err, out)
		}
	}
}

// gitIn runs git in dir as a fixed identity and returns its trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	builtTodos = "# Todos\n\n## Features\n1. [x] [Old thing](features/1-old.md) #feature ~small\n\n" +
		"## Bugs\n2. [x] Old bug #bug\n"
	pendingTodos = "# Todos\n\n<!-- next-id: 15 -->\n\n## Features\n" +
		"12. [ ] [Presigned PUT](features/12-presign-put.md) #feature ~medium\n" +
		"13. [ ] [Export CSV](features/13-export.md) #feature #awaiting-approval\n\n" +
		"## Bugs\n14. [ ] [Crash on empty key](features/14-crash.md) #bug ~small\n"
)

// newItemWorktree is the worktree Noodle gives a build stage, branched from main.
func newItemWorktree(t *testing.T, repo, name string) string {
	t.Helper()
	wt := filepath.Join(repo, ".worktrees", name)
	gitIn(t, repo, "worktree", "add", "-q", wt, "-b", "noodle/"+name, "main")
	return wt
}

func commitStep(t *testing.T, wt, msg string, files map[string]string) {
	t.Helper()
	writeFiles(t, wt, files)
	gitIn(t, wt, "add", ".")
	gitIn(t, wt, "commit", "-q", "-m", msg)
}

// mergeLikeNoodle merges a stage the way Noodle's worktree merge does: rebase the stage's
// branch onto main, then merge it from the main checkout.
func mergeLikeNoodle(t *testing.T, repo, wt string) {
	t.Helper()
	gitIn(t, wt, "rebase", "-q", "main")
	gitIn(t, repo, "merge", "-q", gitIn(t, wt, "branch", "--show-current"))
}

// setupEnv runs the setup scripts against a sandbox HOME, so they never see the real ~/.claude*.
type setupEnv struct {
	t             *testing.T
	home, ws, cfg string
	pstackNew     string
}

func newSetupEnv(t *testing.T) *setupEnv {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	e := &setupEnv{t: t, home: filepath.Join(root, "home"), ws: filepath.Join(root, "ws"), cfg: filepath.Join(root, "config.yaml")}
	for _, v := range []string{"0.9.161", "0.15.43"} { // versions where text order != version order
		os.MkdirAll(filepath.Join(e.home, ".claude", "plugins", "cache", "m", "pstack", v, "skills"), 0o755)
	}
	e.pstackNew = filepath.Join(e.home, ".claude", "plugins", "cache", "m", "pstack", "0.15.43", "skills")
	return e
}

func (e *setupEnv) run(script string, args ...string) (string, error) {
	e.t.Helper()
	path, _ := filepath.Abs(filepath.Join("scripts", script))
	cmd := exec.Command(path, args...)
	cmd.Env = append(os.Environ(), "HOME="+e.home, "CLAUDE_CONFIG_DIR="+filepath.Join(e.home, ".claude"), "PSTACK_SKILLS=",
		"AGENTROOM_CONFIG="+e.cfg,             // never the repo's real config.yaml
		"AGENTROOM_BIN="+agentroomBinary(e.t)) // the adapters run this agentroom
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// snapshot maps every file under dir (except .git) to its content and mode.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.Name() == ".git" {
			if info != nil && info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, _ := os.Readlink(p)
			files[p] = "-> " + target
		} else if !info.IsDir() {
			raw, _ := os.ReadFile(p)
			files[p] = info.Mode().String() + "\n" + string(raw)
		}
		return nil
	})
	return files
}

func TestSetupWorkspaceIsRepeatable(t *testing.T) {
	e := newSetupEnv(t)
	if out, err := e.run("setup-workspace.sh", e.ws); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, s := range []string{"telegram-post", "schedule", "execute", "qa", "tech-spec"} {
		want, _ := os.ReadFile(filepath.Join("skills", s, "SKILL.md"))
		got, _ := os.ReadFile(filepath.Join(e.ws, ".shared-skills", s, "SKILL.md"))
		if string(got) != string(want) {
			t.Errorf("shared %s skill differs from the repo", s)
		}
	}
	for _, r := range []string{"product", "engineer", "qa"} {
		want, _ := os.ReadFile(filepath.Join("prompts", r+".md"))
		got, _ := os.ReadFile(filepath.Join(e.ws, ".shared-prompts", r+".md"))
		if len(want) == 0 || string(got) != string(want) {
			t.Errorf("shared %s prompt differs from the repo", r)
		}
	}
	for _, a := range []string{"backlog-sync", "backlog-done", "backlog-bundle"} {
		if st, err := os.Stat(filepath.Join(e.ws, ".shared-adapters", a)); err != nil || st.Mode()&0o111 == 0 {
			t.Errorf("%s missing or not executable: %v", a, err)
		}
	}
	if !exists(filepath.Join(e.ws, ".backlog", "items")) || !exists(filepath.Join(e.ws, ".git")) {
		t.Error("no workspace backlog, or the workspace isn't its git repo")
	}
	if gi, _ := os.ReadFile(filepath.Join(e.ws, ".gitignore")); !strings.Contains(string(gi), "\n/*\n!/.backlog/\n") {
		t.Errorf("the workspace repo would hold more than the backlog: .gitignore = %q", gi)
	}
	if st := gitIn(t, e.ws, "status", "--porcelain", "--ignored=no"); st != "?? .gitignore" {
		t.Errorf("the workspace repo sees %q, want only its .gitignore (projects and .shared-* are ignored)", st)
	}
	if got, _ := os.Readlink(filepath.Join(e.ws, ".shared-pstack")); got != e.pstackNew {
		t.Errorf(".shared-pstack -> %q, want the newest version %q", got, e.pstackNew)
	}

	before := snapshot(t, e.ws)
	out, err := e.run("setup-workspace.sh", e.ws)
	if err != nil || strings.Contains(out, "  + ") {
		t.Errorf("second run should change nothing: %v\n%s", err, out)
	}
	if fmt.Sprint(snapshot(t, e.ws)) != fmt.Sprint(before) {
		t.Error("second run changed files")
	}

	// The old shell adapters' library goes.
	os.WriteFile(filepath.Join(e.ws, ".shared-adapters", "backlog-lib"), []byte("old"), 0o644)
	if e.run("setup-workspace.sh", e.ws); exists(filepath.Join(e.ws, ".shared-adapters", "backlog-lib")) {
		t.Error("backlog-lib is left behind")
	}

	// A drifted copy is brought back to the repo's version.
	os.WriteFile(filepath.Join(e.ws, ".shared-skills", "qa", "SKILL.md"), []byte("old"), 0o644)
	if out, _ := e.run("setup-workspace.sh", e.ws); !strings.Contains(out, "qa/SKILL.md (updated)") {
		t.Errorf("drifted skill not reported as updated:\n%s", out)
	}
}

func TestSetupProjectCreatesAWorkingProject(t *testing.T) {
	e := newSetupEnv(t)
	e.run("setup-workspace.sh", e.ws)
	proj := filepath.Join(e.ws, "demo")
	out, err := e.run("setup-project.sh", proj)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// A project holds its Noodle setup only: its backlog and docs are the workspace's.
	var files []string
	entries, _ := os.ReadDir(proj)
	for _, f := range entries {
		files = append(files, f.Name())
	}
	if fmt.Sprint(files) != "[.git .gitignore .noodle.toml]" {
		t.Errorf("the project holds %v, want only .git .gitignore .noodle.toml", files)
	}
	if !strings.Contains(out, "backlog-sync reads 0 item(s) for demo from "+e.ws+"/.backlog") {
		t.Errorf("output:\n%s", out)
	}
	gi, _ := os.ReadFile(filepath.Join(proj, ".gitignore"))
	if !strings.Contains(string(gi), ".agentroom/\n") || !strings.Contains(string(gi), ".noodle/\n") {
		t.Errorf(".gitignore = %q", gi)
	}
	// Noodle's worktree create appends .worktrees/ to .gitignore, dirtying the main checkout,
	// unless this check passes, and .worktrees/ doesn't exist yet on a project's first build.
	if err := exec.Command("git", "-C", proj, "check-ignore", "-q", ".worktrees").Run(); err != nil {
		t.Errorf("git check-ignore .worktrees: %v; .gitignore = %q", err, gi)
	}
	toml, _ := os.ReadFile(filepath.Join(proj, ".noodle.toml"))
	for _, want := range []string{e.ws + "/.shared-adapters/backlog-sync", e.ws + "/.shared-skills", e.ws + "/.shared-pstack", "enabled = false"} {
		if !strings.Contains(string(toml), want) {
			t.Errorf(".noodle.toml lacks %q", want)
		}
	}
	if _, err := exec.LookPath("noodle"); err == nil {
		for _, s := range []string{"schedule", "execute", "qa"} {
			if !strings.Contains(out, "Noodle uses the shared "+s+" skill") {
				t.Errorf("Noodle doesn't resolve the shared %s skill:\n%s", s, out)
			}
		}
	}

	before := snapshot(t, proj)
	out, err = e.run("setup-project.sh", proj)
	if err != nil || strings.Contains(out, "  + ") {
		t.Errorf("second run should change nothing: %v\n%s", err, out)
	}
	if fmt.Sprint(snapshot(t, proj)) != fmt.Sprint(before) {
		t.Error("second run changed files")
	}
}

func TestSetupProjectKeepsAnInstalledProjectsFiles(t *testing.T) {
	e := newSetupEnv(t)
	e.run("setup-workspace.sh", e.ws)
	proj := filepath.Join(e.ws, "legacy")
	os.MkdirAll(filepath.Join(proj, ".agents", "skills", "schedule"), 0o755)
	os.MkdirAll(filepath.Join(proj, "docs"), 0o755)
	exec.Command("git", "-C", proj, "init", "-q").Run()
	installer := "mode = \"auto\"\n\n[skills]\npaths = [\".agents/skills\"]\n"
	os.WriteFile(filepath.Join(proj, ".noodle.toml"), []byte(installer), 0o644)
	os.WriteFile(filepath.Join(proj, ".agents", "skills", "schedule", "SKILL.md"), []byte("---\nname: schedule\n---\n"), 0o644)
	os.WriteFile(filepath.Join(proj, "docs", "todos.md"), []byte("# Mine\n7. [ ] keep me\n"), 0o644)
	os.WriteFile(filepath.Join(proj, "todos.md"), []byte("old"), 0o644)
	os.Mkdir(filepath.Join(proj, "adapters"), 0o755)
	os.WriteFile(filepath.Join(proj, ".gitignore"), []byte("node_modules/"), 0o644) // no trailing newline

	out, err := e.run("setup-project.sh", proj)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	toml, _ := os.ReadFile(filepath.Join(proj, ".noodle.toml"))
	if !strings.HasPrefix(string(toml), installer) || !strings.Contains(string(toml), e.ws+"/.shared-adapters/backlog-sync") {
		t.Errorf("want the installer's .noodle.toml kept with the adapters appended, got:\n%s", toml)
	}
	if todos, _ := os.ReadFile(filepath.Join(proj, "docs", "todos.md")); string(todos) != "# Mine\n7. [ ] keep me\n" {
		t.Errorf("docs/todos.md changed: %q", todos)
	}
	if gi, _ := os.ReadFile(filepath.Join(proj, ".gitignore")); string(gi) != "node_modules/\n.agentroom/\n.noodle/\n.worktrees\n" {
		t.Errorf(".gitignore = %q", gi)
	}
	if _, err := os.Stat(filepath.Join(proj, ".agents", "skills", "schedule", "SKILL.md")); err != nil {
		t.Error("the project's own schedule skill was deleted; it should only be warned about")
	}
	for _, want := range []string{"overrides the shared schedule skill", "docs/todos.md is the old per-project backlog", "todos.md is the old per-project backlog, unused now: move it with agentroom backlog migrate",
		"adapters/ at the root is unused", "lacks \"" + e.ws + "/.shared-skills\"", "reads 0 item(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestSetupProjectRejectsNamesAgentroomCantUse(t *testing.T) {
	e := newSetupEnv(t)
	e.run("setup-workspace.sh", e.ws)
	if out, err := e.run("setup-project.sh", filepath.Join(e.ws, "my project")); err == nil {
		t.Errorf("accepted a name with a space:\n%s", out)
	}
	orphan := filepath.Join(t.TempDir(), "orphan")
	if out, err := e.run("setup-project.sh", orphan); err == nil || !strings.Contains(out, "setup-workspace.sh") {
		t.Errorf("want a pointer to setup-workspace for an unprepared workspace, got %v:\n%s", err, out)
	}
	if _, err := os.Stat(orphan); err == nil {
		t.Error("a failed run left a stray project folder behind")
	}
	spaced := filepath.Join(filepath.Dir(e.ws), "my ws")
	e.run("setup-workspace.sh", spaced)
	if out, err := e.run("setup-project.sh", filepath.Join(spaced, "p")); err == nil || !strings.Contains(out, "whitespace") {
		t.Errorf("want a refusal for a workspace path with a space, got %v:\n%s", err, out)
	}
	for _, args := range [][]string{{"demo", "--model"}, {"demo", "--model", `x"y`}} {
		if out, err := e.run("setup-project.sh", args...); err == nil || !strings.Contains(out, "model") {
			t.Errorf("%v: want a clear --model error, got %v:\n%s", args, err, out)
		}
	}
}

func TestPlanApprovalFlow(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	ctx := context.Background()
	ws := h.room.cfg.WorkspaceRoot
	dir, _ := h.room.cfg.ProjectDir(h.project)
	gitIn(t, dir, "init", "-q")
	writeFiles(t, dir, map[string]string{"app.txt": "v0\n"})
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "init")
	gitIdentity(t)
	gitIn(t, ws, "init", "-q") // the workspace is the planning repo
	writeFiles(t, ws, map[string]string{".gitignore": "/*/\n!/.backlog/\n"})
	gitIn(t, ws, "add", ".gitignore")
	gitIn(t, ws, "commit", "-q", "-m", "init")
	seedItems(t, ws,
		seed{title: "Old", kind: "feature", done: []string{"proj"}},
		seed{title: "Two", kind: "feature", approved: true},
		seed{title: "Export CSV", kind: "feature", plan: "# Export CSV\n\n## Acceptance criteria\n1. x\n\n" +
			"## Plan\n1. CSV endpoint with tests\n2. Download button\n\n## Out of scope\n"},
	)
	plansPosted := func() []string {
		var out []string
		for _, m := range h.tg.messages() {
			if strings.Contains(m, "📋 Plan for #3") {
				out = append(out, m)
			}
		}
		return out
	}
	tap := func(data string) {
		h.ui.onButton(ctx, h.ui.bots["product"], &models.CallbackQuery{ID: "cb", From: models.User{ID: 7, Username: "me"}, Data: data})
	}
	syncIDs := func() string {
		var out strings.Builder
		writeSync(h.room.backlog(), "proj", "", &out, io.Discard)
		return out.String()
	}

	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{}) // Product's run wrote the plan
	posted := plansPosted()
	if len(posted) != 1 || !strings.Contains(posted[0], "Export CSV (.backlog/items/0003-export-csv/plan.md)") ||
		!strings.Contains(posted[0], "1. CSV endpoint with tests\n2. Download button") {
		t.Fatalf("plan message = %q", posted)
	}
	h.tg.mu.Lock()
	markup := h.tg.markups[len(h.tg.markups)-1]
	h.tg.mu.Unlock()
	if !strings.Contains(markup, `"plan-ok:proj:3"`) || !strings.Contains(markup, `"plan-no:proj:3"`) {
		t.Errorf("plan buttons = %s", markup)
	}
	if strings.Contains(syncIDs(), `"id":"3"`) {
		t.Error("Noodle can see the item before its plan is approved")
	}

	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	if n := len(plansPosted()); n != 1 {
		t.Errorf("plan announced %d times; want once", n)
	}

	tap("plan-no:proj:3") // Change: Product revises, and the next run re-announces it
	h.room.runAgent(ctx, "product", Chat{Name: h.project}, 0, caller{})
	if n := len(plansPosted()); n != 2 {
		t.Errorf("after Change, plan announced %d times in total; want 2", n)
	}

	tap("plan-ok:proj:3")
	if msgs := h.tg.messages(); !strings.Contains(msgs[len(msgs)-1], "✅ Plan #3 approved by @me.") {
		t.Errorf("approve tap said %q", msgs[len(msgs)-1])
	}
	if it, _ := h.room.backlog().Find("3"); !it.Approved {
		t.Errorf("after approval item 3 = %+v", it)
	}
	if st := gitIn(t, dir, "status", "--porcelain"); st != "" {
		t.Errorf("approval changed the project's checkout:\n%s", st)
	}
	if subject := gitIn(t, ws, "log", "-1", "--format=%s"); subject != "backlog: approve #3 Export CSV" {
		t.Errorf("workspace commit %q", subject)
	}
	if !strings.Contains(syncIDs(), `"id":"3"`) {
		t.Error("approved item still hidden from Noodle")
	}
	tap("plan-ok:proj:3")
	msgs := h.tg.messages()
	if last := msgs[len(msgs)-1]; !strings.Contains(last, "isn't waiting for approval") {
		t.Errorf("second approve tap said %q", last)
	}
}

func TestStateIsSavedWhenItsFolderDoesNotExistYet(t *testing.T) {
	p := filepath.Join(t.TempDir(), "not-yet", "state.json")
	LoadState(p).SetActive("proj")
	if got := LoadState(p).ActiveProject(); got != "proj" {
		t.Errorf("active project after reload = %q, want proj (state wasn't saved)", got)
	}
}

func TestConfigRejectsEmptyAllowedUsers(t *testing.T) {
	t.Setenv("TG_TEST_TOKEN", "1:x")
	p := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(p, []byte("chat_id: 1\nworkspace_root: "+t.TempDir()+"\nlistener: product\nagents:\n  product: {token_env: TG_TEST_TOKEN}\n"), 0o644)
	if _, err := LoadConfig(p); err == nil || !strings.Contains(err.Error(), "allowed_users") {
		t.Errorf("LoadConfig error = %v, want an allowed_users error", err)
	}
}

func TestSetupWorkspaceWritesAConfigThatWaitsForYourValues(t *testing.T) {
	e := newSetupEnv(t)
	for _, k := range []string{"TG_PRODUCT_TOKEN", "TG_ENGINEER_TOKEN", "TG_QA_TOKEN"} {
		t.Setenv(k, "1:x")
	}
	if out, err := e.run("setup-workspace.sh"); err == nil || !strings.Contains(out, "pass the workspace folder") {
		t.Fatalf("no config and no argument: want a usage error, got %v:\n%s", err, out)
	}

	out, err := e.run("setup-workspace.sh", e.ws)
	if err != nil || !strings.Contains(out, "fill in: chat_id, allowed_users") {
		t.Fatalf("%v\n%s", err, out)
	}
	written, _ := os.ReadFile(e.cfg)
	if !strings.Contains(string(written), "workspace_root: "+e.ws+" ") ||
		!strings.Contains(string(written), "state_file: "+filepath.Join(e.home, ".agentroom", "state.json")) {
		t.Errorf("config.yaml lacks the workspace or state path:\n%s", written)
	}
	if _, err := LoadConfig(e.cfg); err == nil || !strings.Contains(err.Error(), "chat_id") {
		t.Errorf("unfilled config should refuse to load, got %v", err)
	}

	// Fill in only the two required values: everything else the script wrote must be valid.
	filled := strings.Replace(string(written), "chat_id: 0 ", "chat_id: -1001 ", 1)
	filled = strings.Replace(filled, "allowed_users: [] ", "allowed_users: [42] ", 1)
	os.WriteFile(e.cfg, []byte(filled), 0o644)
	cfg, err := LoadConfig(e.cfg)
	if err != nil {
		t.Fatalf("filled-in config doesn't load: %v", err)
	}
	if cfg.WorkspaceRoot != e.ws || len(cfg.Agents) != 3 {
		t.Errorf("workspace=%q agents=%d", cfg.WorkspaceRoot, len(cfg.Agents))
	}
	for name, a := range cfg.Agents {
		if want := filepath.Join(e.ws, ".shared-prompts", name+".md"); a.PromptFile != want {
			t.Errorf("agent %s prompt_file = %q, want the workspace copy %q", name, a.PromptFile, want)
		}
	}

	// An existing config is never touched, and with no argument it supplies the workspace.
	out, err = e.run("setup-workspace.sh")
	if err != nil || !strings.Contains(out, "kept as is") || !strings.Contains(out, "workspace: "+e.ws) {
		t.Errorf("%v\n%s", err, out)
	}
	if now, _ := os.ReadFile(e.cfg); string(now) != filled {
		t.Error("existing config.yaml was changed")
	}
}

func TestSetupProjectUsesTheConfigInTheCurrentFolder(t *testing.T) {
	e := newSetupEnv(t)
	e.run("setup-workspace.sh", e.ws)
	// Like running agentroom as "agentroom config.yaml" from the workspace: that folder's
	// config.yaml names the workspace, and AGENTROOM_CONFIG isn't set.
	os.WriteFile(filepath.Join(e.ws, "config.yaml"), []byte("workspace_root: "+e.ws+"\n"), 0o644)
	// A copy of the script with no config.yaml beside it, so a fallback can't reach this
	// repo's real config.yaml.
	script, _ := os.ReadFile(filepath.Join("scripts", "setup-project.sh"))
	path := filepath.Join(t.TempDir(), "scripts", "setup-project.sh")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, script, 0o755)
	cmd := exec.Command(path, "shop")
	cmd.Dir = e.ws
	cmd.Env = append(os.Environ(), "HOME="+e.home, "CLAUDE_CONFIG_DIR="+filepath.Join(e.home, ".claude"), "PSTACK_SKILLS=", "AGENTROOM_CONFIG=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !exists(filepath.Join(e.ws, "shop", ".noodle.toml")) {
		t.Errorf("shop wasn't set up in the workspace named by ./config.yaml:\n%s", out)
	}
	if strings.Contains(string(out), "won't list this project") {
		t.Errorf("warned although ./config.yaml names this workspace:\n%s", out)
	}
}

func TestSetupProjectWarnsWhenAgentroomWontSeeIt(t *testing.T) {
	e := newSetupEnv(t)
	os.RemoveAll(filepath.Join(e.home, ".claude")) // no pstack installed
	e.run("setup-workspace.sh", e.ws)              // also writes config.yaml for e.ws

	elsewhere := filepath.Join(filepath.Dir(e.ws), "other-ws")
	e.run("setup-workspace.sh", elsewhere)
	out, err := e.run("setup-project.sh", filepath.Join(elsewhere, "stray"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "agentroom won't list this project") {
		t.Errorf("no warning for a project outside workspace_root:\n%s", out)
	}
	if !strings.Contains(out, "won't have pstack") {
		t.Errorf("no warning for a missing pstack link:\n%s", out)
	}

	out, _ = e.run("setup-project.sh", "inside") // a bare name lands in workspace_root
	if strings.Contains(out, "won't list") || !strings.Contains(out, "project: "+filepath.Join(e.ws, "inside")) {
		t.Errorf("bare name should land in workspace_root without that warning:\n%s", out)
	}
}

func TestSetupProjectTreatsAGitFileAsARepo(t *testing.T) {
	e := newSetupEnv(t)
	e.run("setup-workspace.sh", e.ws)
	proj := filepath.Join(e.ws, "wt")
	os.MkdirAll(proj, 0o755)
	os.WriteFile(filepath.Join(proj, ".git"), []byte("gitdir: /elsewhere/.git/worktrees/wt\n"), 0o644) // a worktree
	out, err := e.run("setup-project.sh", proj)
	if err != nil || strings.Contains(out, "+ git init") || !strings.Contains(out, "= git repo") {
		t.Errorf("worktree's .git file not recognized: %v\n%s", err, out)
	}
}

func TestStagesWaitingForReviewAreAnnouncedOnce(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	dir, _ := h.room.cfg.ProjectDir(h.project)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "app.yml"), []byte("v1\n"), 0o644)
	git("add", "app.yml")
	git("commit", "-q", "-m", "init")
	git("checkout", "-q", "-b", "1-0-execute")
	os.WriteFile(filepath.Join(dir, "app.yml"), []byte("v2\n"), 0o644)
	git("commit", "-q", "-am", "fix(app): bump to v2")
	git("checkout", "-q", "main")

	os.MkdirAll(filepath.Join(dir, ".noodle"), 0o755)
	park := func(session string) {
		os.WriteFile(filepath.Join(dir, ".noodle", "pending-review.json"), []byte(`{"items":[{"order_id":"1","stage_index":0,
			"task_key":"execute","worktree_name":"1-0-execute","session_id":"`+session+`","plan":["docs/features/1-x.md"]}]}`), 0o644)
	}
	reviews := func() []string {
		var out []string
		for _, m := range h.tg.messages() {
			if strings.Contains(m, "🔎 Order 1") {
				out = append(out, m)
			}
		}
		return out
	}

	park("s1")
	h.room.announceReviews(ctx, h.project)
	got := reviews()
	if len(got) != 1 || !strings.Contains(got[0], "fix(app): bump to v2") || !strings.Contains(got[0], "app.yml") ||
		!strings.Contains(got[0], "docs/features/1-x.md") || strings.Contains(got[0], "uncommitted") {
		t.Fatalf("review message = %q", got)
	}
	h.tg.mu.Lock()
	markup := h.tg.markups[len(h.tg.markups)-1]
	h.tg.mu.Unlock()
	if !strings.Contains(markup, `"approve:proj:1"`) || !strings.Contains(markup, `"reject:proj:1"`) {
		t.Errorf("review buttons = %s", markup)
	}

	h.room.announceReviews(ctx, h.project)
	if n := len(reviews()); n != 1 {
		t.Fatalf("same review announced %d times; want once", n)
	}

	// A redo after "request changes" is a new session, and a dirty checkout blocks the merge.
	os.WriteFile(filepath.Join(dir, "app.yml"), []byte("local edit\n"), 0o644)
	park("s2")
	h.tg.setFailing(true)
	h.room.announceReviews(ctx, h.project)
	h.tg.setFailing(false)
	h.room.announceReviews(ctx, h.project)
	got = reviews()
	if len(got) != 2 || !strings.Contains(got[1], "uncommitted changes") {
		t.Fatalf("after a redo and one failed send, reviews = %q", got)
	}
}

// A project that keeps branches holds only its QA stage, so the card is QA's report and where
// the work is, not a diff: approving merges nothing.
func TestAKeptOrdersReviewCardIsTheQAReport(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	dir, _ := h.room.cfg.ProjectDir(h.project)
	os.WriteFile(filepath.Join(dir, ".noodle.toml"), []byte("[review]\nkeep_branches = true\n"), 0o644)
	os.MkdirAll(filepath.Join(dir, ".noodle", "qa"), 0o755)
	os.WriteFile(filepath.Join(dir, ".noodle", "pending-review.json"), []byte(`{"items":[{"order_id":"7","stage_index":1,
		"task_key":"qa","worktree_name":"7-1-qa","worktree_path":"/w/proj/.worktrees/7-1-qa","session_id":"s1"}]}`), 0o644)
	os.WriteFile(filepath.Join(dir, ".noodle", "qa", "7.md"), []byte("PASS · Export CSV (order 7)\nCriteria: 4/4 passed\n"), 0o644)

	h.room.announceReviews(ctx, h.project)
	var card string
	for _, m := range h.tg.messages() {
		if strings.Contains(m, "🔎 Order 7") {
			card = m
		}
	}
	for _, want := range []string{"PASS · Export CSV", "Criteria: 4/4 passed", "Branch: 7-1-qa",
		"Worktree: /w/proj/.worktrees/7-1-qa", "nothing is merged"} {
		if !strings.Contains(card, want) {
			t.Errorf("card lacks %q:\n%s", want, card)
		}
	}
	h.tg.mu.Lock()
	markup := h.tg.markups[len(h.tg.markups)-1]
	h.tg.mu.Unlock()
	if !strings.Contains(markup, `"approve:proj:7"`) || !strings.Contains(markup, `"reject:proj:7"`) {
		t.Errorf("review buttons = %s", markup)
	}
}

func TestStartupRegistersTheCommandMenu(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.ChatID = -100123
	h.room.cfg.Agents = map[string]*AgentConfig{
		"product":  {Name: "product", Command: "pm"},
		"engineer": {Name: "engineer", Command: "eng"},
		"qa":       {Name: "qa", Command: "qa"},
		"silent":   {Name: "silent"}, // no command: not in the menu
	}

	h.ui.registerCommands(context.Background())

	if len(h.tg.myCommands) != 1 {
		t.Fatalf("setMyCommands calls = %d, want 1", len(h.tg.myCommands))
	}
	call := h.tg.myCommands[0]
	var got []models.BotCommand
	if err := json.Unmarshal([]byte(call["commands"]), &got); err != nil {
		t.Fatalf("commands %q: %v", call["commands"], err)
	}
	want := []models.BotCommand{
		{Command: "menu", Description: "Put the command buttons at the bottom of the chat"},
		{Command: "projects", Description: "List projects in the workspace"},
		{Command: "use", Description: "Switch the active project: /use <name>"},
		{Command: "where", Description: "Show the active project"},
		{Command: "new", Description: "Create a new project: /new <name>"},
		{Command: "noodle", Description: "Noodle status, or start/stop it: /noodle start|stop [project]"},
		{Command: "todos", Description: "Show the backlog: /todos [project]"},
		{Command: "plans", Description: "Plans waiting for approval, or one: /plans [project] or /plans [detail] <id>"},
		{Command: "spec", Description: "Engineer writes an item's TRD and TSD: /spec <id>"},
		{Command: "cancel", Description: "Drop an item from the todos, without approval: /cancel <id>"},
		{Command: "uncancel", Description: "Bring a cancelled item back: /uncancel <id>"},
		{Command: "prd", Description: "Confluence PRDs: /prd [add|sync|rm] [page]"},
		{Command: "backlog", Description: "Where items come from (Jira): /backlog [pull|on|off]"},
		{Command: "reset", Description: "Give an agent a fresh session: /reset <agent>"},
		{Command: "stop", Description: "Stop an agent's running turn: /stop <agent>"},
		{Command: "routines", Description: "List routines with the next run and the last result"},
		{Command: "routine", Description: "Add, pause, resume, run or delete a routine: /routine …"},
		{Command: "memory", Description: "Show an agent's memory: /memory [agent]"},
		{Command: "skills", Description: "Show an agent's skills: /skills [agent]"},
		{Command: "eng", Description: "Ask the engineer agent"},
		{Command: "pm", Description: "Ask the product agent"},
		{Command: "qa", Description: "Ask the qa agent"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("commands =\n%+v\nwant\n%+v", got, want)
	}
	var scope struct {
		Type   string `json:"type"`
		ChatID int64  `json:"chat_id"`
	}
	if err := json.Unmarshal([]byte(call["scope"]), &scope); err != nil || scope.Type != "chat" || scope.ChatID != -100123 {
		t.Errorf("scope = %q, want chat scope for -100123", call["scope"])
	}
}

func TestAGroupDoesNotHandSomeoneElseToTheDefaultAgent(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.DefaultAgent = "product"
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot", Command: "eng"})
	h.addAgent(&AgentConfig{Name: "qa", ID: 300, Username: "qa_bot", Command: "qa"})
	h.room.state.SetMembers("core", []string{"product", "engineer"})
	group := Chat{Kind: GroupChat, Name: "core"}

	if got := h.room.route("agreed", &Quote{From: "@bob", Text: "hi"}, group); got != "" {
		t.Errorf("a reply to a person routed to %q", got)
	}
	if got := h.room.route("@qa_bot look", nil, group); got != "" {
		t.Errorf("a mention of someone who is not a member routed to %q", got)
	}
	if got := h.room.route("/qa check", nil, group); got != "" {
		t.Errorf("a command for someone who is not a member routed to %q", got)
	}
	if got := h.room.route("hello", nil, group); got != "product" {
		t.Errorf("a plain message routed to %q, want the default member", got)
	}
	if got := h.room.route("@eng_bot look", nil, group); got != "engineer" {
		t.Errorf("a mention of a member routed to %q", got)
	}
}

func TestFailedCommandMenuDoesNotStopAgentroom(t *testing.T) {
	h := newHarness(t)
	h.tg.setFailing(true)
	h.ui.registerCommands(context.Background()) // must log and return, not panic or exit
	h.tg.setFailing(false)
	if _, err := h.room.Send(context.Background(), "product", "still here", nil, 0); err != nil {
		t.Fatalf("room unusable after setMyCommands failed: %v", err)
	}
}

func TestCommandBeatsMentionWhenRouting(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.DefaultAgent = "product"
	h.room.cfg.Agents = map[string]*AgentConfig{
		"product":  {Name: "product", ID: 100, Command: "pm", Username: "pm_bot"},
		"engineer": {Name: "engineer", ID: 200, Command: "eng", Username: "eng_bot"},
		"qa":       {Name: "qa", ID: 300, Command: "qa", Username: "qa_bot"},
	}
	cases := map[string]string{
		"/eng@pm_bot fix it":   "engineer",
		"/ENG@PM_Bot":          "engineer",
		"/qa@pm_bot check":     "qa",
		"hey @eng_bot fix it":  "engineer",
		"/unknown @qa_bot yes": "qa",
		"just chatting":        "product",
	}
	for text, want := range cases {
		for i := 0; i < 200; i++ {
			if got := h.room.route(text, nil, Chat{}); got != want {
				t.Fatalf("route(%q) = %q on try %d, want %q", text, got, i, want)
			}
		}
	}

	toEngineer := &models.Message{From: &models.User{ID: 200, IsBot: true, Username: "eng_bot"}}
	toPerson := &models.Message{From: &models.User{ID: 8, Username: "bob"}}
	replies := []struct {
		text  string
		reply *models.Message
		want  string
	}{
		{"why?", toEngineer, "engineer"},
		{"@qa_bot is this right?", toEngineer, "qa"},
		{"/pm write it up", toEngineer, "product"},
		{"agreed", toPerson, ""},
	}
	for _, c := range replies {
		for i := 0; i < 200; i++ {
			if got := h.room.route(c.text, h.ui.quote(c.reply), Chat{}); got != c.want {
				t.Fatalf("route(%q) replying to %d = %q on try %d, want %q", c.text, c.reply.From.ID, got, i, c.want)
			}
		}
	}
}

func TestTodosCommandShowsTheBacklog(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	ws := h.room.cfg.WorkspaceRoot
	os.Mkdir(filepath.Join(ws, "other"), 0o755)
	os.Mkdir(filepath.Join(ws, "third"), 0o755)
	say := func(text string) string {
		h.ui.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		msgs := h.tg.messages()
		if len(msgs) == 0 {
			t.Fatalf("%q got no reply", text)
		}
		return msgs[len(msgs)-1]
	}

	if got := say("/todos"); !strings.HasPrefix(got, "📋 The workspace backlog has no items.\nAsk Product") {
		t.Errorf("empty workspace: %q", got)
	}

	// 4 is built in proj but not yet in other, so it's done for proj and queued for the workspace.
	seedItems(t, ws,
		seed{title: "Register bot commands", kind: "feature", done: []string{"proj"}},
		seed{title: "Command beats mention", kind: "bug", approved: true},
		seed{title: "Export CSV", kind: "feature"},
		seed{title: "Shared client", kind: "chore", projects: []string{"proj", "other"}, done: []string{"proj"}},
		seed{title: "Other only", kind: "feature", projects: []string{"other"}, approved: true},
	)
	want := "📋 Backlog for proj\n\n" +
		"Awaiting approval\n3. Export CSV #feature\n\n" +
		"Queued\n2. Command beats mention #bug\n\n" +
		"Done\n1. Register bot commands #feature\n4. Shared client #chore"
	for _, text := range []string{"/todos proj", "/todos #proj", "/todos@pm_bot #proj", "/todos please for #proj"} {
		if got := say(text); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", text, got, want)
		}
	}
	all := "📋 Backlog for the workspace\n\n" +
		"Awaiting approval\n3. Export CSV #feature · proj\n\n" +
		"Queued\n2. Command beats mention #bug · proj\n4. Shared client #chore · proj, other\n5. Other only #feature · other\n\n" +
		"Done\n1. Register bot commands #feature · proj"
	h.room.state.SetActive(h.project) // the active project doesn't narrow it: outside a topic it's everything
	for _, text := range []string{"/todos", "/todos@pm_bot"} {
		if got := say(text); got != all {
			t.Errorf("%s:\n%s\nwant\n%s", text, got, all)
		}
	}
	if got := say("/todos other"); got != "📋 Backlog for other\n\nQueued\n4. Shared client #chore\n5. Other only #feature" {
		t.Errorf("other: %q", got)
	}
	if got := say("/todos third"); !strings.HasPrefix(got, "📋 The third backlog has no items.\nAsk Product") {
		t.Errorf("empty backlog: %q", got)
	}
	if got := say("/todos nope"); !strings.Contains(got, `project "nope" not found`) {
		t.Errorf("unknown project: %q", got)
	}
	if h.prompts() != "" {
		t.Errorf("/todos called Claude:\n%s", h.prompts())
	}
}

func TestReplyToAnAgentAddressesIt(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.cfg.DefaultAgent = "product"
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.room.state.SetActive(h.project)
	say := func(text string, replyTo *models.Message) {
		h.ui.onMessage(context.Background(), &models.Message{ID: 2, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text, ReplyToMessage: replyTo})
		h.room.runs.Wait()
	}

	say("why?", &models.Message{ID: 1, From: &models.User{ID: 200, IsBot: true, Username: "eng_bot"}, Text: "[proj] the cache is stale"})
	turns := h.turns()
	if len(turns) != 1 || !strings.Contains(turns[0], "Respond as the engineer agent") ||
		!strings.Contains(turns[0], `@me: (replying to engineer: "[proj] the cache is stale") why?`) {
		t.Fatalf("a reply to the engineer should run the engineer with the quoted message; turns:\n%s", turns)
	}

	say("agreed", &models.Message{ID: 1, From: &models.User{ID: 8, Username: "bob"}, Text: strings.Repeat("é", 400)})
	if n := len(h.turns()); n != 1 {
		t.Fatalf("a reply to a person ran an agent (%d turns), although default_agent is the only target", n)
	}

	say("/pm thoughts?", nil)
	turns = h.turns()
	if len(turns) != 2 || !strings.Contains(turns[1], `@me: (replying to @bob: "`+strings.Repeat("é", 300)+`…") agreed`) {
		t.Errorf("the reply to bob should be in the transcript with its quote cut to 300 characters; turns:\n%s", turns)
	}
}

// In a forum group, Telegram sends every topic message as a reply to the topic's first message.
func TestTopicMessagesAreNotReplies(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.cfg.DefaultAgent = "product"
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.room.state.SetActive(h.project)
	topicStart := &models.Message{ID: 50, From: &models.User{ID: 8, Username: "bob"},
		ForumTopicCreated: &models.ForumTopicCreated{Name: "cache"}}
	say := func(text string, replyTo *models.Message) {
		h.ui.onMessage(context.Background(), &models.Message{ID: 60, Chat: models.Chat{ID: 1, IsForum: true},
			From: &models.User{ID: 7, Username: "me"}, Text: text, MessageThreadID: 50, IsTopicMessage: true,
			ReplyToMessage: replyTo})
		h.room.runs.Wait()
	}

	say("is the cache stale?", topicStart)
	turns := h.turns()
	if len(turns) != 1 || !strings.Contains(turns[0], "Respond as the product agent") ||
		!strings.Contains(turns[0], "@me: is the cache stale?\n") {
		t.Fatalf("a plain message in a topic should reach default_agent without a quote; turns:\n%s", turns)
	}

	say("why?", &models.Message{ID: 55, From: &models.User{ID: 200, IsBot: true, Username: "eng_bot"},
		Text: "[proj] the cache is stale", MessageThreadID: 50, IsTopicMessage: true})
	turns = h.turns()
	if len(turns) != 2 || !strings.Contains(turns[1], "Respond as the engineer agent") ||
		!strings.Contains(turns[1], `@me: (replying to engineer: "[proj] the cache is stale") why?`) {
		t.Fatalf("a reply to the engineer inside a topic should run the engineer with the quote; turns:\n%s", turns)
	}
}

func TestMentionedAgentAnswersReadOnly(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.Agents["product"].AllowedTools = "Read,Edit(.agentroom/backlog/**),Write(.agentroom/backlog/**),Bash(noodle:*)"
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot", DisallowedTools: "Edit(secrets/**)",
		AllowedTools: "Read, Grep,Bash(git log:*),Bash(git logout:*),Bash(git diff --stat:*),Bash(git commit:*),Bash(git branch:*)," +
			"Bash(noodle:*),Bash(go build:*),Bash(go test:*),WebSearch,WebFetch,Edit(docs/**),Write(docs/**)"})
	h.replyAs("product", "@eng_bot is the cache stale?")
	h.room.state.Append(h.project, "@me", "/pm ask eng about the cache")

	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	h.room.runs.Wait()

	turns := h.turns()
	if len(turns) != 2 || !strings.Contains(turns[1], "Respond as the engineer agent") {
		t.Fatalf("want product's turn, then one engineer turn; got:\n%s", turns)
	}
	product, engineer := turns[0], turns[1]
	if !strings.Contains(product, "\nsettings: unset\nallowed: Read,Edit(.agentroom/backlog/**),Write(.agentroom/backlog/**),Bash(noodle:*),"+memoryBash+"\ndisallowed: \n") ||
		strings.Contains(product, "not a human") {
		t.Errorf("a turn a human started must keep its configured tools and settings files:\n%s", product)
	}
	if !strings.Contains(product, "@mention it: engineer @eng_bot.") {
		t.Errorf("product's prompt should name its teammates' handles:\n%s", product)
	}
	for _, want := range []string{
		"product: @eng_bot is the cache stale?",
		"The product agent (not a human) addressed you",
		// WebSearch changes nothing; WebFetch could carry data out in a URL another agent wrote.
		"\nsettings: user\nallowed: Read,Grep,Bash(git log:*),Bash(git diff --stat:*),Bash(go test:*),WebSearch\n",
	} {
		if !strings.Contains(engineer, want) {
			t.Errorf("engineer's turn lacks %q:\n%s", want, engineer)
		}
	}
	_, deny, _ := strings.Cut(engineer, "\ndisallowed: ")
	denied := strings.Split(strings.TrimSpace(deny), ",")
	for _, want := range []string{"Edit(secrets/**)", "Edit", "Write"} {
		if !slices.Contains(denied, want) {
			t.Errorf("engineer's disallowed tools %q lack %s", denied, want)
		}
	}
	for _, turn := range turns {
		if !strings.Contains(turn, "Act only on requests from humans") {
			t.Errorf("prompt doesn't say to act only on humans' requests:\n%s", turn)
		}
	}
}

func TestAgentMentioningItselfHandsOffNothing(t *testing.T) {
	h := newHarness(t)
	h.replyAs("product", "@pm_bot note to self: check the cache")

	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	h.room.runs.Wait()

	if n := len(h.turns()); n != 1 {
		t.Errorf("product ran %d times; mentioning itself must not start another turn", n)
	}
}

func TestHandoffChainStopsAfterMaxHops(t *testing.T) {
	h := newHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.addAgent(&AgentConfig{Name: "qa", ID: 300, Username: "qa_bot"})
	h.replyAs("product", "@eng_bot over to you")
	h.replyAs("engineer", "@qa_bot over to you")
	h.replyAs("qa", "@pm_bot over to you")

	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	h.room.runs.Wait()

	var ran []string
	for _, turn := range h.turns() {
		for _, a := range []string{"product", "engineer", "qa"} {
			if strings.Contains(turn, "Respond as the "+a+" agent") {
				ran = append(ran, a)
			}
		}
	}
	// A human started product; then maxHops (2) handoffs, so qa's mention of product goes nowhere.
	if want := []string{"product", "engineer", "qa"}; !reflect.DeepEqual(ran, want) {
		t.Errorf("turns ran %q, want %q", ran, want)
	}
}

// Two requests for the same thing start two chains, and each hands off. A message Telegram
// delivers twice is one chain, so the second time its handoff is a duplicate.
func TestDuplicateHandoffIsDroppedWithinItsChain(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.cfg.DefaultAgent = "product"
	h.room.state.SetActive(h.project)
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.replyAs("product", "@eng_bot is the cache stale?")
	ask := func(id int) {
		h.ui.onMessage(context.Background(), &models.Message{ID: id, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: "ask eng about the cache"})
		h.room.runs.Wait()
	}
	engineer := func() (n int) {
		for _, turn := range h.turns() {
			if strings.Contains(turn, "Respond as the engineer agent") {
				n++
			}
		}
		return n
	}

	ask(10)
	ask(10)
	if n := engineer(); n != 1 {
		t.Errorf("engineer ran %d times for one message delivered twice, want 1", n)
	}
	ask(11)
	if n := engineer(); n != 2 {
		t.Errorf("engineer ran %d times after a second request, want 2", n)
	}
}

func TestOutboxPostHandsOff(t *testing.T) {
	h := newHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot", AllowedTools: "Read,Edit(docs/**)"})
	writeOutbox(t, h, "1-a.json", `{"agent":"product","text":"@eng_bot is the cache stale?"}`)

	h.room.flushOutbox(context.Background(), h.project)
	h.room.runs.Wait()

	turns := h.turns()
	if len(turns) != 1 || !strings.Contains(turns[0], "Respond as the engineer agent") ||
		!strings.Contains(turns[0], "product: @eng_bot is the cache stale?") ||
		!strings.Contains(turns[0], "The product agent (not a human) addressed you") ||
		!strings.Contains(turns[0], "\nsettings: user\nallowed: Read\n") {
		t.Fatalf("an outbox post that mentions the engineer should run it read-only; turns:\n%s", turns)
	}
}

func TestQueuedReplyKeepsItsHandoffDepth(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.addAgent(&AgentConfig{Name: "qa", ID: 300, Username: "qa_bot"})
	h.replyAs("engineer", "@qa_bot over to you")

	h.tg.setFailing(true)
	h.room.runAgent(ctx, "engineer", Chat{Name: h.project}, 0, caller{agent: "product", hops: maxHops})
	h.tg.setFailing(false)
	dir, _ := h.room.cfg.OutboxDir(h.project)
	queued, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(queued) != 1 {
		t.Fatalf("want the rejected reply queued in the outbox, found %v", queued)
	}
	old := time.Now().Add(-5 * time.Second)
	os.Chtimes(queued[0], old, old)
	h.room.flushOutbox(ctx, h.project)
	h.room.runs.Wait()

	if msgs := h.tg.messages(); len(msgs) != 1 || msgs[0] != "[proj] @qa_bot over to you" {
		t.Fatalf("group got %q, want the engineer's reply delivered on retry", msgs)
	}
	if n := len(h.turns()); n != 1 {
		t.Errorf("%d turns ran; the retried reply was %d handoffs deep, so it must hand off to nobody", n, maxHops)
	}
}

func TestRelayCapsHandoffsPerWindow(t *testing.T) {
	var g relay
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	for i := 0; i < relayLimit; i++ {
		if !g.admit("proj", 1, "product", "engineer", fmt.Sprint("question ", i), now) {
			t.Fatalf("handoff %d refused under the limit", i+1)
		}
	}
	if g.admit("proj", 1, "qa", "engineer", "one more", now.Add(relayWindow/2)) {
		t.Error("a handoff over the limit got through")
	}
	if !g.admit("other", 2, "qa", "engineer", "other room", now) {
		t.Error("another room's handoff was refused because this room used the cap")
	}
	later := now.Add(relayWindow + time.Second)
	if !g.admit("proj", 1, "qa", "engineer", "one more", later) || !g.admit("proj", 1, "product", "engineer", "question 0", later) {
		t.Error("handoffs still refused after the window passed")
	}
}

func TestConfigReadsTheBotIDFromItsToken(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(cfgPath, []byte("chat_id: 1\nallowed_users: [7]\nworkspace_root: "+t.TempDir()+
		"\nlistener: product\nagents:\n  product: {token_env: TG_TEST_TOKEN}\n"), 0o644)

	t.Setenv("TG_TEST_TOKEN", "123456:AAH-xyz")
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if id := cfg.Agents["product"].ID; id != 123456 {
		t.Errorf("bot ID = %d, want 123456", id)
	}

	t.Setenv("TG_TEST_TOKEN", "AAH-no-id")
	_, err = LoadConfig(cfgPath)
	if err == nil || !strings.Contains(err.Error(), "product") || !strings.Contains(err.Error(), "TG_TEST_TOKEN") ||
		strings.Contains(err.Error(), "AAH") {
		t.Errorf("LoadConfig error = %v, want one naming the agent and its env but not the token", err)
	}
}

func TestOutboxFileCannotStretchTheHopLimit(t *testing.T) {
	h := newHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.addAgent(&AgentConfig{Name: "qa", ID: 300, Username: "qa_bot"})
	h.replyAs("engineer", "@qa_bot over to you")
	h.replyAs("qa", "@pm_bot over to you")
	h.replyAs("product", "@eng_bot back to you")
	writeOutbox(t, h, "1-a.json", `{"agent":"product","text":"@eng_bot look","hops":-5}`)

	h.room.flushOutbox(context.Background(), h.project)
	h.room.runs.Wait()

	if n := len(h.turns()); n != maxHops {
		t.Errorf("%d turns ran from an agent's outbox post, want %d (a negative hops counts as 0)", n, maxHops)
	}
}

func TestReadOnlyTurnKeepsPluginsAndDeniesButNoAllows(t *testing.T) {
	h := newHarness(t)
	account := t.TempDir()
	h.room.cfg.ClaudeConfigDir = account
	os.WriteFile(filepath.Join(account, "settings.json"), []byte(`{"enabledPlugins":{"pstack@x":true},"model":"opus",
		"permissions":{"allow":["Bash(git commit:*)"],"deny":["Bash(rm:*)"],"defaultMode":"acceptEdits"}}`), 0o644)
	proj, _ := h.room.cfg.ProjectDir(h.project)
	os.MkdirAll(filepath.Join(proj, ".claude"), 0o755)
	os.WriteFile(filepath.Join(proj, ".claude", "settings.json"), []byte(`{"permissions":{"allow":["Write"],"deny":["Read(.env)"]}}`), 0o644)
	os.WriteFile(filepath.Join(proj, ".claude", "settings.local.json"), []byte(`{"permissions":{"deny":["Bash(kill:*)"]}}`), 0o644)
	h.room.state.Append(h.project, "engineer", "@pm_bot status?")

	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{agent: "engineer", hops: 1})

	raw, err := os.ReadFile(filepath.Join(h.bin, "settings.json"))
	if err != nil {
		t.Fatalf("a read-only turn should pass --settings: %v", err)
	}
	var got struct {
		EnabledPlugins map[string]bool `json:"enabledPlugins"`
		Model          string          `json:"model"`
		Permissions    map[string]any  `json:"permissions"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("--settings isn't JSON: %v\n%s", err, raw)
	}
	if !got.EnabledPlugins["pstack@x"] || got.Model != "opus" {
		t.Errorf("account settings (plugins, model) were lost: %s", raw)
	}
	if len(got.Permissions) != 1 || !reflect.DeepEqual(got.Permissions["deny"], []any{"Bash(rm:*)", "Read(.env)", "Bash(kill:*)"}) {
		t.Errorf("permissions should hold only every deny rule, got %v", got.Permissions)
	}
}

func TestReadOnlyTurnStillGetsTheProjectsClaudeMd(t *testing.T) {
	h := newHarness(t)
	proj, _ := h.room.cfg.ProjectDir(h.project)
	os.MkdirAll(filepath.Join(proj, ".claude"), 0o755)
	os.WriteFile(filepath.Join(proj, "CLAUDE.md"), []byte("project rule: run make check"), 0o644)
	os.WriteFile(filepath.Join(proj, ".claude", "CLAUDE.md"), []byte("project rule: never touch vendor/"), 0o644)
	system := func() string { raw, _ := os.ReadFile(filepath.Join(h.bin, "system.txt")); return string(raw) }

	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{agent: "engineer", hops: 1})
	for _, want := range []string{"project rule: run make check", "project rule: never touch vendor/"} {
		if !strings.Contains(system(), want) {
			t.Errorf("read-only turn's system prompt lacks %q:\n%s", want, system())
		}
	}

	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
	if strings.Contains(system(), "project rule") {
		t.Errorf("a human's turn loads CLAUDE.md itself; agentroom shouldn't add it twice:\n%s", system())
	}
}

func TestBusyAgentDoesNotAnnounceAHandoffItQueues(t *testing.T) {
	h := newHarness(t)
	lock := h.room.lock("product", h.project)
	lock.Lock()
	done := make(chan struct{})
	go func() {
		h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{agent: "engineer", hops: 1})
		close(done)
	}()
	time.Sleep(100 * time.Millisecond) // let the handoff find the agent busy
	lock.Unlock()
	<-done

	for _, m := range h.tg.messages() {
		if strings.Contains(m, "Still working") {
			t.Errorf("a handed-off turn told the group the agent is busy: %q", m)
		}
	}
	if n := len(h.turns()); n != 1 {
		t.Errorf("%d turns ran, want the queued handoff to run once the agent is free", n)
	}
}

func TestHandedOffAnswerRepliesToThePostThatAskedIt(t *testing.T) {
	h := newHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.replyAs("product", "@eng_bot is the cache stale?")
	h.room.state.Append(h.project, "@me", "/pm check the cache")

	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 77, caller{})
	h.room.runs.Wait()

	h.tg.mu.Lock()
	defer h.tg.mu.Unlock()
	if len(h.tg.sent) != 2 {
		t.Fatalf("group got %q, want product's post and the engineer's answer", h.tg.sent)
	}
	if h.tg.replyTo[0] != 77 || h.tg.replyTo[1] != 1001 {
		t.Errorf("replies went to %v, want product under the human's message 77 and the engineer under product's post 1001", h.tg.replyTo)
	}
}

// sameJSON reports whether raw holds the same JSON value as want.
// sameJSON compares a read-only turn's --settings with want, leaving out the sandbox block,
// which TestReadOnlyTurnRunsShellInASandbox checks.
func sameJSON(raw []byte, want string) bool {
	var got map[string]any
	var w any
	if json.Unmarshal(raw, &got) != nil || json.Unmarshal([]byte(want), &w) != nil {
		return false
	}
	delete(got, "sandbox")
	return reflect.DeepEqual(any(got), w)
}

// readOnlyTurn runs product as handed off by engineer and returns the --setting-sources value,
// the --settings JSON and the system prompt that the fake claude received.
func (h *harness) readOnlyTurn() (sources string, settings []byte, system string) {
	h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{agent: "engineer", hops: 1})
	turns := h.turns()
	_, sources, _ = strings.Cut(turns[len(turns)-1], "\nsettings: ")
	sources, _, _ = strings.Cut(sources, "\n")
	settings, _ = os.ReadFile(filepath.Join(h.bin, "settings.json"))
	raw, _ := os.ReadFile(filepath.Join(h.bin, "system.txt"))
	return sources, settings, string(raw)
}

// An account settings.json that can't add tools is loaded by Claude Code itself, with the
// account's skills, CLAUDE.md and rules. One that can is filtered by agentroom instead.
func TestReadOnlyTurnLoadsASafeAccountItself(t *testing.T) {
	h := newHarness(t)
	account := t.TempDir()
	h.room.cfg.ClaudeConfigDir = account
	os.WriteFile(filepath.Join(account, "CLAUDE.md"), []byte("account rule: be brief"), 0o644)
	proj, _ := h.room.cfg.ProjectDir(h.project)
	os.MkdirAll(filepath.Join(proj, ".claude"), 0o755)
	os.WriteFile(filepath.Join(proj, ".claude", "settings.json"), []byte(`{"model":"haiku","permissions":{"allow":["Write"],"deny":["Read(.env)"]}}`), 0o644)

	for _, c := range []struct{ name, account, sources, settings string }{
		{"no settings.json", "", "user", `{"permissions":{"deny":["Read(.env)"]}}`},
		{"deny rules only", `{"model":"opus","permissions":{"deny":["Bash(rm:*)"]}}`, "user", `{"permissions":{"deny":["Read(.env)"]}}`},
		{"allow rules", `{"model":"opus","permissions":{"allow":["Bash(git commit:*)"],"deny":["Bash(rm:*)"]}}`, "",
			`{"model":"opus","permissions":{"deny":["Bash(rm:*)","Read(.env)"]}}`},
		{"a permission mode", `{"permissions":{"defaultMode":"acceptEdits"}}`, "", `{"permissions":{"deny":["Read(.env)"]}}`},
	} {
		os.Remove(filepath.Join(account, "settings.json"))
		if c.account != "" {
			os.WriteFile(filepath.Join(account, "settings.json"), []byte(c.account), 0o644)
		}
		sources, settings, system := h.readOnlyTurn()
		if sources != c.sources || !sameJSON(settings, c.settings) {
			t.Errorf("%s: --setting-sources %q --settings %s, want %q and %s", c.name, sources, settings, c.sources, c.settings)
		}
		if inlined := strings.Contains(system, "account rule: be brief"); inlined != (c.sources == "") {
			t.Errorf("%s: account CLAUDE.md inlined = %v, want it only when Claude Code doesn't load the account", c.name, inlined)
		}
	}
}

// The project's hooks load only with the project source, which a read-only turn skips.
func TestReadOnlyTurnKeepsTheProjectsHooks(t *testing.T) {
	h := newHarness(t)
	account := t.TempDir()
	h.room.cfg.ClaudeConfigDir = account
	proj, _ := h.room.cfg.ProjectDir(h.project)
	os.MkdirAll(filepath.Join(proj, ".claude"), 0o755)
	hook := func(cmd string) string {
		return `{"matcher":"Bash","hooks":[{"type":"command","command":"` + cmd + `"}]}`
	}
	os.WriteFile(filepath.Join(proj, ".claude", "settings.json"), []byte(`{"hooks":{"PreToolUse":[`+hook("project")+`],"Stop":[`+hook("stop")+`]}}`), 0o644)
	os.WriteFile(filepath.Join(proj, ".claude", "settings.local.json"), []byte(`{"hooks":{"PreToolUse":[`+hook("local")+`]}}`), 0o644)
	accountHooks := `"hooks":{"PreToolUse":[` + hook("account") + `],"SessionStart":[` + hook("start") + `]}`

	os.WriteFile(filepath.Join(account, "settings.json"), []byte(`{`+accountHooks+`}`), 0o644)
	_, settings, _ := h.readOnlyTurn()
	want := `{"permissions":{"deny":[]},"hooks":{"PreToolUse":[` + hook("project") + `,` + hook("local") + `],"Stop":[` + hook("stop") + `]}}`
	if !sameJSON(settings, want) {
		t.Errorf("safe account: --settings %s\nwant %s", settings, want)
	}

	os.WriteFile(filepath.Join(account, "settings.json"), []byte(`{"permissions":{"allow":["Read"]},`+accountHooks+`}`), 0o644)
	_, settings, _ = h.readOnlyTurn()
	want = `{"permissions":{"deny":[]},"hooks":{"PreToolUse":[` + hook("account") + `,` + hook("project") + `,` + hook("local") + `],` +
		`"SessionStart":[` + hook("start") + `],"Stop":[` + hook("stop") + `]}}`
	if !sameJSON(settings, want) {
		t.Errorf("account that allows tools: --settings %s\nwant %s", settings, want)
	}
}

// A read-only turn skips the project source, so agentroom inlines every instruction file it
// would have loaded, and the account's when Claude Code doesn't load the account either.
func TestReadOnlyTurnGetsTheInstructionFilesClaudeCodeWouldLoad(t *testing.T) {
	h := newHarness(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	account := t.TempDir()
	h.room.cfg.ClaudeConfigDir = account
	proj, _ := h.room.cfg.ProjectDir(h.project)
	write := func(path, text string) {
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(text), 0o644)
	}
	write(filepath.Join(account, "settings.json"), `{"permissions":{"allow":["Read"]}}`)
	write(filepath.Join(account, "CLAUDE.md"), "account rule: be brief")
	write(filepath.Join(account, "rules", "tone.md"), "account rule: no emoji")
	write(filepath.Join(h.room.cfg.WorkspaceRoot, "CLAUDE.md"), "parent rule: workspace")
	write(filepath.Join(proj, "CLAUDE.md"), "project rule: run make check\nSee @docs/guide.md and ask @eng_bot.\n"+
		"```\n@docs/fenced.md\n```\n")
	write(filepath.Join(proj, "docs", "guide.md"), "guide: imported\n@../notes/deep.md\n")
	write(filepath.Join(proj, "notes", "deep.md"), "deep: nested import\nback to @../CLAUDE.md\n")
	write(filepath.Join(proj, "docs", "fenced.md"), "fenced: must not load")
	write(filepath.Join(proj, ".claude", "CLAUDE.md"), "project rule: never touch vendor/")
	write(filepath.Join(proj, "CLAUDE.local.md"), "local rule: mine\n@~/personal.md\n")
	write(filepath.Join(home, "personal.md"), "home import: mine too")
	write(filepath.Join(proj, ".claude", "rules", "style.md"), "rule: always")
	write(filepath.Join(proj, ".claude", "rules", "docs", "tone.md"), "---\ndescription: docs\n---\nrule: nested, no paths")
	write(filepath.Join(proj, ".claude", "rules", "go", "tests.md"), "---\npaths:\n  - \"**/*.go\"\n---\nrule: go files only")
	project := []string{"parent rule: workspace", "project rule: run make check", "ask @eng_bot.", "guide: imported",
		"deep: nested import", "project rule: never touch vendor/", "local rule: mine", "home import: mine too",
		"rule: always", "rule: nested, no paths"}

	_, _, system := h.readOnlyTurn()
	for _, want := range append([]string{"account rule: be brief", "account rule: no emoji"}, project...) {
		if n := strings.Count(system, want); n != 1 {
			t.Errorf("system prompt has %q %d times, want once", want, n)
		}
	}
	for _, skip := range []string{"fenced: must not load", "rule: go files only"} {
		if strings.Contains(system, skip) {
			t.Errorf("system prompt has %q", skip)
		}
	}
	if n := strings.Count(system, "\n\nContents of "); n != 11 {
		t.Errorf("system prompt inlines %d files, want 11:\n%s", n, system)
	}

	os.Remove(filepath.Join(account, "settings.json")) // now Claude Code loads the account itself
	_, _, system = h.readOnlyTurn()
	for _, want := range project {
		if !strings.Contains(system, want) {
			t.Errorf("safe account: system prompt lacks %q", want)
		}
	}
	if strings.Contains(system, "account rule") {
		t.Errorf("safe account: agentroom inlined the account's files, which Claude Code loads itself:\n%s", system)
	}
}

// In a forum group, an answer and the handoff it starts stay in the topic the human asked in.
func TestAnswersStayInTheTopicTheyWereAskedIn(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	h.room.cfg.DefaultAgent = "product"
	h.room.state.SetActive(h.project)
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.replyAs("product", "@eng_bot is the cache stale?")

	h.ui.onMessage(context.Background(), &models.Message{ID: 60, Chat: models.Chat{ID: 1, IsForum: true},
		From: &models.User{ID: 7, Username: "me"}, Text: "check the cache", MessageThreadID: 50, IsTopicMessage: true,
		ReplyToMessage: &models.Message{ID: 50, From: &models.User{ID: 8, Username: "bob"}}})
	h.room.runs.Wait()

	h.tg.mu.Lock()
	defer h.tg.mu.Unlock()
	if len(h.tg.sent) != 2 || !reflect.DeepEqual(h.tg.replyTo, []int{60, 1001}) {
		t.Fatalf("group got %q replying to %v, want product under 60 and the engineer under product's post", h.tg.sent, h.tg.replyTo)
	}
	if !reflect.DeepEqual(h.tg.threads, []int{50, 50}) {
		t.Errorf("answers went to topics %v, want both in topic 50", h.tg.threads)
	}
}

// syncBuffer is a log output that the test can read while goroutines write to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}
func (b *syncBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.buf.String() }

// Shutdown kills running Claude calls, and Listen returns only once the turns that made
// them ended, including a handoff that an outbox post started.
func TestShutdownWaitsForAHandoffTheOutboxStarted(t *testing.T) {
	h := newHarness(t)
	h.addAgent(&AgentConfig{Name: "engineer", ID: 200, Username: "eng_bot"})
	h.setMode("slow")
	writeOutbox(t, h, "1-a.json", `{"agent":"product","text":"@eng_bot is the cache stale?"}`)
	logs := &syncBuffer{}
	prev := log.Writer()
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	returned := make(chan string, 1)
	go func() {
		h.room.Listen(ctx)
		returned <- logs.String() // what the turns had logged when Listen returned
	}()
	waitFor(t, "the engineer's claude started", func() bool { return exists(filepath.Join(h.bin, "started")) })
	cancel()

	select {
	case got := <-returned:
		if !strings.Contains(got, "engineer@proj: the turn was stopped") {
			t.Errorf("Listen returned before the engineer's turn ended; the log then was:\n%s", got)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Listen didn't return within 15s of shutdown")
	}
}

func TestReadOnlyTurnRunsShellInASandbox(t *testing.T) {
	h := newHarness(t)
	t.Setenv("GOCACHE", "/cache/go-build")
	account := t.TempDir()
	h.room.cfg.ClaudeConfigDir = account
	h.room.cfg.Agents["product"].AddDirs = []string{"/shared/specs"}
	proj, _ := h.room.cfg.ProjectDir(h.project)

	sources, settings, _ := h.readOnlyTurn()
	var got struct {
		Sandbox map[string]any `json:"sandbox"`
	}
	json.Unmarshal(settings, &got)
	want := map[string]any{
		"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": false,
		"filesystem": map[string]any{"denyWrite": []any{proj, "/shared/specs"}, "allowWrite": []any{"/cache/go-build"}},
	}
	if !reflect.DeepEqual(got.Sandbox, want) {
		t.Errorf("read-only turn's sandbox = %v, want %v", got.Sandbox, want)
	}
	if sources != "user" {
		t.Errorf("an account without settings should still load as the user source, got %q", sources)
	}

	// An account with its own sandbox settings could widen the write paths, so agentroom
	// stops Claude Code from loading it.
	os.WriteFile(filepath.Join(account, "settings.json"), []byte(`{"sandbox":{"filesystem":{"allowWrite":["."]}}}`), 0o644)
	if sources, _, _ := h.readOnlyTurn(); sources != "" {
		t.Errorf("an account with sandbox settings loaded as source %q, want none", sources)
	}
}

func TestTheTUIFrontEndNeedsNoTelegramSettings(t *testing.T) {
	write := func(body string) (*Config, error) {
		p := filepath.Join(t.TempDir(), "config.yaml")
		os.WriteFile(p, []byte("workspace_root: "+t.TempDir()+"\n"+body), 0o644)
		return LoadConfig(p)
	}
	cfg, err := write("frontend: tui\nagents:\n  product: {command: pm}\n  engineer: {command: eng, username: team_eng_bot}\n")
	if err != nil {
		t.Fatalf("a TUI config with no chat_id, allowed_users, tokens or listener: %v", err)
	}
	room := &Room{cfg: cfg}
	if got := room.route("@engineer why is it red?", nil, Chat{}); got != "engineer" {
		t.Errorf("@engineer routed to %q, want engineer (its bot's username means nothing in the TUI)", got)
	}

	for name, body := range map[string]string{
		"telegram without tokens":              "agents:\n  product: {token_env: TG_UNSET_TOKEN}\nchat_id: 1\nallowed_users: [7]\nlistener: product\n",
		"telegram without chat_id":             "allowed_users: [7]\nagents: {}\n",
		"an unknown front end":                 "frontend: slack\n",
		"tui with a listener that is no agent": "frontend: tui\nlistener: ghost\nagents:\n  product: {}\n",
		"tui agents sharing a command":         "frontend: tui\nagents:\n  a: {command: x}\n  b: {command: x}\n",
	} {
		if _, err := write(body); err == nil {
			t.Errorf("%s: LoadConfig accepted it", name)
		}
	}
}

// stamped is Claude session id as a turn of agent in project ("" for the workspace) saves it,
// under the agent's current prompt: one saved without its prompt's stamp starts fresh.
func stamped(t *testing.T, r *Room, agent, project, id string) string {
	t.Helper()
	a := r.cfg.Agents[agent]
	sc, err := r.cfg.scope(project)
	if err != nil {
		t.Fatal(err)
	}
	system, err := sc.system(a)
	if err != nil {
		t.Fatal(err)
	}
	return id + "@" + sc.promptStamp(a, system)
}
