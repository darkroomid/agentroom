# Plan: find a room, and find text in the open room

## What changes

You can find a room from the room list, and you can find text in the room you have open.

`f` on the room list filters that list as you type. Enter opens the marked room. Esc clears the filter.

`f` in a room asks for text. Enter lists the matches in the panel. Enter on a match scrolls that message into view.

`/` stays what it is. In a room it opens the composer with a slash, so you can type a command. On the room list it still says to press Enter first.

Telegram is unchanged. Search does not cross rooms. It does not use a regular expression. It does not highlight the matched span inside a message. A message older than the newest 500 in that room is not a hit, because the room draws only that many (`paneKeep` in `tui.go`) and a hit has to be a line the room can scroll to.

## Landing order and dependencies

```
search-rooms ──► search-messages
```

`search-messages` waits for `search-rooms`. Both edit `tui.go` and the keys text. Neither branches from trunk beside the other.

| PR | Touches | Review-gated |
| --- | --- | --- |
| search-rooms | `tui.go`, `tui_test.go`, `GUIDE.md` | yes, it adds a key |
| search-messages | `tui.go`, `tui_test.go`, `GUIDE.md` | yes, it adds a key |

## The data shape

Settle this before either PR writes the key.

A room filter is the query and the room Enter will open. An empty query means the list is the full list and there is no mark.

```go
type roomFilter struct {
	query, mark string
}
```

`rows` keeps dropping rooms whose shown name does not contain the query. The match is a case-insensitive substring of `tuiRow.name`, which is the project, the agent, or the group. It is not the room key, so you type `product` and not `dm:product`.

The open room stays put while you type. The chat pane does not follow the mark. Enter is what opens the marked room.

A text search is one hit per message, newest first. The label is the author and a short slice around the match. `id` is the message the room already has, and Enter scrolls to the span `content` records for that id.

```go
type textHit struct {
	id    int
	label string
}
```

Deleted messages are already gone from the screen snapshot. Search that snapshot for the open room, and only the newest `paneKeep` of them.

## search-rooms

- [x] Depends on nothing.
- [x] Edits `tui.go`, `tui_test.go`, and `GUIDE.md`.
- [x] Builds one change. `f` on the room list starts a local prompt, not a room command. Each key updates `roomFilter`. `rows` hides names that do not contain the query and leaves the three sections in place. A section with no match shows no room rows. Up and down move `mark` through the visible rooms. Enter opens `mark` and clears the filter. Esc clears the filter and returns to the room list keys. An empty query clears the filter. The keys panel and `GUIDE.md` name `f` as find a room.
- [x] You see the list shrink to the rooms whose names contain what you typed. The open room's conversation stays where it was until you press Enter.

### Verification

- [x] Unit. A query of `pro` keeps a room named `proj` and drops `other`. An empty query keeps every room. The match ignores case. The mark stays on a visible room, and moves to the first visible room when the open room's name does not match.
- [x] Live. In the TUI harness, from the room list, press `f`, type `pro`, and see `proj` on screen and not `other`. Press Enter and see the `proj` room open. Press `f`, type `zzz`, and see the status line say that no room matches. Press Esc and see the full list again.
- [x] Perf. Measure one `rows` call on the harness with an empty filter. That is the baseline. Fail if the same call with a filter takes more than 10 times the baseline. The filter is one substring check per room. A larger number means it did other work.
- [ ] Operator review before merge. This PR changes a key.

## search-messages

- [x] Depends on `search-rooms`.
- [x] Edits `tui.go`, `tui_test.go`, and `GUIDE.md`.
- [x] Builds one change. `f` in a room starts a local prompt. Enter searches the newest `paneKeep` messages of the open room. One hit per message, newest first, case-insensitive substring of the message text. No hit answers on the status line and opens no panel. Hits open a panel list. Enter on a hit closes the panel and sets the room viewport so that message's first drawn line is in view. Esc closes the panel and leaves the viewport where it was. The keys panel and `GUIDE.md` name `f` as find in this room.
- [x] You see a panel of matching lines, and Enter puts the chosen message on screen.

### Verification

- [x] Unit. A query matches the older message and not the newer one when only the older text contains it. Two matches in one message are one hit. A message outside the newest `paneKeep` is not a hit. The match ignores case.
- [x] Live. In the TUI harness, open a room with an older message that contains a word the newest message does not. Press `f`, type that word, and see that older line in the panel and not the newest message. Press Enter and see that older message on screen. Type a word in no message and see the status line say that no message matches, with no panel.
- [x] Perf. Measure one `content` build of a room that holds `paneKeep` messages. That is the baseline. Fail if one search of that room takes more than 10 times the baseline. The search is one pass over those messages.
- [ ] Operator review before merge. This PR changes a key.

## What stays unproven

No throwaway prototype was built. The room list already calls `rows` on every frame (`View` in `tui.go`), and `f` is not a case in `navKey` or `roomKey`. That is why the filter can ride the frame and why `f` is the key. The operator has not tried the key.
