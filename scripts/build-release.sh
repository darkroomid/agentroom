#!/usr/bin/env bash
# Builds one release archive per platform into dist/:
#   dist/agentroom-<version>-<os>-<arch>.tar.gz
# Each holds agentroom/: the files git tracks (prompts, adapters, skills, scripts, docs) plus
# the compiled binary, so systemd's ExecStart=%h/agentroom/agentroom works after extracting.
#   scripts/build-release.sh <version> [os/arch ...]   (default: linux/amd64 darwin/amd64 darwin/arm64)
# No Windows: agentroom needs process groups, flock, /proc and bubblewrap.
set -euo pipefail
cd "$(dirname "$0")/.."

version=${1:?usage: scripts/build-release.sh <version> [os/arch ...]}
shift
platforms=("$@")
[ ${#platforms[@]} -gt 0 ] || platforms=(linux/amd64 darwin/amd64 darwin/arm64)

rm -rf dist
mkdir -p dist
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

for platform in "${platforms[@]}"; do
	os=${platform%/*} arch=${platform#*/}
	root="$stage/$os-$arch/agentroom"
	mkdir -p "$root"
	git ls-files -z | xargs -0 cp --parents -t "$root"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$root/agentroom" .
	tar -czf "dist/agentroom-$version-$os-$arch.tar.gz" -C "$stage/$os-$arch" agentroom
	echo "built dist/agentroom-$version-$os-$arch.tar.gz"
done
(cd dist && sha256sum -- *.tar.gz >SHA256SUMS)
