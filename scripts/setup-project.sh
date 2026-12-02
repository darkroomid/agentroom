#!/bin/sh
# Prepares one project for agentroom + Noodle: a git repo with the backlog (pending items in
# the ignored .agentroom/backlog/, built ones in docs/todos.md), feature docs folder, spec stub,
# ignore rules and a .noodle.toml wired to the workspace's shared skills and adapters. Safe to
# rerun: it only adds what's missing, and warns about anything it won't touch. The one rewrite
# is a move: open items left in docs/todos.md, and their docs, go to the pending backlog, and
# their removal from docs/ is committed on its own. Run scripts/setup-workspace.sh first.
#
#   scripts/setup-project.sh <name|path> [--model <model>]
#
# <name> is a folder directly under workspace_root of AGENTROOM_CONFIG, else ./config.yaml,
# else this repo's config.yaml (agentroom itself reads ./config.yaml). A path works too, but its
# parent folder is the workspace, as agentroom only sees direct subfolders.
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd)
cfg=${AGENTROOM_CONFIG:-}
if [ -z "$cfg" ]; then # ./config.yaml, as agentroom reads it, else this repo's
	cfg=$repo/config.yaml
	[ -f config.yaml ] && cfg=$(pwd)/config.yaml
fi
cfg_ws=$(sed -n 's/^workspace_root:[[:space:]]*\([^[:space:]#]*\).*/\1/p' "$cfg" 2>/dev/null || true)
case "$cfg_ws" in "~/"*) cfg_ws="$HOME/${cfg_ws#~/}" ;; esac
model=claude-opus-5-5
target=
while [ $# -gt 0 ]; do
	case "$1" in
	--model)
		[ $# -ge 2 ] || { echo "--model needs a value, e.g. --model claude-opus-5-5" >&2; exit 2; }
		model=$2; shift 2 ;;
	-*) echo "unknown option $1" >&2; exit 2 ;;
	*) target=$1; shift ;;
	esac
done
[ -n "$target" ] || { echo "usage: $0 <name|path> [--model <model>]" >&2; exit 2; }
echo "$model" | grep -Eq '^[A-Za-z0-9._:/@-]+$' || { echo "invalid --model '$model'" >&2; exit 2; }

case "$target" in
*/*) dir=$target ;;
*)
	[ -n "$cfg_ws" ] || { echo "no workspace_root in $cfg; pass a path instead" >&2; exit 2; }
	dir=$cfg_ws/$target ;;
esac
name=$(basename "$dir")
echo "$name" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$' ||
	{ echo "invalid project name '$name' (letters, digits, . _ -; agentroom rejects others)" >&2; exit 2; }
# Check the workspace before creating anything, so a mistyped path leaves no stray folder.
ws=$(cd "$(dirname "$dir")" 2>/dev/null && pwd) ||
	{ echo "workspace folder $(dirname "$dir") doesn't exist; run scripts/setup-workspace.sh first" >&2; exit 1; }
[ -d "$ws/.shared-skills" ] && [ -d "$ws/.shared-adapters" ] ||
	{ echo "$ws has no .shared-skills/.shared-adapters; run scripts/setup-workspace.sh $ws first" >&2; exit 1; }
[ -f "$ws/.shared-adapters/backlog-lib" ] ||
	{ echo "$ws/.shared-adapters is out of date; rerun scripts/setup-workspace.sh $ws first" >&2; exit 1; }
. "$ws/.shared-adapters/backlog-lib"
case "$ws" in *[[:space:]]*)
	echo "workspace path '$ws' contains whitespace: Noodle runs adapter paths through sh -c, which would split it" >&2
	exit 1 ;;
esac
mkdir -p "$dir"
dir=$ws/$name
cd "$dir"
echo "project: $dir"

warn() { echo "  ! $*" >&2; }
# agentroom only sees direct subfolders of its workspace_root.
if [ -n "$cfg_ws" ] && [ "$(cd "$cfg_ws" 2>/dev/null && pwd -P)" != "$(cd "$ws" && pwd -P)" ]; then
	warn "$ws isn't workspace_root in $cfg ($cfg_ws): agentroom won't list this project"
fi
[ -e "$ws/.shared-pstack" ] ||
	warn "no $ws/.shared-pstack: Noodle's agents won't have pstack. Install the pstack plugin, then rerun scripts/setup-workspace.sh"

# create FILE: write stdin to FILE unless it exists.
create() {
	if [ -e "$1" ]; then echo "  = $1"; cat >/dev/null; return; fi
	mkdir -p "$(dirname "$1")"
	cat >"$1"
	echo "  + $1"
}

if [ -e .git ]; then echo "  = git repo"; else git init -q && echo "  + git init"; fi # .git is a file in worktrees
mkdir -p docs/features

create docs/todos.md <<'MD'
# Todos

## Features

## Bugs
MD

create docs/spec.md <<MD
# $name spec

The single source of truth agents read first.

## Stack

## Commands
- Build:
- Lint:
- Test:

## Rules

## Definition of done
MD

touch .gitignore
# ".worktrees" without a slash matches before the folder exists. Noodle's worktree create checks
# exactly that, and appends a line to .gitignore when it fails.
for line in .agentroom/ .noodle/ .worktrees; do
	if grep -qxF "$line" .gitignore; then echo "  = .gitignore has $line"; else
		[ -s .gitignore ] && [ "$(tail -c1 .gitignore)" != "" ] && echo >>.gitignore
		echo "$line" >>.gitignore && echo "  + .gitignore: $line"
	fi
done

# The pending backlog numbers new items after every item docs/todos.md has seen.
next_id=$("${AWK:-awk}" '
	/^[ \t]*```/ { fence = !fence; next }
	fence { next }
	/^<!-- next-id: [0-9]+ -->/ && $3 + 0 > n { n = $3 + 0 }
	/^[0-9]+\. \[[ xX]\] / && $0 + 1 > n { n = $0 + 1 }
	END { print (n > 0 ? n : 1) }' "$BACKLOG_BUILT")
mkdir -p .agentroom/backlog/features
create "$BACKLOG_PENDING" <<MD
# Todos

<!-- next-id: $next_id -->

## Features

## Bugs
MD

# Open items left in docs/todos.md move, with their docs, to the pending backlog. Only their
# removal from docs/ is committed, so the main checkout stays clean for Noodle's merges.
open=$("${AWK:-awk}" '
	{ sub(/\r$/, "") }
	/^[ \t]*```/ { fence = !fence; next }
	fence { next }
	/^## / { section = substr($0, 4); sub(/[ \t]+$/, "", section); next }
	/^[0-9]+\. \[ \] / { print section "\t" $0 }' "$BACKLOG_BUILT")
if [ -n "$open" ]; then
	cp "$BACKLOG_BUILT" "$BACKLOG_BUILT.bak-$$"
	moved=0 moved_docs= commit=
	git ls-files --error-unmatch -- "$BACKLOG_BUILT" >/dev/null 2>&1 && commit=$BACKLOG_BUILT
	while IFS= read -r entry; do
		section=${entry%%"$TAB"*} line=${entry#*"$TAB"}
		backlog_put "$BACKLOG_PENDING" "$section" "$line"
		backlog_remove "$BACKLOG_BUILT" "${line%%.*}"
		doc=$(backlog_doc "$line")
		if [ -n "$doc" ] && [ -f "docs/$doc" ]; then
			mkdir -p "$(dirname ".agentroom/backlog/$doc")"
			mv "docs/$doc" ".agentroom/backlog/$doc"
			moved_docs="$moved_docs $doc"
			if git ls-files --error-unmatch -- "docs/$doc" >/dev/null 2>&1; then commit="$commit docs/$doc"; fi
		fi
		moved=$((moved + 1))
	done <<EOF
$open
EOF
	# next-id lives in the pending backlog only.
	"${AWK:-awk}" 'skip && /^[ \t]*$/ { skip = 0; next } { skip = 0 }
		/^<!-- next-id: [0-9]+ -->/ { skip = 1; next } { print }' "$BACKLOG_BUILT" >"$BACKLOG_BUILT.tmp-$$" &&
		mv "$BACKLOG_BUILT.tmp-$$" "$BACKLOG_BUILT"
	# $commit and $moved_docs are unquoted on purpose: paths without spaces (backlog_doc).
	if [ -n "$commit" ] && ! git commit -q --only -m "chore(todos): move open items to .agentroom/backlog" -- $commit; then
		mv "$BACKLOG_BUILT.bak-$$" "$BACKLOG_BUILT"
		for doc in $moved_docs; do mv ".agentroom/backlog/$doc" "docs/$doc"; done
		echo "git commit failed, so docs/ is back as it was; fix it and rerun" >&2
		exit 1
	fi
	rm -f "$BACKLOG_BUILT.bak-$$"
	echo "  + moved $moved open item(s) from $BACKLOG_BUILT to $BACKLOG_PENDING${commit:+ (committed)}"
fi

adapters_block="[adapters.backlog]
skill = \"backlog\"

[adapters.backlog.scripts]     # Noodle runs these from the project root
sync = \"$ws/.shared-adapters/backlog-sync\"
done = \"$ws/.shared-adapters/backlog-done\"
add = \"$ws/.shared-adapters/backlog-add\"     # required by Noodle, never called
edit = \"$ws/.shared-adapters/backlog-edit\"   # required by Noodle, never called"

if [ ! -e .noodle.toml ]; then
	create .noodle.toml <<TOML
mode = "supervised"            # auto | supervised | manual

[routing.defaults]
provider = "claude"
model = "$model"

[skills]
# First match wins: project skills override the workspace's shared ones.
paths = [
  ".agents/skills",
  "$ws/.shared-skills",
  "$ws/.shared-pstack",
]

[concurrency]
max_concurrency = 2            # the scheduler keeps one slot for itself; 2 = one feature at a time

[runtime]
default = "process"

[server]
enabled = false                # Approve/Reject work from Telegram; no web UI needed

$adapters_block
TOML
else
	echo "  = .noodle.toml (kept as is)"
	if grep -q '^\[adapters\.backlog' .noodle.toml; then
		grep -qF "$ws/.shared-adapters/backlog-sync" .noodle.toml ||
			warn ".noodle.toml has its own [adapters.backlog]; point it at $ws/.shared-adapters to use agentroom's backlog"
	else
		printf '\n%s\n' "$adapters_block" >>.noodle.toml && echo "  + .noodle.toml: [adapters.backlog] → agentroom's backlog"
	fi
	grep -qF "$ws/.shared-skills" .noodle.toml ||
		warn ".noodle.toml [skills] paths lacks \"$ws/.shared-skills\" (and \"$ws/.shared-pstack\"); add them after \".agents/skills\""
fi

[ -e .agents/skills/schedule/SKILL.md ] &&
	warn ".agents/skills/schedule overrides the shared schedule skill (order ID = item number). Remove it: rm -r .agents/skills/schedule"
[ -e todos.md ] && warn "todos.md at the root is unused; the backlog is $BACKLOG_PENDING (pending) and $BACKLOG_BUILT (built)"
[ -d adapters ] && warn "adapters/ at the root is unused; .noodle.toml points at $ws/.shared-adapters"
[ -e .agents/skills/execute/SKILL.md ] &&
	echo "  i .agents/skills/execute overrides the shared execute skill (fine if it's tailored to this project)"

# Check the result with the real tools.
n=$("$ws/.shared-adapters/backlog-sync" | wc -l | tr -d ' ')
echo "  ✓ backlog-sync reads $n item(s) from $BACKLOG_PENDING and $BACKLOG_BUILT"
if command -v noodle >/dev/null 2>&1; then
	if skills=$(noodle skills list 2>&1); then
		for s in schedule execute qa; do
			from=$(printf '%s\n' "$skills" | awk -F'\t' -v s="$s" '$1 == s { print $2 }')
			case "$from" in
			"") warn "Noodle finds no $s skill" ;;
			"$ws/.shared-skills") echo "  ✓ Noodle uses the shared $s skill" ;;
			*) echo "  i Noodle uses $s from $from" ;;
			esac
		done
	else
		warn "noodle rejects this config:"; printf '%s\n' "$skills" | sed 's/^/      /' >&2
	fi
fi
echo "next: in Telegram, /use $name then /noodle start"
