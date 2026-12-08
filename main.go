// agentroom: one Go process that runs several Telegram bots (product, engineer, qa)
// in a single group chat and connects each one to Claude Code (headless) running in
// your repo. Noodle and pstack do the actual work; agentroom is the voice and the ears.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "backlog" {
		os.Exit(backlogCLI(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "mermaid" { // the screen's diagrams, drawn apart from it
		os.Exit(mermaidCLI(os.Args[2:], os.Stdin, os.Stdout))
	}
	cfgPath := "config.yaml"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	state := LoadState(cfg.StateFile)
	var ui Frontend
	if cfg.Frontend == "tui" {
		// The screen is the terminal's, so the log goes to a file next to the state.
		path := filepath.Join(filepath.Dir(cfg.StateFile), "agentroom.log")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			log.Fatalf("log: %v", err)
		}
		defer f.Close()
		log.SetOutput(f)
		ui = newTUI(cfg, state, stop)
	} else if ui, err = newTelegram(cfg, state); err != nil {
		log.Fatalf("telegram: %v", err)
	}
	NewRoom(cfg, state, ui).Listen(ctx) // blocks: runs the front end and posts the outbox
}
