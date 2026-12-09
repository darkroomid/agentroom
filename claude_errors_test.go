package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Each failure, as Claude Code reports it (its JSON result on stdout, exit 1), reaches the
// group as a message that says what happened and what to do.
func TestAFailedTurnSaysWhyInTheGroup(t *testing.T) {
	cases := []struct{ name, failure, want string }{
		{"usage limit", `{"type":"result","is_error":true,"result":"You've hit your 5-hour limit · resets 2:40pm (Asia/Jakarta)","terminal_reason":"api_error"}`,
			"⚠️ [proj] I couldn't answer. Claude's 5-hour usage limit is reached. It resets 2:40pm (Asia/Jakarta). " +
				"Your messages are kept: mention me again after that and I'll pick them up."},
		{"older usage limit", `{"is_error":true,"result":"Claude AI usage limit reached|1764835200"}`,
			"⚠️ [proj] I couldn't answer. Claude's usage limit is reached. It resets Thu 08:00 UTC."},
		{"unknown model", `{"is_error":true,"api_error_status":404,"result":"There's an issue with the selected model (claude-x). It may not exist or you may not have access to it."}`,
			"⚠️ [proj] I couldn't answer. Claude failed (HTTP 404): There's an issue with the selected model (claude-x)."},
		{"logged out", `{"is_error":true,"api_error_status":401,"result":"Invalid API key · Please run /login"}`,
			"⚠️ [proj] I couldn't answer. Claude can't log in (HTTP 401): Invalid API key · Please run /login\nLog this project's account in again: CLAUDE_CONFIG_DIR="},
		{"overloaded", `{"is_error":true,"api_error_status":529,"result":"API Error: 529 Overloaded"}`,
			"⚠️ [proj] I couldn't answer. Anthropic's API is having trouble (HTTP 529): API Error: 529 Overloaded\nThat usually passes"},
		{"cli error on stderr", ``, "⚠️ [proj] I couldn't answer. Claude failed: api_error_from_stderr"},
	}
	local := time.Local
	time.Local = time.UTC // the reset time is shown in the service's zone
	t.Cleanup(func() { time.Local = local })
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.setMode("result")
			os.WriteFile(filepath.Join(h.bin, "failure.json"), []byte(c.failure), 0o644)
			if c.failure == "" { // no JSON: the CLI itself failed, saying so on stderr
				h.setMode("fail")
				os.WriteFile(filepath.Join(h.bin, "claude"), []byte(strings.Replace(fakeClaude, `echo "boom" >&2`,
					`printf '[claude-code:x] {}\nError: api_error_from_stderr\n' >&2`, 1)), 0o755)
			}
			h.room.state.Append(h.project, "@me", "add presigned PUT")
			h.room.runAgent(context.Background(), "product", Chat{Name: h.project}, 0, caller{})
			msgs := h.tg.messages()
			if len(msgs) != 1 || !strings.HasPrefix(msgs[0], c.want) {
				t.Errorf("posted %q\nwant it to start %q", msgs, c.want)
			}
			if p, _ := h.room.state.Pending("product", h.project); !strings.Contains(p, "add presigned PUT") {
				t.Error("the failed turn's messages aren't pending any more")
			}
		})
	}
}

func TestClaudeThatCantStartSaysSo(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.ClaudeBin = filepath.Join(h.bin, "no-such-claude")
	_, err := askClaude(context.Background(), h.room.cfg, Turn{Agent: h.room.cfg.Agents["product"], Project: h.project, Prompt: "hi"})
	if err == nil || !strings.HasPrefix(err.Error(), "Claude Code couldn't start: ") || !strings.Contains(err.Error(), "Set claude_bin") {
		t.Errorf("got %v", err)
	}
}
