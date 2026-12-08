package main

// tuiCore is what the screen asks of the room in the terminal: what to draw, and what the
// person did there. The room's own front end, a tui, is one. A screen attached to agentroom in
// the background reaches that tui through a tuiClient.
type tuiCore interface {
	snapshot() tuiSnapshot
	changed() <-chan struct{} // something changed; the screen redraws
	sayTo(pane, text string, to int)
	tap(id int, data string)
	answer(text string) // in the status line
	hush()              // clears the status line
	show(pane string)   // opens pane
	look(pane string, n int)
	closePanel()
	remove(id int) // deletes message id, from the room and its transcript
	menu()
	notice(text string)
	leave() // the screen closes
}

func (t *tui) changed() <-chan struct{} { return t.dirty }
func (t *tui) menu()                    { t.Menu(t.ctx, 0) }
func (t *tui) notice(text string)       { t.Notice(t.ctx, Post{Text: text}) }

// leave stops agentroom: a screen that runs the room itself takes it along when it closes.
func (t *tui) leave() { t.stop() }
