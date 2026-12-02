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

	room, err := NewRoom(ctx, cfg)
	if err != nil {
		log.Fatalf("room: %v", err)
	}

	room.RegisterCommands(ctx) // the group's "/" menu
	room.runs.Add(1)           // the watcher starts handoffs, so Listen waits for it too
	go func() {
		defer room.runs.Done()
		room.WatchOutbox(ctx) // messages written by Noodle agents -> Telegram
	}()
	log.Printf("agentroom running for chat %d", cfg.ChatID)
	room.Listen(ctx) // blocks: long-polls the listener bot
}
