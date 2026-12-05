package main

import (
	"strings"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// body draws a message's text w wide: Markdown through glamour, or plain text wrapped.
func (m *tuiModel) body(msg tuiMsg, w int) []string {
	if !msg.md {
		return plainLines(msg.text, w)
	}
	return m.prose(msg.text, w)
}

// plainLines wraps s w wide.
func plainLines(s string, w int) []string {
	lines := strings.Split(lipgloss.NewStyle().Width(w).Render(s), "\n")
	for i, l := range lines {
		lines[i] = trimEnd(l)
	}
	return lines
}

// prose draws Markdown w wide through glamour. A word wider than w breaks where it passes it.
func (m *tuiModel) prose(md string, w int) []string {
	if m.renderer == nil {
		style, none := styles.DarkStyleConfig, uint(0)
		style.Document.Margin = &none // the bubble has its own
		// glamour lets a line end one past its width when the last word ends in "," or ".".
		m.renderer, _ = glamour.NewTermRenderer(glamour.WithStyles(style), glamour.WithWordWrap(w-1))
	}
	if m.renderer == nil {
		return plainLines(md, w)
	}
	out, err := m.renderer.Render(md)
	if err != nil {
		return plainLines(md, w)
	}
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		lines = append(lines, strings.Split(ansi.Hardwrap(trimEnd(l), w, true), "\n")...)
	}
	return trimBlank(lines)
}

// trimEnd drops the spaces glamour pads a line with, so a bubble fits its text.
func trimEnd(line string) string {
	return ansi.Truncate(line, lipgloss.Width(strings.TrimRight(ansi.Strip(line), " ")), "")
}

// trimBlank drops the blank lines around lines.
func trimBlank(lines []string) []string {
	blank := func(l string) bool { return strings.TrimSpace(ansi.Strip(l)) == "" }
	for len(lines) > 0 && blank(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	return lines
}
