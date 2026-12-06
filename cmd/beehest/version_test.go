package main

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// infoReaderOf gives a reader that reports the build info given.
func infoReaderOf(info debug.BuildInfo) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) { return &info, true }
}

// settingsOf gives the build settings that a build from a clone carries.
func settingsOf(revision, modified string) []debug.BuildSetting {
	return []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: revision}, {Key: "vcs.modified", Value: modified}}
}

func TestVersion_TheDefaultIsTheUnsetMarker(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "dev", unsetMarker, "the release build sets main.version with -X, so the variable keeps the marker as its default")
	assert.Equal(t, unsetMarker, version)
}

func TestResolveVersion_AReleaseBuildKeepsTheVersionThatTheLinkerSet(t *testing.T) {
	t.Parallel()

	failing := func() (*debug.BuildInfo, bool) {
		t.Error("a release build reads no build info")

		return nil, false
	}

	assert.Equal(t, "1.2.3", resolveVersion("1.2.3", failing))
	assert.Equal(t, "v1.2.3-rc.1+meta", resolveVersion("v1.2.3-rc.1+meta", failing), "the linker value is not cleaned")
}

func TestResolveVersion_ALinkerValueThatIsEmptyIsNotAVersion(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "dev", resolveVersion("", infoReaderOf(debug.BuildInfo{})))
}

func TestResolveVersion_ATaggedInstallDropsTheLeadingV(t *testing.T) {
	t.Parallel()

	info := debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}, Settings: settingsOf("abcdef0123456789", "false")}

	assert.Equal(t, "1.2.3", resolveVersion(unsetMarker, infoReaderOf(info)), "the stamped version wins over the commit")
	assert.Equal(t, "1.2.3", resolveVersion("", infoReaderOf(info)))
}

func TestResolveVersion_AStampedVersionThatIsOnlyAVFallsBackToTheCommit(t *testing.T) {
	t.Parallel()

	info := debug.BuildInfo{Main: debug.Module{Version: "v"}, Settings: settingsOf("abcdef0123456789", "false")}

	assert.Equal(t, "dev-abcdef012345", resolveVersion(unsetMarker, infoReaderOf(info)))
}

func TestResolveVersion_APseudoVersionHasNoPlusSign(t *testing.T) {
	t.Parallel()

	info := debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261206120000-abcdef123456+dirty"}}

	assert.Equal(t, "0.0.0-20261206120000-abcdef123456-dirty", resolveVersion(unsetMarker, infoReaderOf(info)))

	info.Main.Version = "v1.2.4-0.20261206120000-abcdef123456+meta+more"
	assert.Equal(t, "1.2.4-0.20261206120000-abcdef123456-meta-more", resolveVersion(unsetMarker, infoReaderOf(info)), "every plus sign is replaced")
}

func TestResolveVersion_ADevelBuildNamesTheRevision(t *testing.T) {
	t.Parallel()

	info := debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: settingsOf("0123456789abcdef0123456789abcdef01234567", "false")}

	assert.Equal(t, "dev-0123456789ab", resolveVersion(unsetMarker, infoReaderOf(info)), "the first 12 characters of the revision, and no suffix for a clean tree")

	info.Main.Version = ""
	assert.Equal(t, "dev-0123456789ab", resolveVersion(unsetMarker, infoReaderOf(info)), "a module version that is empty is not a version")
}

func TestResolveVersion_AModifiedTreeAddsDirty(t *testing.T) {
	t.Parallel()

	info := debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: settingsOf("0123456789abcdef", "true")}

	assert.Equal(t, "dev-0123456789ab-dirty", resolveVersion(unsetMarker, infoReaderOf(info)))
}

func TestResolveVersion_AShortRevisionIsKeptWhole(t *testing.T) {
	t.Parallel()

	info := debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: settingsOf("abc123", "false")}

	assert.Equal(t, "dev-abc123", resolveVersion(unsetMarker, infoReaderOf(info)))

	info.Settings = settingsOf("0123456789ab", "false")
	assert.Equal(t, "dev-0123456789ab", resolveVersion(unsetMarker, infoReaderOf(info)), "a revision of exactly 12 characters")
}

func TestResolveVersion_NoBuildInfoGivesTheMarker(t *testing.T) {
	t.Parallel()

	none := func() (*debug.BuildInfo, bool) { return nil, false }

	assert.Equal(t, "dev", resolveVersion(unsetMarker, none))
}

func TestResolveVersion_NoRevisionGivesTheMarker(t *testing.T) {
	t.Parallel()

	for name, info := range map[string]debug.BuildInfo{
		"a_devel_build_with_no_settings":   {Main: debug.Module{Version: "(devel)"}},
		"a_build_with_no_module_version":   {},
		"a_modified_flag_without_revision": {Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{{Key: "vcs.modified", Value: "true"}}},
		"an_empty_revision":                {Main: debug.Module{Version: "(devel)"}, Settings: settingsOf("", "true")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "dev", resolveVersion(unsetMarker, infoReaderOf(info)))
		})
	}
}

func TestResolveVersion_ReadsTheBuildInfoOfTheTestBinary(t *testing.T) {
	t.Parallel()

	info, ok := debug.ReadBuildInfo()
	require.True(t, ok, "the toolchain stamps build info into every module-aware binary")

	got := resolveVersion(unsetMarker, debug.ReadBuildInfo)

	assert.Equal(t, resolveVersion(unsetMarker, infoReaderOf(*info)), got, "the real reader and a reader of the same info give one answer")
	assert.NotContains(t, got, "+")
	assert.NotEmpty(t, got)
}
