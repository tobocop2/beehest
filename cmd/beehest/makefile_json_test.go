package main

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	jsonFileFlag  = regexp.MustCompile(`--jsonfile (reports/json-([a-z0-9-]+)\.json)`)
	junitFileFlag = regexp.MustCompile(`--junitfile reports/junit-([a-z0-9-]+)\.xml`)
	anyJSONFile   = regexp.MustCompile(`reports/json-[a-z0-9-]+\.json`)
)

// dryTest is what `make -n test` prints, read for the json files: the files that the gotestsum lines write (without the flow build run), the files that the
// printf line writes to the list, and the position of the clearing line, the list line and the first gotestsum line. A position that is not found is -1.
type dryTest struct {
	written, listed             []string
	clearing, listing, firstRun int
}

// makeDryTest runs `make -n test` for the slice of the run: the recipe of test and, from its sub-make, the recipe of each run.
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

// gotestsumJSON is the json file of a gotestsum line. The line must write a json file that pairs with its JUnit file.
func gotestsumJSON(t *testing.T, line string) (file string, flowBuild bool) {
	t.Helper()

	json, junit := jsonFileFlag.FindStringSubmatch(line), junitFileFlag.FindStringSubmatch(line)

	require.NotNil(t, json, "a run of make test writes no json file: %s", line)
	require.NotNil(t, junit, "a run of make test writes no JUnit file: %s", line)
	require.Equal(t, junit[1], json[2], "the json file of a run pairs with its JUnit file: %s", line)

	return json[1], json[2] == "flow-build"
}

// readDryTest reads the lines of the output of `make -n test`.
func readDryTest(t *testing.T, out string) dryTest {
	t.Helper()

	dry := dryTest{clearing: -1, listing: -1, firstRun: -1}

	for i, line := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(line, "gotestsum"):
			file, flowBuild := gotestsumJSON(t, line)

			if dry.firstRun < 0 {
				dry.firstRun = i
			}

			if !flowBuild {
				dry.written = append(dry.written, file)
			}
		case strings.HasPrefix(line, "printf") && strings.HasSuffix(line, "> reports/json-runs.txt"):
			dry.listing, dry.listed = i, anyJSONFile.FindAllString(line, -1)
		case strings.HasPrefix(line, "mkdir -p reports; rm -f"):
			require.Contains(t, line, " reports/json-*.json ", "make test clears the json files of an earlier run")
			require.Contains(t, line, " reports/json-runs.txt ", "make test clears the list of an earlier run")

			dry.clearing = i
		}
	}

	return dry
}

func TestMakefile_EveryGotestsumRunOfTestWritesAListedJSONFile(t *testing.T) {
	t.Parallel()

	for _, slice := range []string{"1/1", "2/4"} {
		t.Run("slice_"+strings.ReplaceAll(slice, "/", "_of_"), func(t *testing.T) {
			t.Parallel()

			dry := readDryTest(t, makeDryTest(t, slice))

			require.NotEmpty(t, dry.written, "make test starts at least one run")
			require.Positive(t, dry.listing, "make test writes the list of its runs")
			require.Positive(t, dry.clearing, "make test clears the files of an earlier run")
			require.Less(t, dry.clearing, dry.listing, "the list is written after the old files are cleared")
			require.Less(t, dry.listing, dry.firstRun, "the list is written before the first run starts")
			require.ElementsMatch(t, dry.written, dry.listed, "the list names the json file of each run that make test starts, and no other file")
		})
	}
}
