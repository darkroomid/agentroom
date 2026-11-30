#!/usr/bin/env sh
# Writes a self-extracting installer: paste it into a VM terminal to recreate agentroom/.
# It ships exactly the files git would (it respects .gitignore), so config.yaml, .envrc and
# runtime state never leave this machine.
#   scripts/make-installer.sh [output]   (default: ../install-agentroom.sh)
set -eu
cd "$(dirname "$0")/.."
name=$(basename "$PWD")
out=$(realpath -m "${1:-../install-agentroom.sh}")
files=$(git ls-files --cached --others --exclude-standard | sed "s|^|$name/|")
{
	echo "base64 -d <<'AGENTROOM_EOF' | tar -xzf - && echo '$name/ extracted'"
	(cd .. && printf '%s\n' "$files" | tar -czf - -T -) | base64 -w 76
	echo AGENTROOM_EOF
} >"$out"
chmod +x "$out"
echo "wrote $out ($(printf '%s\n' "$files" | wc -l) files)"
