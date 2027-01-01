package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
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
	assigned, err := runFlowShards(t, "assign", unitsFile, os.DevNull, strconv.Itoa(parts))
	require.NoError(t, err, assigned)

	assignedFile := putText(t, filepath.Join(t.TempDir(), "assigned"), assigned)

	var run []string

	for part := 1; part <= parts; part++ {
		pattern, err := runCmdShards(t, "pattern", assignedFile, strconv.Itoa(part))
		require.NoError(t, err, pattern)

		tests, scripts, found := strings.Cut(strings.TrimSpace(pattern), "^TestScripts$/^(")
		require.True(t, found, "part %d runs scripts", part)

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
			name := strings.TrimSuffix(strings.TrimPrefix(file, "reports/json-"), ".json")
			runs = append(runs, name)

			if name == "other" {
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

// partReport is a JUnit report of a package that ran for the seconds, with a test case of each name.
func partReport(seconds string, names ...string) string {
	var text strings.Builder

	fmt.Fprintf(&text, "<testsuites time=\"1\">\n\t<testsuite tests=\"%d\" time=\"%s\" name=\"p\">\n", len(names), seconds)

	for _, name := range names {
		fmt.Fprintf(&text, "\t\t<testcase classname=\"p\" name=\"%s\" time=\"0.1\"></testcase>\n", name)
	}

	text.WriteString("\t</testsuite>\n</testsuites>\n")

	return text.String()
}

// runPart runs one of two parts through the Makefile, over the tests TestA and TestB and the scripts a and b, with a gotestsum that writes
// the report and then runs the lines of then. It returns the -run pattern of the part, the output and the error.
func runPart(t *testing.T, part, report string, then ...string) (string, string, error) {
	t.Helper()

	dir, tools, pkg := t.TempDir(), t.TempDir(), t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "reports"), e2eFolderMode))
	require.NoError(t, os.MkdirAll(filepath.Join(pkg, "testdata", "e2e"), e2eFolderMode))

	for _, script := range []string{"a.txt", "b.txt"} {
		putText(t, filepath.Join(pkg, "testdata", "e2e", script), "")
	}

	writeTool(t, tools, "go", `#!/bin/sh
for a in "$@"; do
	if [ "$a" = "-list" ]; then printf 'TestA\nTestB\nTestScripts\n'; exit 0; fi
done
`)

	pattern := filepath.Join(tools, "pattern")
	writeTool(t, tools, "gotestsum", `#!/bin/sh
prev=
for a in "$@"; do
	case $prev in
	--junitfile) file=$a ;;
	-run) printf '%s' "$a" > "`+pattern+`" ;;
	esac
	prev=$a
done
cat "`+putText(t, filepath.Join(tools, "report"), report)+`" > "$file"
`+strings.Join(then, "\n"))

	// -o keeps make from building the native library, which the fake tools cannot do.
	out, err := flowMake(t, dir, tools, nil, "-o", "liter-llm-native", "test-run-cmd-"+part, "CMD_SHARD_COUNT=2", "CMD_PKG="+pkg, "GO_TEST_PROCS=1")
	require.FileExists(t, pattern, out)

	return mustReadFlow(t, pattern), out, err
}

// The patterns of the two parts hold each test and each script once.
func TestMakefile_ThePartsRunEachTestAndScriptOnceAndShowTheirTime(t *testing.T) {
	t.Parallel()

	for part, row := range map[string]struct{ pattern, test, script string }{
		"1": {pattern: "^(TestA)$|^TestScripts$/^(a)$", test: "TestA", script: "a"},
		"2": {pattern: "^(TestB)$|^TestScripts$/^(b)$", test: "TestB", script: "b"},
	} {
		pattern, out, err := runPart(t, part, partReport("540", row.test, "TestScripts", "TestScripts/"+row.script))

		require.NoError(t, err, out)
		assert.Equal(t, row.pattern, pattern, part)
		assert.Contains(t, out, "flow-shards: cmd part "+part+" ran 540 s, 50% of the 18m limit")
	}
}

func TestMakefile_APartWhoseRunIsRedShowsItsTimeAndKeepsTheExitCode(t *testing.T) {
	t.Parallel()

	_, out, err := runPart(t, "1", partReport("540", "TestA"), "exit 3")

	require.Error(t, err, out)
	assert.Contains(t, out, "Error 3")
	assert.Contains(t, out, "flow-shards: cmd part 1 ran 540 s, 50% of the 18m limit")
	assert.NotContains(t, out, "did not run", "the check of the report is for a run that passes")
}

func TestMakefile_APartWhoseRunIsRedKeepsItsExitCodeWhenItsReportHoldsNoTime(t *testing.T) {
	t.Parallel()

	_, out, err := runPart(t, "1", "no report", "exit 3")

	require.Error(t, err, out)
	assert.Contains(t, out, "Error 3", "the exit code of the run stays")
}

func TestMakefile_APartFailsWhenItsReportLacksOneOfItsTestsOrScripts(t *testing.T) {
	t.Parallel()

	for missing, ran := range map[string][]string{
		"TestA":         {"TestScripts", "TestScripts/a"},
		"TestScripts/a": {"TestA", "TestScripts"},
	} {
		_, out, err := runPart(t, "1", partReport("1", ran...))

		require.Error(t, err, missing)
		assert.Contains(t, out, "did not run: "+missing)
	}
}

func TestFlowShards_ShareWarnsAboveTwoThirdsOfTheLimitAndDoesNotFail(t *testing.T) {
	t.Parallel()

	for _, row := range []struct {
		seconds, limit, share string
		warns                 bool
	}{
		{seconds: "720.000000", limit: "18m", share: "ran 720 s, 66% of the 18m limit"},
		{seconds: "721.5", limit: "18m", share: "ran 721 s, 66% of the 18m limit", warns: true},
		{seconds: "987.988", limit: "18m", share: "ran 987 s, 91% of the 18m limit", warns: true},
		{seconds: "2100", limit: "1h10m", share: "ran 2100 s, 50% of the 1h10m limit"},
		{seconds: "5", limit: "soon", share: "cannot read the duration soon"},
	} {
		out, err := runFlowShards(t, "share", putText(t, filepath.Join(t.TempDir(), "report"), partReport(row.seconds, "TestA")), "2", row.limit)

		require.NoError(t, err, out)
		assert.Contains(t, out, row.share)
		assert.Equal(t, row.warns, strings.Contains(out, "::warning::"), "%s of %s: %s", row.seconds, row.limit, out)
	}
}

// The slices of the parts need the tools of the command tests: dolt, bd, golangci-lint and the native library.
func TestCI_EachSliceWithAPartInstallsTheToolsOfTheCommandTests(t *testing.T) {
	t.Parallel()

	_, parts, slices := readCIFlow(t)
	text := mustReadFlow(t, flowRepoPath(t, ".github", "workflows", "ci.yaml"))

	for job := 1; job <= len(slices); job++ {
		want := 0
		if job <= parts {
			want = 3
		}

		assert.Equal(t, want, strings.Count(text, fmt.Sprintf("startsWith(matrix.slice, '%d/')", job)), "slice %d", job)
	}
}

// The lint test fails in CI without golangci-lint, so the jobs that run it install the version that the Makefile pins.
func TestCI_TheSlicesOfThePartsInstallThePinnedLinter(t *testing.T) {
	t.Parallel()

	steps := stepsOf(t, "ci.yaml", "test-shards")
	at, tools := stepNamed(steps, "Install golangci-lint"), stepNamed(steps, "Install dolt and bd")
	require.GreaterOrEqual(t, at, 0, "ci.yaml installs golangci-lint")
	require.GreaterOrEqual(t, tools, 0, "ci.yaml installs the other tools of the command tests")

	assert.Equal(t, "make golangci-lint-install", steps[at]["run"])
	assert.Equal(t, steps[tools]["if"], steps[at]["if"], "the install runs in the same jobs as the other tools")
	assert.NotContains(t, steps[at], "continue-on-error")
	assert.Greater(t, stepNamed(steps, "Race tests"), at, "the install comes before the tests")
}

// runFlowShard runs the flow shard 1 through the Makefile, over the test TestA, with a gotestsum that writes a report of 900 s and then runs
// the lines of then. It returns the output and the error.
func runFlowShard(t *testing.T, then ...string) (string, error) {
	t.Helper()

	dir, tools := t.TempDir(), t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "reports"), e2eFolderMode))
	putText(t, filepath.Join(dir, "test-flow-list.log"), "TestA\n")
	putText(t, filepath.Join(dir, "test-flow-shards.log"), "TestA 1\n")
	writeTool(t, tools, "gotestsum", `#!/bin/sh
prev=
for a in "$@"; do
	case $prev in
	--junitfile) file=$a ;;
	esac
	prev=$a
done
cat "`+putText(t, filepath.Join(tools, "report"), partReport("900", "TestA"))+`" > "$file"
`+strings.Join(then, "\n"))

	return flowMake(t, dir, tools, nil, "test-run-flow-1", "GO_TEST_PROCS=1")
}

func TestMakefile_AFlowShardThatPassesShowsItsTime(t *testing.T) {
	t.Parallel()

	out, err := runFlowShard(t)

	require.NoError(t, err, out)
	assert.Contains(t, out, "flow-shards: flow shard 1 ran 900 s, 83% of the 18m limit")
	assert.Contains(t, out, "::warning::flow-shards: flow shard 1 is above two thirds")
}

func TestMakefile_AFlowShardThatIsRedShowsItsTimeAndKeepsTheExitCode(t *testing.T) {
	t.Parallel()

	out, err := runFlowShard(t, "exit 3")

	require.Error(t, err, out)
	assert.Contains(t, out, "Error 3")
	assert.Contains(t, out, "flow-shards: flow shard 1 ran 900 s, 83% of the 18m limit")
}

// The environment of ci.yaml gives each flow shard two procs and leaves the parts of the command tests their four on a runner with four cores.
func TestCI_EachFlowShardRunsWithTwoProcsAndEachPartWithFour(t *testing.T) {
	t.Parallel()

	var workflow ciFlow

	require.NoError(t, yaml.Unmarshal([]byte(mustReadFlow(t, flowRepoPath(t, ".github", "workflows", "ci.yaml"))), &workflow))

	shards, _, slices := readCIFlow(t)
	workflow.Env["FLOW_SHARD_COUNT"] = strconv.Itoa(shards)
	flowRuns, partRuns := 0, 0

	for job := 1; job <= len(slices); job++ {
		args := []string{"-n", "-C", filepath.Dir(makefile(t)), "GO_CORES=4", "GO_TEST_SLICE=" + slices[job-1], "test"}
		for name, value := range workflow.Env {
			args = append(args, name+"="+value)
		}

		dry := exec.CommandContext(t.Context(), "make", args...) //nolint:gosec // G204: the arguments come from the workflow of this repository
		dry.Env = []string{"PATH=/usr/bin:/bin:/usr/local/bin", "HOME=" + t.TempDir()}

		out, err := dry.CombinedOutput()
		require.NoError(t, err, string(out))

		for line := range strings.Lines(string(out)) {
			switch {
			case strings.Contains(line, "--jsonfile reports/json-flow-build") || strings.Contains(line, "--jsonfile reports/json-cmd-build"):
			case strings.Contains(line, "--jsonfile reports/json-flow-"):
				flowRuns++

				assert.Contains(t, line, "GOMAXPROCS=2 ", "slice %d", job)
			case strings.Contains(line, "--jsonfile reports/json-cmd-"):
				partRuns++

				assert.Contains(t, line, "GOMAXPROCS=4 ", "slice %d", job)
			}
		}
	}

	assert.Positive(t, flowRuns)
	assert.Positive(t, partRuns)
}
