#!/bin/sh
# Sets up an agentroom workspace: the shared skills, agent role prompts and Noodle backlog
# adapters every project uses, and a stable link to pstack's skills. Safe to rerun: it brings
# every file to this repo's version and reports what changed. Rerun after updating agentroom
# or pstack.
#
# With no config.yaml yet, it also writes one from config.example.yaml with your workspace
# filled in. chat_id is left at 0 and allowed_users empty, so agentroom refuses to start until
# you fill them in. An existing config.yaml is never touched.
#
#   scripts/setup-workspace.sh [workspace]    default: workspace_root in config.yaml
#   AGENTROOM_CONFIG=<file>                    config path (default: ./config.yaml if present, else this repo's)
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd)
cfg=${AGENTROOM_CONFIG:-}
if [ -z "$cfg" ]; then # ./config.yaml, as agentroom reads it, else this repo's
	cfg=$repo/config.yaml
	[ -f config.yaml ] && cfg=$(pwd)/config.yaml
fi

ws=${1:-}
if [ -z "$ws" ] && [ -f "$cfg" ]; then
	ws=$(sed -n 's/^workspace_root:[[:space:]]*\([^[:space:]#]*\).*/\1/p' "$cfg")
	case "$ws" in "~/"*) ws="$HOME/${ws#~/}" ;; esac
fi
[ -n "$ws" ] || { echo "usage: $0 <workspace>   (no workspace_root in $cfg yet; pass the workspace folder)" >&2; exit 2; }
mkdir -p "$ws"
ws=$(cd "$ws" && pwd)
echo "workspace: $ws"

if [ -e "$cfg" ]; then
	echo "  = $cfg (kept as is)"
else
	awk -v ws="$ws" -v state="$HOME/.agentroom/state.json" '
		/^chat_id:/         { print "chat_id: 0                     # REQUIRED for Telegram: your group ID (GUIDE 3); agentroom won\047t start with 0"; next }
		/^allowed_users:/   { print "allowed_users: []              # REQUIRED for Telegram: your numeric Telegram user ID(s), e.g. [111111111]"; next }
		/^workspace_root:/  { print "workspace_root: " ws "   # every direct subfolder is a project"; next }
		/^default_project:/ { print "# default_project: <name>      # active project on first start (optional)"; next }
		/^state_file:/      { print "state_file: " state; next }
		/prompt_file: prompts\// { sub(/prompts\//, ws "/.shared-prompts/") }
		{ gsub(/\/home\/you\/workspace/, ws) }
		{ print }
	' "$repo/config.example.yaml" >"$cfg.tmp.$$" && mv "$cfg.tmp.$$" "$cfg"
	echo "  + $cfg (from config.example.yaml)"
	echo "    fill in: chat_id, allowed_users, and each agent's username (GUIDE 2-3, 8.3);"
	echo "    put the bot tokens in the environment (TG_PRODUCT_TOKEN, …), not in this file."
	echo "    Or, for the terminal UI, uncomment frontend: tui and skip those (GUIDE 10.4)"
fi

# sync SRC DST: copy SRC to DST unless identical; report which.
sync() {
	if [ -f "$2" ] && cmp -s "$1" "$2"; then
		echo "  = $2"
	else
		state=added; [ -f "$2" ] && state=updated
		mkdir -p "$(dirname "$2")"
		cp "$1" "$2.tmp.$$" && chmod "$( [ -x "$1" ] && echo 755 || echo 644)" "$2.tmp.$$" && mv "$2.tmp.$$" "$2"
		echo "  + $2 ($state)"
	fi
}

for s in telegram-post schedule execute qa tech-spec; do
	sync "$repo/skills/$s/SKILL.md" "$ws/.shared-skills/$s/SKILL.md"
done
for p in "$repo"/prompts/*.md; do
	sync "$p" "$ws/.shared-prompts/$(basename "$p")"
done
for a in "$repo"/adapters/backlog-* "$repo"/adapters/jira-*; do
	sync "$a" "$ws/.shared-adapters/$(basename "$a")"
done
rm -f "$ws/.shared-adapters/backlog-lib" # the old shell adapters' library

# The adapters run agentroom backlog …: link the agentroom built in this repo (go build -o
# agentroom .) beside them, so Noodle's loops find it without it being on PATH.
if [ -x "$repo/agentroom" ]; then
	if [ "$(readlink "$ws/.shared-adapters/agentroom" 2>/dev/null)" = "$repo/agentroom" ]; then
		echo "  = $ws/.shared-adapters/agentroom -> $repo/agentroom"
	else
		ln -sfn "$repo/agentroom" "$ws/.shared-adapters/agentroom"
		echo "  + $ws/.shared-adapters/agentroom -> $repo/agentroom"
	fi
elif ! command -v agentroom >/dev/null 2>&1; then
	echo "  ! no agentroom binary: build it (go build -o agentroom .) and rerun, or put agentroom on PATH" >&2
fi

# The workspace backlog: every project's items, plans, TRDs and TSDs (agentroom backlog).
mkdir -p "$ws/.backlog/items" "$ws/.backlog/specs"
if [ -e "$ws/.git" ]; then
	echo "  = $ws is a git repo (the backlog's history)"
else
	git -C "$ws" init -q && echo "  + git init $ws (the backlog's history)"
fi
# Only the backlog is the workspace repo's: projects are repos of their own.
if [ ! -e "$ws/.gitignore" ]; then
	printf '%s\n' '# The workspace repo holds the backlog only; projects are repos of their own.' '/*' '!/.backlog/' '!/.gitignore' \
		'/.backlog/.lock' '/.backlog/announced' '/.backlog/specs-requested' >"$ws/.gitignore"
	echo "  + $ws/.gitignore"
else
	echo "  = $ws/.gitignore (kept as is)"
fi

# pstack skills live under a versioned folder (…/pstack/0.15.43/skills) that moves on every
# plugin update, so projects point at a stable link instead. Newest installed version wins.
pstack=${PSTACK_SKILLS:-}
if [ -z "$pstack" ]; then
	pstack=$(for d in "${CLAUDE_CONFIG_DIR:-$HOME/.claude}" "$HOME"/.claude*; do
		ls -d "$d"/plugins/cache/*/pstack/*/skills 2>/dev/null || true
	done | awk -F/ '{print $(NF-1) "\t" $0}' | sort -t "$(printf '\t')" -k1,1V | tail -n1 | cut -f2)
fi
if [ -n "$pstack" ] && [ -d "$pstack" ]; then
	if [ "$(readlink "$ws/.shared-pstack" 2>/dev/null)" = "$pstack" ]; then
		echo "  = $ws/.shared-pstack -> $pstack"
	else
		ln -sfn "$pstack" "$ws/.shared-pstack"
		echo "  + $ws/.shared-pstack -> $pstack"
	fi
else
	echo "  ! pstack skills not found; install the pstack plugin or set PSTACK_SKILLS=<dir>" >&2
fi

for c in git claude noodle; do
	command -v "$c" >/dev/null 2>&1 || echo "  ! $c is not on PATH" >&2
done
echo "next: scripts/setup-project.sh <name> for each project"
