// agentroom: one Go process that runs several Telegram bots (product, engineer, qa)
// in a single group chat and connects each one to Claude Code (headless) running in
// your repo. Noodle and pstack do the actual work; agentroom is the voice and the ears.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

const usage = `agentroom runs the team chat: product, engineer and qa agents in Telegram or the
terminal, wired to Claude Code, with Noodle building the work.

Usage:
  agentroom [config]            run the room (default config: config.yaml); with the terminal
                                front end, attach to the one in the background, starting it
  agentroom serve [config]      run the room in the foreground, as a service does
  agentroom stop [config]       stop the terminal front end's background room
  agentroom restart [config]    restart it
  agentroom backlog <command>   the workspace backlog: new, sync, done, bundle, pull, migrate
  agentroom memory <command>    an agent's memory: add, forget, replace
  agentroom --version           print the version
  agentroom --help              print this help

See GUIDE.md for setup and every chat command.
`

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("agentroom", versionString())
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "--help" || os.Args[1] == "-h" || os.Args[1] == "help") {
		fmt.Print(usage)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "backlog" {
		os.Exit(backlogCLI(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "memory" {
		os.Exit(memoryCLI(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "mermaid" { // the screen's diagrams, drawn apart from it
		os.Exit(mermaidCLI(os.Args[2:], os.Stdin, os.Stdout))
	}
	// agentroom [config]: the room, which with the terminal front end attaches to agentroom in
	// the background, started if none runs. serve runs it in the foreground, as a service does;
	// stop and restart act on the one in the background.
	args, verb := os.Args[1:], ""
	if len(args) > 0 && (args[0] == "serve" || args[0] == "stop" || args[0] == "restart") {
		verb, args = args[0], args[1:]
	}
	cfgPath := "config.yaml"
	if len(args) > 0 {
		cfgPath = args[0]
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if cfg.Frontend == "tui" && verb != "serve" {
		if err := tuiVerb(verb, cfgPath, cfg); err != nil {
			fmt.Fprintln(os.Stderr, "agentroom:", err)
			os.Exit(1)
		}
		return
	}
	if verb == "stop" || verb == "restart" {
		log.Fatalf("%s is for the terminal front end; stop a Telegram agentroom as you started it", verb)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	state := LoadState(cfg.StateFile)
	var ui Frontend
	if cfg.Frontend == "tui" {
		// No terminal: the log goes to a file next to the state.
		path := filepath.Join(filepath.Dir(cfg.StateFile), "agentroom.log")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			log.Fatalf("log: %v", err)
		}
		defer f.Close()
		log.SetOutput(f)
		ln, lock, err := listenTUI(cfg)
		if err != nil {
			log.SetOutput(os.Stderr)
			log.Fatalf("agentroom serve: %v", err)
		}
		defer lock.Close() // held until agentroom exits: stop and restart wait for it
		ui = newTUI(cfg, state, stop, ln)
	} else if ui, err = newTelegram(cfg, state); err != nil {
		log.Fatalf("telegram: %v", err)
	}
	NewRoom(cfg, state, ui).Listen(ctx) // blocks: runs the front end and posts the outbox
}

// tuiVerb attaches a screen to agentroom in the background, or stops or restarts it.
func tuiVerb(verb, cfgPath string, cfg *Config) error {
	switch verb {
	case "stop":
		return stopTUI(cfg)
	case "restart":
		if err := stopTUI(cfg); err != nil {
			fmt.Fprintln(os.Stderr, "agentroom:", err) // none ran: restart starts one all the same
		}
		if err := startTUI(cfgPath, cfg); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "agentroom runs in the background. agentroom attaches a screen.")
		return nil
	}
	return attachTUI(cfgPath, cfg)
}
