package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runCmdShards(t *testing.T, args ...string) (string, error) {
	t.Helper()

	command := exec.CommandContext(t.Context(), "sh", append([]string{flowRepoPath(t, "scripts", "cmd-shards.sh")}, args...)...) //nolint:gosec // G204: the arguments are constants and temporary files of this test
	out, err := command.CombinedOutput()

	return string(out), err
}

// scriptFolder returns a folder that holds an empty file of each name.
func scriptFolder(t *testing.T, names ...string) string {
	t.Helper()

	dir := t.TempDir()
	for _, name := range names {
		putText(t, filepath.Join(dir, name), "")
	}

	return dir
}

func TestCmdShards_UnitsAreTheListedTestsButTestScriptsAndEachScript(t *testing.T) {
	t.Parallel()

	list := putText(t, filepath.Join(t.TempDir(), "list"), "TestA\nTestScripts\nTestScriptsOfB\n")

	out, err := runCmdShards(t, "units", list, scriptFolder(t, "a-1.txt", "b.txtar", "notes.md"))

	require.NoError(t, err, out)
	assert.ElementsMatch(t, []string{"TestA", "TestScriptsOfB", "TestScripts/a-1", "TestScripts/b"}, strings.Fields(out))
}

func TestCmdShards_UnitsRefusesAFolderWithNoScript(t *testing.T) {
	t.Parallel()

	out, err := runCmdShards(t, "units", putText(t, filepath.Join(t.TempDir(), "list"), "TestA\n"), t.TempDir())

	require.Error(t, err)
	assert.Contains(t, out, "holds no script")
}

// Each unit of the real package goes to one part, so no test is lost and none runs two times.
func TestCmdShards_EachScriptGoesToOnePartOfCI(t *testing.T) {
	t.Parallel()

	_, parts, _ := readCIFlow(t)
	require.Greater(t, parts, 1)

	list := putText(t, filepath.Join(t.TempDir(), "list"), "TestA\nTestB\n")
	units, err := runCmdShards(t, "units", list, "testdata/e2e")
	require.NoError(t, err, units)

	unitsFile := putText(t, filepath.Join(t.TempDir(), "units"), units)
	assigned, err := runFlowShards(t, "assign", unitsFile, os.DevNull, "3")
	require.NoError(t, err, assigned)

	assignedFile := putText(t, filepath.Join(t.TempDir(), "assigned"), assigned)

	var run []string

	for _, part := range []string{"1", "2", "3"} {
		pattern, err := runCmdShards(t, "pattern", assignedFile, part)
		require.NoError(t, err, pattern)

		tests, scripts, found := strings.Cut(strings.TrimSpace(pattern), "^TestScripts$/^(")
		require.True(t, found, "part %s runs scripts", part)

		for name := range strings.SplitSeq(strings.TrimSuffix(scripts, ")$"), "|") {
			run = append(run, "TestScripts/"+name)
		}

		if tests = strings.TrimSuffix(strings.TrimPrefix(tests, "^("), ")$|"); tests != "" {
			run = append(run, strings.Split(tests, "|")...)
		}
	}

	assert.ElementsMatch(t, strings.Fields(units), run)
}

func TestCmdShards_PatternLeavesOutTheHalfWithNoUnit(t *testing.T) {
	t.Parallel()

	assigned := putText(t, filepath.Join(t.TempDir(), "assigned"), "TestA 1\nTestB 1\nTestScripts/a 2\nTestScripts/b 2\n")

	for part, want := range map[string]string{"1": "^(TestA|TestB)$\n", "2": "^TestScripts$/^(a|b)$\n"} {
		out, err := runCmdShards(t, "pattern", assigned, part)

		require.NoError(t, err, out)
		assert.Equal(t, want, out, part)
	}

	out, err := runCmdShards(t, "pattern", assigned, "3")

	require.Error(t, err)
	assert.Contains(t, out, "gives no test to part 3")
}

func TestCmdShards_CheckWantsEachUnitOfThePartInItsReportAndNoOther(t *testing.T) {
	t.Parallel()

	testcase := func(names ...string) string {
		var text strings.Builder

		text.WriteString("<testsuites>\n")

		for _, name := range names {
			fmt.Fprintf(&text, "\t\t<testcase classname=\"p\" name=\"%s\" time=\"0.1\"></testcase>\n", name)
		}

		text.WriteString("</testsuites>\n")

		return text.String()
	}
	assigned := putText(t, filepath.Join(t.TempDir(), "assigned"), "TestA 1\nTestScripts/a 1\nTestB 2\n")
	all := []string{"TestA", "TestA/sub", "TestScripts", "TestScripts/a", "TestScripts/a/deeper"}

	for name, row := range map[string]struct {
		ran  []string
		want string
	}{
		"each unit":    {ran: all},
		"one missing":  {ran: []string{"TestA", "TestScripts"}, want: "did not run: TestScripts/a"},
		"one too many": {ran: append([]string{"TestB"}, all...), want: "ran, but is no test of the part: TestB"},
		"one twice":    {ran: append([]string{"TestA"}, all...), want: "ran two times: TestA"},
	} {
		out, err := runCmdShards(t, "check", assigned, "1", putText(t, filepath.Join(t.TempDir(), "report"), testcase(row.ran...)))

		if row.want == "" {
			require.NoError(t, err, "%s: %s", name, out)

			continue
		}

		require.Error(t, err, name)
		assert.Contains(t, out, row.want, name)
	}
}

// cmdDryRuns are the go test runs that "make -n test" prints for the slice with three parts, by the name of their JSON file.
func cmdDryRuns(t *testing.T, slice string) (runs []string, other string) {
	t.Helper()

	dry := exec.CommandContext(t.Context(), "make", "-n", "-C", filepath.Dir(makefile(t)), "CMD_SHARD_COUNT=3", "FLOW_SHARD_COUNT=21", "GO_TEST_SLICE="+slice, "test") //nolint:gosec // G204: the folder is the root of this repository
	dry.Env = []string{"PATH=/usr/bin:/bin:/usr/local/bin", "HOME=" + t.TempDir()}

	out, err := dry.CombinedOutput()
	require.NoError(t, err, string(out))

	for line := range strings.Lines(string(out)) {
		if strings.Contains(line, "gotestsum") && !strings.Contains(line, "-build.json") {
			file, _ := gotestsumJSON(t, line)
			runs = append(runs, file)

			if file == "other" {
				other = line
			}
		}
	}

	return runs, other
}

func TestMakefile_TheFirstJobsRunOnePartOfTheCommandTestsEachAndTheOtherJobsTheFlowShards(t *testing.T) {
	t.Parallel()

	runs, other := cmdDryRuns(t, "1/10")
	assert.ElementsMatch(t, []string{"other", "cmd-1"}, runs)
	assert.Contains(t, other, "grep -v '/cmd/beehest$'", "the run of the other packages leaves cmd/beehest to its parts")

	for slice, want := range map[string][]string{
		"2/10":  {"cmd-2"},
		"3/10":  {"cmd-3"},
		"4/10":  {"flow-1", "flow-8", "flow-15"},
		"10/10": {"flow-7", "flow-14", "flow-21"},
	} {
		runs, _ := cmdDryRuns(t, slice)
		assert.ElementsMatch(t, want, runs, slice)
	}

	all, _ := cmdDryRuns(t, "1/1")
	assert.Subset(t, all, []string{"other", "cmd-1", "cmd-2", "cmd-3", "flow-21"})
	assert.Len(t, all, 1+3+21)
}

func TestMakefile_CoverageWantsAProfileOfEachPartOfTheCommandTests(t *testing.T) {
	t.Parallel()

	out, err := flowMake(t, t.TempDir(), t.TempDir(), []string{"CMD_SHARD_COUNT=3"}, "coverage")

	require.Error(t, err)

	for _, part := range []string{"1", "2", "3"} {
		assert.Contains(t, out, "coverage-cmd-"+part+".out is missing or empty")
	}
}
