package main

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// makeDryTest is the text that `make -n test` prints for the slice of the run: the recipe of test and, from its sub-make, the recipe of each run.
func makeDryTest(t *testing.T, slice string) string {
	t.Helper()

	_, err := exec.LookPath("make")
	require.NoError(t, err, "the Makefile tests need make")

	dry := exec.CommandContext(t.Context(), "make", "-n", "-C", filepath.Dir(makefile(t)), "GO_TEST_SLICE="+slice, "test") //nolint:gosec // G204: the folder is the root of this repository
	dry.Env = []string{"PATH=/usr/bin:/bin:/usr/local/bin", "HOME=" + t.TempDir()}

	out, err := dry.CombinedOutput()
	require.NoError(t, err, string(out))

	return string(out)
}

func TestMakefile_EveryGotestsumRunOfTestWritesAListedJSONFile(t *testing.T) {
	t.Parallel()

	jsonFile := regexp.MustCompile(`--jsonfile (reports/json-([a-z0-9-]+)\.json)`)
	junitFile := regexp.MustCompile(`--junitfile reports/junit-([a-z0-9-]+)\.xml`)
	anyJSON := regexp.MustCompile(`reports/json-[a-z0-9-]+\.json`)

	for _, slice := range []string{"1/1", "2/4"} {
		t.Run("slice_"+strings.ReplaceAll(slice, "/", "_of_"), func(t *testing.T) {
			t.Parallel()

			var written, listed []string

			clearing, listing, firstRun := -1, -1, -1

			for i, line := range strings.Split(makeDryTest(t, slice), "\n") {
				switch {
				case strings.Contains(line, "gotestsum"):
					json, junit := jsonFile.FindStringSubmatch(line), junitFile.FindStringSubmatch(line)

					require.NotNil(t, json, "a run of make test writes no json file: %s", line)
					require.NotNil(t, junit, "a run of make test writes no JUnit file: %s", line)
					require.Equal(t, junit[1], json[2], "the json file of a run pairs with its JUnit file: %s", line)

					if firstRun < 0 {
						firstRun = i
					}

					if json[2] != "flow-build" {
						written = append(written, json[1])
					}
				case strings.HasPrefix(line, "printf") && strings.HasSuffix(line, "> reports/json-runs.txt"):
					listing, listed = i, anyJSON.FindAllString(line, -1)
				case strings.HasPrefix(line, "mkdir -p reports; rm -f"):
					require.Contains(t, line, " reports/json-*.json ", "make test clears the json files of an earlier run")
					require.Contains(t, line, " reports/json-runs.txt ", "make test clears the list of an earlier run")

					clearing = i
				}
			}

			require.NotEmpty(t, written, "make test starts at least one run")
			require.Positive(t, listing, "make test writes the list of its runs")
			require.Positive(t, clearing, "make test clears the files of an earlier run")
			require.Less(t, clearing, listing, "the list is written after the old files are cleared")
			require.Less(t, listing, firstRun, "the list is written before the first run starts")
			require.ElementsMatch(t, written, listed, "the list names the json file of each run that make test starts, and no other file")
		})
	}
}
