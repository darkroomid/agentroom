#!/bin/sh
# Prepares one project for agentroom + Noodle: a git repo, ignore rules, and a .noodle.toml
# wired to the workspace's shared skills and backlog adapters. That is all a project holds:
# its backlog, plans, TRDs, TSDs and spec live in the workspace backlog (<workspace>/.backlog/).
# Safe to rerun: it only adds what's missing, and warns about anything it won't touch. Run
# scripts/setup-workspace.sh first.
#
#   scripts/setup-project.sh <name|path> [--model <model>] [--backlog markdown|jira]
#
# --backlog picks where the project's Noodle loop takes its work: markdown (the default), the
# workspace backlog's items, or jira, straight from the Jira source in .backlog/sources.yaml
# (GUIDE 6.7). Given for a set-up project, it switches its .noodle.toml over.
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
backlog=
target=
while [ $# -gt 0 ]; do
	case "$1" in
	--model)
		[ $# -ge 2 ] || { echo "--model needs a value, e.g. --model claude-opus-5-5" >&2; exit 2; }
		model=$2; shift 2 ;;
	--backlog)
		case "${2:-}" in markdown | jira) backlog=$2 ;; *) echo "--backlog needs markdown or jira" >&2; exit 2 ;; esac
		shift 2 ;;
	-*) echo "unknown option $1" >&2; exit 2 ;;
	*) target=$1; shift ;;
	esac
done
[ -n "$target" ] || { echo "usage: $0 <name|path> [--model <model>] [--backlog markdown|jira]" >&2; exit 2; }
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
[ -d "$ws/.backlog" ] && ! [ -e "$ws/.shared-adapters/backlog-lib" ] ||
	{ echo "$ws/.shared-adapters is out of date; rerun scripts/setup-workspace.sh $ws first" >&2; exit 1; }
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

touch .gitignore
# ".worktrees" without a slash matches before the folder exists. Noodle's worktree create checks
# exactly that, and appends a line to .gitignore when it fails.
for line in .agentroom/ .noodle/ .worktrees; do
	if grep -qxF "$line" .gitignore; then echo "  = .gitignore has $line"; else
		[ -s .gitignore ] && [ "$(tail -c1 .gitignore)" != "" ] && echo >>.gitignore
		echo "$line" >>.gitignore && echo "  + .gitignore: $line"
	fi
done

# The adapter pair: backlog-* reads the workspace backlog, jira-* Jira. A set-up project keeps
# its pair unless --backlog says otherwise.
if [ -z "$backlog" ]; then
	backlog=markdown
	[ -e .noodle.toml ] && grep -qF "$ws/.shared-adapters/jira-sync" .noodle.toml && backlog=jira
fi
pair=backlog
[ "$backlog" = jira ] && pair=jira
adapters_block="[adapters.backlog]
skill = \"backlog\"

[adapters.backlog.scripts]     # Noodle runs these from the project root
sync = \"$ws/.shared-adapters/$pair-sync\"
done = \"$ws/.shared-adapters/$pair-done\"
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

[review]
keep_branches = true           # Approve merges nothing: the work stays on the order's branch

$adapters_block
TOML
else
	echo "  = .noodle.toml (kept as is)"
	if grep -q '^\[adapters\.backlog' .noodle.toml; then
		other=jira
		[ "$pair" = jira ] && other=backlog
		if grep -qF "$ws/.shared-adapters/$pair-sync" .noodle.toml; then
			echo "  = .noodle.toml takes its work from $backlog"
		elif grep -qF "$ws/.shared-adapters/$other-sync" .noodle.toml; then
			sed "s|$ws/.shared-adapters/$other-sync|$ws/.shared-adapters/$pair-sync|; s|$ws/.shared-adapters/$other-done|$ws/.shared-adapters/$pair-done|" \
				.noodle.toml >.noodle.toml.tmp-$$ && mv .noodle.toml.tmp-$$ .noodle.toml
			echo "  + .noodle.toml: work now from $backlog (restart its loop: /noodle stop, /noodle start)"
		else
			warn ".noodle.toml has its own [adapters.backlog]; point it at $ws/.shared-adapters to use agentroom's backlog"
		fi
	else
		printf '\n%s\n' "$adapters_block" >>.noodle.toml && echo "  + .noodle.toml: [adapters.backlog] → agentroom's backlog"
	fi
	grep -qF "$ws/.shared-skills" .noodle.toml ||
		warn ".noodle.toml [skills] paths lacks \"$ws/.shared-skills\" (and \"$ws/.shared-pstack\"); add them after \".agents/skills\""
fi

[ -e .agents/skills/schedule/SKILL.md ] &&
	warn ".agents/skills/schedule overrides the shared schedule skill (order ID = item number). Remove it: rm -r .agents/skills/schedule"
for old in docs/todos.md .agentroom/backlog/todos.md todos.md; do
	[ -e "$old" ] && warn "$old is the old per-project backlog, unused now: move it with agentroom backlog migrate (GUIDE), then delete it"
done
[ -d adapters ] && warn "adapters/ at the root is unused; .noodle.toml points at $ws/.shared-adapters"
[ -e .agents/skills/execute/SKILL.md ] &&
	echo "  i .agents/skills/execute overrides the shared execute skill (fine if it's tailored to this project)"

# Check the result with the real tools.
if out=$("$ws/.shared-adapters/$pair-sync" 2>&1); then
	from=$ws/.backlog
	[ "$pair" = jira ] && from=Jira
	echo "  ✓ $pair-sync reads $(printf '%s' "$out" | grep -c '^{' || true) item(s) for $name from $from"
else
	warn "$pair-sync fails: $out"
fi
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
echo "next: in the chat (Telegram or the terminal UI), /use $name then /noodle start"
