package main

import (
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// The checks of the release packages are shell scripts that only a CI step starts, so a workflow that drops the step leaves every check green.
// This test is a test of the cmd/beehest package: ci.yaml runs it for each pull request into main that is not a draft, with no paths filter, so an edit of ci.yaml alone is read too.

// stepsOf returns the steps of the job of the workflow file. It fails on a job that hides the failure of its steps, or skips them for more than a draft in ci.yaml.
func stepsOf(t *testing.T, file, job string) []map[string]any {
	t.Helper()

	text, err := os.ReadFile(flowRepoPath(t, ".github", "workflows", file))
	require.NoError(t, err)

	var workflow struct {
		Jobs map[string]map[string]any `yaml:"jobs"`
	}

	require.NoError(t, yaml.Unmarshal(text, &workflow))
	if condition, found := workflow.Jobs[job]["if"]; found {
		assert.Equal(t, [2]any{"ci.yaml", notADraft}, [2]any{file, condition}, "%s: job %s", file, job)
	}
	// The key counts and not its value, as for a step.
	assert.NotContains(t, workflow.Jobs[job], "continue-on-error", "%s: job %s", file, job)

	list, ok := workflow.Jobs[job]["steps"].([]any)
	require.True(t, ok && len(list) > 0, "%s has a job %s with steps", file, job)

	steps := make([]map[string]any, len(list))
	for i, step := range list {
		steps[i], ok = step.(map[string]any)
		require.True(t, ok, "%s: each step of job %s is a mapping", file, job)
	}

	return steps
}

// stepNamed returns the position of the step with the name, or -1.
func stepNamed(steps []map[string]any, name string) int {
	return slices.IndexFunc(steps, func(step map[string]any) bool { return step["name"] == name })
}

func TestCI_TheWorkflowsRunTheChecksOfTheReleasePackagesInStepsThatAlwaysRun(t *testing.T) {
	t.Parallel()

	for _, want := range []struct{ file, job, name, run string }{
		{"ci.yaml", "release-snapshot", "Test the notices script", "sh scripts/notices-test.sh"},
		{"ci.yaml", "release-snapshot", "Test the AUR check", "sh scripts/check-aur-test.sh"},
		{"ci.yaml", "release-snapshot", "Check the AUR package of the snapshot", "sh scripts/check-aur.sh"},
		{"docker-image.yaml", "image", "Test the channel script", "sh scripts/release-channel-test.sh"},
		{"docker-image.yaml", "image", "Test the cask check", "sh scripts/check-cask-test.sh"},
		{"docker-image.yaml", "image", "Test the snap scripts", "sh scripts/snap-test.sh"},
		{"docker-image.yaml", "image", "Test the channel check", "sh scripts/check-channels-test.sh"},
		{"release.yaml", "channels", "Install from each channel", `sh scripts/check-channels.sh "$TAG" "${CHANNEL:-all}" "$PLATFORM"`},
	} {
		t.Run(want.name, func(t *testing.T) {
			t.Parallel()

			steps := stepsOf(t, want.file, want.job)
			at := stepNamed(steps, want.name)
			require.GreaterOrEqual(t, at, 0, "%s has the step %q", want.file, want.name)

			assert.Equal(t, want.run, steps[at]["run"])
			// The key counts and not its value: "if: false" and "continue-on-error: false" both have it.
			assert.NotContains(t, steps[at], "if")
			assert.NotContains(t, steps[at], "continue-on-error")
		})
	}
}

// The check of the PKGBUILD reads what the snapshot wrote, so its step comes after the step that builds the snapshot.
func TestCI_TheAURCheckRunsAfterTheSnapshotIsBuilt(t *testing.T) {
	t.Parallel()

	steps := stepsOf(t, "ci.yaml", "release-snapshot")
	build := stepNamed(steps, "Build the release snapshot")
	require.GreaterOrEqual(t, build, 0, "ci.yaml builds the release snapshot")

	assert.Greater(t, stepNamed(steps, "Check the AUR package of the snapshot"), build)
}

// No build in CI reads the files of the Nix package or the snap, so this test pins the line of each package recipe.
func TestPackaging_EachRecipePutsTheLicenceNoticesInItsPackage(t *testing.T) {
	t.Parallel()

	for file, line := range map[string]string{
		".goreleaser.yaml":              `install -Dm644 "./THIRD_PARTY_NOTICES" "${pkgdir}/usr/share/licenses/${pkgname}/THIRD_PARTY_NOTICES"`,
		"Dockerfile":                    "COPY LICENSE THIRD_PARTY_NOTICES /usr/share/licenses/beehest/",
		"flake.nix":                     "install -Dm644 -t $out/share/doc/beehest LICENSE THIRD_PARTY_NOTICES",
		"packaging/snap/snapcraft.yaml": "THIRD_PARTY_NOTICES: usr/share/doc/beehest/THIRD_PARTY_NOTICES",
	} {
		text, err := os.ReadFile(flowRepoPath(t, file))
		require.NoError(t, err)

		assert.Contains(t, string(text), line, file)
	}
}

// A snapshot still builds when an archive lacks the notices, so this test pins the file lists.
func TestGoreleaser_EachArchiveAndTheImageHoldTheLicenceNotices(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile(flowRepoPath(t, ".goreleaser.yaml"))
	require.NoError(t, err)

	var config struct {
		Archives []struct {
			Files []string `yaml:"files"`
		} `yaml:"archives"`
		Images []struct {
			ExtraFiles []string `yaml:"extra_files"`
		} `yaml:"dockers_v2"`
	}

	require.NoError(t, yaml.Unmarshal(text, &config))
	require.NotEmpty(t, config.Archives)
	require.NotEmpty(t, config.Images)

	for _, archive := range config.Archives {
		assert.Subset(t, archive.Files, []string{"LICENSE", "THIRD_PARTY_NOTICES"})
	}

	for _, image := range config.Images {
		assert.Subset(t, image.ExtraFiles, []string{"LICENSE", "THIRD_PARTY_NOTICES"})
	}
}

// The image check tests what a new start does with the command of a killed run, which needs the start time that internal/proc reads.
func TestCI_TheImageCheckRunsForAChangeOfTheProcessCode(t *testing.T) {
	t.Parallel()

	text, err := os.ReadFile(flowRepoPath(t, ".github", "workflows", "docker-image.yaml"))
	require.NoError(t, err)

	var workflow struct {
		On struct {
			PullRequest struct {
				Paths []string `yaml:"paths"`
			} `yaml:"pull_request"`
		} `yaml:"on"`
	}

	require.NoError(t, yaml.Unmarshal(text, &workflow))
	assert.Contains(t, workflow.On.PullRequest.Paths, "internal/proc/**")
}
