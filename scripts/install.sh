#!/usr/bin/env bash
# Installs a published agentroom release for this machine's CPU into ~/agentroom.
#   curl -fsSL <raw url of this file> | bash
# Settings (environment):
#   AGENTROOM_VERSION  tag to install, e.g. v0.2.0 (default: the latest release)
#   AGENTROOM_DIR      install folder (default: ~/agentroom)
#   GITHUB_TOKEN       needed when the repo is private
# It overwrites the files a release ships and leaves config.yaml, .envrc and state alone.
set -euo pipefail

repo=${AGENTROOM_REPO:-darkroomid/agentroom}
dir=${AGENTROOM_DIR:-$HOME/agentroom}
version=${AGENTROOM_VERSION:-latest}

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) echo "unsupported CPU: $(uname -m)" >&2; exit 1 ;;
esac

auth=()
[ -z "${GITHUB_TOKEN:-}" ] || auth=(-H "Authorization: Bearer $GITHUB_TOKEN")
api() { curl -fsSL ${auth[@]+"${auth[@]}"} "$@"; }

if [ "$version" = latest ]; then
	release=$(api "https://api.github.com/repos/$repo/releases/latest")
else
	release=$(api "https://api.github.com/repos/$repo/releases/tags/$version")
fi
tag=$(printf '%s\n' "$release" | sed -n 's/^  "tag_name": "\(.*\)",$/\1/p')
name="agentroom-$tag-$os-$arch.tar.gz"
# An asset's API url downloads from private repos too; browser_download_url doesn't.
asset=$(printf '%s\n' "$release" | grep -B3 "\"name\": \"$name\"" | sed -n 's/^ *"url": "\(.*\)",$/\1/p' || true)
[ -n "$asset" ] || { echo "release ${tag:-$version} has no $name" >&2; exit 1; }

mkdir -p "$dir"
api -H "Accept: application/octet-stream" "$asset" | tar -xzf - -C "$dir" --strip-components=1
echo "installed agentroom $tag ($os/$arch) into $dir"
