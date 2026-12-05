// agentroom: one Go process that runs several Telegram bots (product, engineer, qa)
// in a single group chat and connects each one to Claude Code (headless) running in
// your repo. Noodle and pstack do the actual work; agentroom is the voice and the ears.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "backlog" {
		os.Exit(backlogCLI(os.Args[2:], os.Stdout, os.Stderr))
	}
	cfgPath := "config.yaml"
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	state := LoadState(cfg.StateFile)
	if cfg.Frontend == "tui" {
		log.Fatal("frontend: tui isn't built yet; use telegram")
	}
	ui, err := newTelegram(cfg, state)
	if err != nil {
		log.Fatalf("telegram: %v", err)
	}
	NewRoom(cfg, state, ui).Listen(ctx) // blocks: runs the front end and posts the outbox
}
