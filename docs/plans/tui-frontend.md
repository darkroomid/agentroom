# Plan: a TUI as a second front end, chosen in config

## What changes

agentroom gets one more way to run. `frontend: tui` in config.yaml opens a terminal UI in
the same process: a project list, one chat pane per project, the input line, and buttons you
can tap with the keyboard. `frontend: telegram` (the default) keeps today's behaviour, with
no change. The room logic stays shared: commands, routing, agent runs, handoffs, the outbox,
review cards and plan approval. Only the layer that sends and receives messages changes.

One front end per process. Running both at once would need message IDs and reply chains
mapped across two surfaces. That costs more than it gives, and nobody asked for it.

## Landing order and dependencies

    PR1 chat types ──► PR2 Frontend seam ──► PR3 config + neutral wording ──► PR4 TUI ──► PR5 docs

The PRs land in a strict chain because each one edits the same files the next one builds on
(room.go, taps.go, plans.go). None of them can branch from trunk on its own.

| PR | Touches | Review-gated |
| --- | --- | --- |
| PR1 | taps.go, plans.go, reviews.go, todos.go, prd.go, backlog_cmd.go, docview.go, room.go, new chat.go | no |
| PR2 | room.go, topics.go, taps.go, commands.go, docview.go, main.go, new telegram.go, agentroom_test.go harness | no |
| PR3 | config.go, room.go (prompt), prompts/*.md, config.example.yaml | no |
| PR4 | new tui/ or tui.go, main.go, go.mod | **yes**, it adds an interaction |
| PR5 | README.md, GUIDE.md, config.example.yaml | no |

## The data shape (settle this first)

Today the room speaks Telegram's types everywhere: `models.InlineKeyboardButton`,
`*models.Message`, `*bot.Bot`, `*models.CallbackQuery`, and `replyTo int` as a Telegram
message ID. The whole Bot API surface in use is nine methods: SendMessage ×3,
AnswerCallbackQuery ×6, SendChatAction, SendDocument, EditMessageReplyMarkup, SetMyCommands,
GetChat, CreateForumTopic, Start.

If the room had been built for two front ends from the start, it would speak this:

```go
// chat.go: what the room says and hears, whatever shows it.
type Button struct{ Label, Data string } // Data keeps today's strings: "run:<project>:<token>", "plan-ok:…"

type Post struct {
	As       string     // agent name; the listener when the room itself answers
	Project  string     // "" for a workspace answer
	Text     string
	Markdown bool
	Buttons  [][]Button
	ReplyTo  int        // a message ID the front end gave out; 0 for none
}

// Inbound is one thing a person did: typed a message or tapped a button.
type Inbound struct {
	Msg   int    // this message's ID, or the ID of the message whose button was tapped
	From  string // the transcript's name for the author
	Text  string // typed text; "" for a tap
	Tap   string // button data; "" for a message
	Here  string // project this place is bound to (a topic, a TUI pane); "" = the active one
	Quote *Quote // what it replies to, if anything

	Answer func(text string)          // the toast after a tap; a no-op where there is none
	Clear  func()                     // drop the tapped message's buttons
	Bind   func(project string) bool  // link this place to a project (/use in a topic); nil if it can't
}
type Quote struct{ Agent, Text string } // Agent is "" when a person wrote it

type Frontend interface {
	Run(ctx context.Context, in func(context.Context, Inbound)) error // blocks until ctx ends
	Post(ctx context.Context, p Post) (int, error)
	File(ctx context.Context, p Post, name string, page []byte) (int, error) // docview's HTML pages
	Typing(ctx context.Context, agent, project string) (stop func())
}
```

Decisions this shape makes:

- Topics are Telegram's business. Mapping project ↔ topic, `detectForum`, `learnTopic` and
  `threadOf` all move into the Telegram front end. It fills `Here` and picks the topic inside
  `Post`. The room only sees project names. In the TUI, the pane you type in is `Here`.
- Tap handles are closures (`Answer`, `Clear`), so `*bot.Bot` and the callback query ID never
  reach the room.
- `route` reads `Quote.Agent` instead of comparing bot user IDs. `sender` disappears from the
  room because the front end fills `From`.
- `/menu` and `SetMyCommands` are Telegram-only. The TUI shows the same keys as a fixed bar.

### As built in PR2 (supersedes the sketch above where they differ)

`chat.go` holds the shape that landed. Two changes from the sketch:

- No `Here` or `Bind` closures on `Inbound`. The room already passes a message ID (`replyTo`)
  everywhere, so `Frontend` answers questions about it: `Place(msg) (project, linkable)` and
  `Bind(msg, project)`. No command's signature changed.
- `Frontend` gained `Menu(ctx, replyTo)` for `/menu`. A review decision's ID for Noodle is a
  fresh value per tap (`agentroom-<unix nanos, base 36>`), not Telegram's callback ID.

Doc captions are Markdown now. Telegram turns them into the same HTML as before, except a
title with `*x*` or `_x_` in it renders as emphasis instead of literally.

## Status (2026-12-06)

All five PRs landed on `feat/tui` as commits c2a50ae, 06f63e8, ca36d05, c4c3557 and 7246ec7, not
yet merged to main. A box is ticked only when a commit, a test or a check run on 2026-12-06 shows it.
Still open:

- PR1, PR2 and PR3's live checks against the real Telegram group. No run is recorded.
- PR4's live scenario 4 (a Noodle review card). It needs a Noodle loop.
- PR4's operator review of the key bindings and layout, before merge.

Checked on 2026-12-06: `grep -l 'models\.' *.go` and `grep -l 'go-telegram' *.go` (tests aside)
each list only commands.go, telegram.go and topics.go, a stricter result than PR1 and PR2 promised.
`go test -race ./...` passes. PR2's recording front end gave way to the TUI itself, the second
Frontend the tests drive. The @name handoff is TestGroupCommandsTakeAnAgentsNameOrHandle's
`@engineer`. PR3's config test is TestTheTUIFrontEndNeedsNoTelegramSettings.

## PR1: the room's own Button type

- [x] Depends on: nothing
- [x] Files: new chat.go (Button, Post); every file listed for PR1 above
- [x] Change: replace `models.InlineKeyboardButton` with `Button` in all room code. `sendIn`
      converts to Telegram's type at the last step. This is a mechanical swap, so write it as
      a gofmt -r rule or an ast-grep rewrite and commit the rule in the PR description.
- [x] Result: `grep -l 'models\.' *.go` lists only room.go, topics.go, taps.go (menu),
      commands.go and docview.go (SendDocument).
- [x] Unit: `go test -race ./...` green with no test edited except type names
- [ ] Live: run against the real group, `/plans`, tap Plan, tap Approve. Same buttons, same result.
- [x] Perf: n/a, no hot path

## PR2: the Frontend seam, Telegram behind it

- [x] Depends on: PR1
- [x] Files: new telegram.go takes bots, onMessage's Telegram half, onButton's parsing,
      topics.go, showMenu, RegisterCommands, typing, sendIn and the SendDocument half of
      docview. `Room` keeps `ui Frontend` in place of `bots`. `command`, `onButton` and
      `onTap` take an `Inbound`, so `replyTo`, `Here` and the closures travel together.
- [x] Change: `Room.onInbound(ctx, Inbound)` becomes the single entry point. It is today's
      onMessage after the Telegram filtering, plus onButton after the allow-list check.
      The allow-list stays in the Telegram front end, because it is a Telegram boundary.
- [x] Result: `grep -l 'go-telegram' *.go` lists only telegram.go, topics.go, commands.go and
      tests. (topics.go and commands.go are Telegram's own; telegram_html.go never imported it.)
- [x] Unit: the harness builds the room through `newTelegram(cfg, bots)` against fakeTelegram.
      Every existing test passes unchanged in what it asserts. Add one test: a fake Frontend
      that records Posts runs `/projects` and gets the same text and buttons the Telegram
      test sees. That proves the room no longer needs Telegram.
- [ ] Live: real group with Topics on. A post lands in its project's topic, `/use` inside a
      topic links it, a review card's Approve merges, `/plans detail <id>` sends the HTML files.
- [x] Perf: n/a

## PR3: config picks the front end; agents stop saying "Telegram"

- [x] Depends on: PR2
- [x] Files: config.go, room.go (runAgent prompt), prompts/*.md, config.example.yaml, main.go
      (as built: also plans.go's addressProduct, and the descriptions of the execute, qa,
      telegram-post and tech-spec skills; the telegram-post skill keeps its name)
- [x] Change: `frontend: telegram | tui`, defaulting to telegram. Only telegram requires
      chat_id, allowed_users, tokens and listener tokens. Add `AgentConfig.Handle()`, which
      returns `Username` or else the agent's name. `mentions` uses it, so `@engineer` hands
      off in the TUI where no bot usernames exist. The prompts say "the team chat"
      instead of "Telegram group", and room.go:456 says the same.
- [x] Result: a config with `frontend: tui` and no tokens loads. A telegram config with a
      missing token still fails with today's message.
- [x] Unit: table test over LoadConfig for both modes. Handoff test with an empty Username
      and `@engineer` in the reply.
- [ ] Live: `go run . config.yaml` with today's config behaves as before.
- [x] Perf: n/a

## PR4: the TUI front end

- [x] Depends on: PR3
- [x] Files: tui.go (or `tui/` if it grows past ~600 lines), main.go, go.mod
      (bubbletea, bubbles, lipgloss, glamour)
- [x] Change: `newTUI(cfg, state)` implements Frontend.
  - Layout: a project list on the left (▶ active, 🍜 when Noodle runs, a dot for unread), the
    selected project's chat in a viewport, and an input line at the bottom. A pane for the
    workspace holds answers with `Project == ""`.
  - History: on open, each pane loads its project's lines from `state.Log`, so the TUI starts
    with context. The outbox already persisted while it was closed and flushes on start.
  - Messages: the agent's name in its own colour. Markdown goes through glamour.
  - Buttons: drawn as `[1 Approve] [2 Change]` under the message. Alt+1…9 taps the newest
    message's buttons. Tab moves focus up through earlier messages. A tap builds an Inbound
    with `Tap = Button.Data`, so taps.go, plans.go and reviews.go run unchanged.
  - Confirmations from the `sure` table appear as one more message with a Yes button, as
    they do today.
  - Typing: a status line saying "engineer is working… 0:42".
  - Files: `File` writes the page to `<workspace>/.agentroom/view/<name>` and posts its
    path. `o` opens it with xdg-open/open.
  - The menu keys become a bar: F1 Todos, F2 Plans, F3 Noodle, F4 Projects, F5 Where, F6 PRDs.
  - Logs: `log` goes to `<state dir>/agentroom.log` in TUI mode, because stderr would tear the
    screen.
  - Quit: Ctrl+C cancels ctx. Shutdown waits for Claude runs as `Listen` does today, and shows
    "waiting for N runs" until they end.
- [x] Result: `go run . config.yaml` with `frontend: tui` opens the UI and works end to end.
- [x] Unit: drive the bubbletea model with key messages (teatest). Typing `/projects` shows the
      list, Alt+1 on it switches project, and a fake Post with buttons renders `[1 …]`.
- [ ] Live (control-cli, tmux send-keys plus capture-pane, pass predicates):
  1. Typing `/projects` shows every workspace folder.
  2. Typing `@product add a health endpoint` shows "product is working", and a reply from
     product appears in that project's pane.
  3. A plan waiting for approval shows Approve. Alt+1 approves it, and the item moves to
     queued in `/todos`.
  4. `/noodle start`, then a review card from QA. Approve merges, and `noodle status` agrees.
  5. Ctrl+C during a run exits after the run and leaves the terminal clean (`stty -a` unchanged).
- [x] Perf: a pane with 2,000 transcript lines scrolls and redraws under 16 ms per frame.
      Probe: a teatest benchmark of View(). The baseline is measured on the first commit of
      this PR. Fails at more than 16 ms.
- [ ] Operator review before merge: the key bindings and layout are an interaction call.

As built:
- Tests drive the real model through `Update` with key messages and read the screen with
  ANSI stripped. They don't use teatest; that would be one more dependency for the same checks.
- Replies follow Telegram's rule: an answer goes next to the message it answers, tagged
  `[project]` outside that project's pane. Typing in a project's pane is about that project.
- A pane draws its newest 500 messages (the transcript keeps 500 lines) with a line
  counting the rest, so a redraw costs the same however long agentroom runs.
- Perf: redraw after a new message in a pane holding 2000+ messages, BenchmarkTUIRedraw,
  4.2 to 4.8 ms over 5 runs (budget 16 ms). Before the per-message cache and the 500 cap it
  was 11 to 16 ms: lipgloss restyling every message, then the viewport measuring every line.
- Live: the real binary in a pseudo-terminal (no tmux here), with a fake claude. Scenarios 1,
  2, 3 and 5 pass, plus F4. Scenario 4 (a Noodle review card) wasn't run: it needs a Noodle
  loop. The tap goes through the same onButton path the Telegram tests cover.
- bubbletea v1 asks the terminal for its background colour at startup (its `init`). A
  terminal that never answers loses the first keys typed. Real terminals answer at once.

## PR5: docs

- [x] Depends on: PR4
- [x] Files: README.md (a "Run in the terminal" section), GUIDE.md (choosing a front end, TUI
      keys), config.example.yaml (`frontend:` with a comment)
- [x] Verify: a fresh reader can start the TUI from the README alone. Check it by following
      the README in a clean shell.

As built: README "Run in the terminal", GUIDE 10.4 (how-to and keys), a pointer from the
GUIDE's intro and section 11, the start-up errors from PR3 in 13, and a TUI table in 13.
The scripts' hints name the TUI too. Verified in a clone with an empty HOME: the README's
commands, then the real binary in a pseudo-terminal showed the panes and keys, listed the
new project for /projects, and exited 0 on Ctrl+C. A fix landed first, in its own commit:
with frontend: tui the config drops the agents' bot usernames, so a config made from
config.example.yaml mentions agents by name.

## Open questions (product calls, not settled by running anything)

1. Should the TUI ever run alongside Telegram, for example a TUI on the laptop while the
   group gets pings? This plan says no. Saying yes later means a fan-out Frontend that wraps
   two, plus an ID map. The seam from PR2 allows that without redoing anything.
2. Who is the TUI user in the transcript? This plan uses `@$USER`.

## What stays unproven until PR4 runs

- Whether glamour's Markdown rendering matches what agents write for Telegram, mainly tables
  and long code blocks.
- Whether Alt+digit reaches the app in every terminal the operator uses. Some terminals eat
  Alt. If yours does, fall back to Ctrl+digit or a `:tap 1` command.
