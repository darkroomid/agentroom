package main

import (
	"runtime/debug"
	"strings"
)

// version is stamped at build time: scripts/build.sh sets the release tag, or
// v0.0.0-<branch>.<short sha> off a tag; scripts/build-release.sh sets the release's tag.
var version string

// versionString is the stamped version. An unstamped build (plain go build) falls back to what
// the Go toolchain recorded: the tag when built clean at one, else the commit, with "unknown"
// where the branch would be, since Go doesn't record it.
func versionString() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "v0.0.0-unknown"
	}
	if v := info.Main.Version; strings.HasPrefix(v, "v") && !strings.ContainsAny(v, "-+") {
		return v
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			return "v0.0.0-unknown." + s.Value[:7]
		}
	}
	return "v0.0.0-unknown"
}
