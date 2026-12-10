#!/usr/bin/env bash
# Builds ./agentroom with its version stamped, as agentroom --version prints it:
#   at a release tag:  that tag, e.g. v0.1.1
#   anywhere else:     v0.0.0-<branch>.<short sha>, e.g. v0.0.0-feat-tui.6819003
# A branch name keeps letters, digits and dashes; anything else (feat/tui's slash) becomes a dash.
set -euo pipefail
cd "$(dirname "$0")/.."

if ! version=$(git describe --tags --exact-match --match 'v*' 2>/dev/null); then
	branch=$(git rev-parse --abbrev-ref HEAD)
	[ "$branch" != HEAD ] || branch=detached
	version="v0.0.0-$(printf '%s' "$branch" | tr -c 'A-Za-z0-9-' '-').$(git rev-parse --short=7 HEAD)"
fi
go build -ldflags "-X main.version=$version" -o agentroom .
echo "built ./agentroom $version"
