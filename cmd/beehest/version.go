package main

import (
	"runtime/debug"
	"strings"
)

const (
	// unsetMarker is the version of a build that has no linker value and no commit.
	unsetMarker = "dev"
	// develVersion is the module version that the Go toolchain stamps when it knows no version.
	develVersion = "(devel)"
	// revisionLength is the number of characters of a commit that a source build version holds.
	revisionLength = 12
	// revisionSetting and modifiedSetting are the keys of the build settings that the Go toolchain stamps from the version control system.
	revisionSetting = "vcs.revision"
	modifiedSetting = "vcs.modified"
	dirtySuffix     = "-dirty"
)

// resolveVersion gives the linker value, else the stamped module version, else the commit, else the unset marker.
func resolveVersion(set string, read func() (*debug.BuildInfo, bool)) string {
	if set != unsetMarker && set != "" {
		return set
	}

	info, ok := read()
	if !ok {
		return unsetMarker
	}

	if v := cleanModuleVersion(info.Main.Version); v != "" {
		return v
	}

	return revisionVersion(info.Settings)
}

// cleanModuleVersion drops the leading v and each plus sign of a module version, and gives an empty string for a devel version.
func cleanModuleVersion(v string) string {
	if v == develVersion {
		return ""
	}

	return strings.ReplaceAll(strings.TrimPrefix(v, "v"), "+", "-")
}

// revisionVersion names the commit of the build settings, with a suffix for a modified tree, and gives the unset marker when no commit is named.
func revisionVersion(settings []debug.BuildSetting) string {
	revision := settingValue(settings, revisionSetting)
	if revision == "" {
		return unsetMarker
	}

	named := unsetMarker + "-" + revision[:min(len(revision), revisionLength)]
	if settingValue(settings, modifiedSetting) == "true" {
		named += dirtySuffix
	}

	return named
}

// settingValue gives the value of the build setting with the key given, or an empty string when the settings hold no such key.
func settingValue(settings []debug.BuildSetting, key string) string {
	for _, s := range settings {
		if s.Key == key {
			return s.Value
		}
	}

	return ""
}
