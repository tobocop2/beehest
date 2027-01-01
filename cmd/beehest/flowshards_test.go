package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// flowRepoPath returns the absolute path of a file of the repository.
func flowRepoPath(t *testing.T, elem ...string) string {
	t.Helper()

	path, err := filepath.Abs(filepath.Join(append([]string{"..", ".."}, elem...)...))
	require.NoError(t, err)

	return path
}

// runFlowShards runs scripts/flow-shards.sh with the arguments and returns its output and its error.
func runFlowShards(t *testing.T, args ...string) (string, error) {
	t.Helper()

	command := exec.CommandContext(t.Context(), "sh", append([]string{flowRepoPath(t, "scripts", "flow-shards.sh")}, args...)...) //nolint:gosec // G204: the arguments are constants and temporary files of this test
	command.Env = []string{"PATH=/usr/bin:/bin"}

	out, err := command.CombinedOutput()

	return string(out), err
}

// putText writes a data file of a test.
func putText(t *testing.T, path, text string) string {
	t.Helper()

	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))

	return path
}

// junitReport writes a JUnit report in the layout of gotestsum. A case is "name seconds", or "name seconds skipped" for a test that the run skipped.
func junitReport(t *testing.T, path string, cases ...string) string {
	t.Helper()

	var report strings.Builder

	report.WriteString("<testsuites>\n  <testsuite name=\"pkg\">\n")

	for _, c := range cases {
		name, seconds, _ := strings.Cut(c, " ")
		seconds, skipped := strings.CutSuffix(seconds, " skipped")

		if skipped {
			fmt.Fprintf(&report, "    <testcase classname=\"pkg\" name=\"%s\" time=\"%s\">\n      <skipped message=\"needs Postgres\"></skipped>\n    </testcase>\n", name, seconds)

			continue
		}

		fmt.Fprintf(&report, "    <testcase classname=\"pkg\" name=\"%s\" time=\"%s\"></testcase>\n", name, seconds)
	}

	report.WriteString("  </testsuite>\n</testsuites>\n")

	return putText(t, path, report.String())
}

func TestFlowShards_AssignGivesEachTestToTheShardWithTheLeastPlannedTimeLongestFirst(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestE\nTestC\nTestA\nTestD\nTestB\n")
	times := putText(t, filepath.Join(dir, "times"), "10.00 TestA\n9.00 TestB\n5.00 TestC\n5.00 TestD\n1.00 TestE\n")

	out, err := runFlowShards(t, "assign", list, times, "2")

	require.NoError(t, err, out)
	assert.Equal(t, "TestA 1\nTestB 2\nTestC 2\nTestD 1\nTestE 2\n", out, "A and B open the shards, then each test goes where the planned time is least, and a tie goes to the lower shard")
}

func TestFlowShards_AssignMovesNoTestWithARecordedTimeWhenTestsAreAdded(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	times := putText(t, filepath.Join(dir, "times"), "40.00 TestA\n30.00 TestB\n20.00 TestC\n10.00 TestD\n10.00 TestE\n")
	before := putText(t, filepath.Join(dir, "before"), "TestA\nTestB\nTestC\nTestD\nTestE\n")
	// Four new tests for three shards: a count that is not a multiple of the shard count, so a planner that puts unknown tests first moves known tests.
	after := putText(t, filepath.Join(dir, "after"), "TestAA_New\nTestA\nTestB\nTestB_New\nTestC\nTestD\nTestE\nTestM_New\nTestZ_New\n")

	want, err := runFlowShards(t, "assign", before, times, "3")
	require.NoError(t, err, want)

	got, err := runFlowShards(t, "assign", after, times, "3")
	require.NoError(t, err, got)

	for _, line := range strings.Split(strings.TrimSpace(want), "\n") {
		assert.Contains(t, got, line+"\n", "a test with a recorded time keeps its shard when tests are added")
	}

	assert.Contains(t, got, "TestAA_New ", "the new test is in a shard")
}

func TestFlowShards_AssignPlansATestWithNoRecordedTimeAtTheMeanAfterTheKnownTests(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestU1\nTestBig\nTestMid\nTestU2\n")
	times := putText(t, filepath.Join(dir, "times"), "300.00 TestBig\n100.00 TestMid\n")

	out, err := runFlowShards(t, "assign", list, times, "2")

	require.NoError(t, err, out)
	assert.Equal(t, "TestBig 1\nTestMid 2\nTestU1 2\nTestU2 1\n", out, "the mean is 200 s: U1 fills the shard of 100 s, then U2 meets two shards of 300 s")
}

func TestFlowShards_AssignTakesTheMeanOfTheListedTestsAndIgnoresALineOfAnUnlistedTest(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\nTestC\nTestU3\nTestU1\nTestU2\n")
	times := putText(t, filepath.Join(dir, "times"), "300.00 TestA\n100.00 TestB\n100.00 TestC\n2000.00 TestGone\n")

	out, err := runFlowShards(t, "assign", list, times, "3")

	require.NoError(t, err, out)
	assert.Equal(t, "TestA 1\nTestB 2\nTestC 3\nTestU1 2\nTestU2 3\nTestU3 2\n", out, "the mean is 166 s, not the 625 s that the line of TestGone would give, so U3 meets shards of 300, 266 and 266 s")
}

func TestFlowShards_AssignGivesTheTestsWithATimeOfZeroToTheShardsInTurn(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\nTestC\nTestD\nTestE\n")
	times := putText(t, filepath.Join(dir, "times"), "9.00 TestA\n0.00 TestB\n0.00 TestC\n0.00 TestD\n0.00 TestE\n")

	out, err := runFlowShards(t, "assign", list, times, "2")

	require.NoError(t, err, out)
	assert.Equal(t, "TestA 1\nTestB 1\nTestC 2\nTestD 1\nTestE 2\n", out)
}

func TestFlowShards_AMissingTimesFileSpreadsTheTestsByName(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestC\nTestA\nTestD\nTestB\n")

	out, err := runFlowShards(t, "assign", list, filepath.Join(dir, "no-such-file"), "3")

	require.NoError(t, err, out)
	assert.Equal(t, "TestA 1\nTestB 2\nTestC 3\nTestD 1\n", out)
}

func TestFlowShards_AssignRefusesAListItCannotRead(t *testing.T) {
	t.Parallel()

	out, err := runFlowShards(t, "assign", filepath.Join(t.TempDir(), "no-list"), "/dev/null", "2")

	require.Error(t, err)
	assert.Contains(t, out, "cannot read")
}

func TestFlowShards_AnUnknownCommandPrintsTheUsage(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{}, {"split"}, {"assign", "one"}, {"times", "a", "b"}, {"check", "a", "b"}, {"check", "a", "b", "c", "d"}} {
		out, err := runFlowShards(t, args...)

		require.Error(t, err, args)
		assert.Contains(t, out, "usage: flow-shards.sh", args)
	}
}

func TestFlowShards_TimesWritesTheLargerOfTheOwnTimeAndTheSumOfTheLowestSubtestsSortedByName(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	report := junitReport(t, filepath.Join(dir, "junit-flow-1.xml"),
		"TestParallel 0.00", "TestParallel/a 10.50", "TestParallel/b 12.25", "TestParallel/a/deep 99.00", "TestParallel/a/deep2 1.00",
		"TestSerial 7.10", "TestSerial/x 1.00",
		"ExampleOne 0.04", "", "TestAA 0.001")
	list := putText(t, filepath.Join(dir, "list"), "TestSerial\nTestParallel\nExampleOne\nTestAA\n")
	out := filepath.Join(dir, "times")

	got, err := runFlowShards(t, "times", list, out, report)

	require.NoError(t, err, got)

	written, err := os.ReadFile(out) //nolint:gosec // G304: the path is in the temporary folder of this test
	require.NoError(t, err)
	assert.Equal(t, "0.04 ExampleOne\n0.00 TestAA\n112.25 TestParallel\n7.10 TestSerial\n", string(written), "the lowest subtests add up, their parent and the unnamed case add nothing")
}

func TestFlowShards_TimesTakesTheLargestTimeOfATestThatTwoReportsHold(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	one := junitReport(t, filepath.Join(dir, "junit-flow-1.xml"), "TestA 3.00")
	two := junitReport(t, filepath.Join(dir, "junit-flow-2.xml"), "TestA 5.00", "TestB 1.00")
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\n")
	out := filepath.Join(dir, "times")

	got, err := runFlowShards(t, "times", list, out, one, two)

	require.NoError(t, err, got)

	written, err := os.ReadFile(out) //nolint:gosec // G304: the path is in the temporary folder of this test
	require.NoError(t, err)
	assert.Equal(t, "5.00 TestA\n1.00 TestB\n", string(written))
}

func TestFlowShards_TimesLeavesTheFileAloneWhenAListedTestHasNoTime(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	report := junitReport(t, filepath.Join(dir, "junit-flow-1.xml"), "TestA 3.00")
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestLost1\nTestLost2\n")
	out := putText(t, filepath.Join(dir, "times"), "old\n")

	got, err := runFlowShards(t, "times", list, out, report)

	require.Error(t, err)
	assert.Contains(t, got, "TestLost1")
	assert.Contains(t, got, "TestLost2")

	kept, readErr := os.ReadFile(out) //nolint:gosec // G304: the path is in the temporary folder of this test
	require.NoError(t, readErr)
	assert.Equal(t, "old\n", string(kept), "a run that did not finish must not shrink the file")
}

func TestFlowShards_TimesRefusesAReportItCannotRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\n")

	got, err := runFlowShards(t, "times", list, filepath.Join(dir, "times"), filepath.Join(dir, "junit-flow-9.xml"))

	require.Error(t, err)
	assert.Contains(t, got, "cannot read")
	assert.NoFileExists(t, filepath.Join(dir, "times"))
}

func TestFlowShards_AddWritesOnlyTheLinesOfTheListedTestsWithNoLineKeepsTheOtherLinesAndSortsByName(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\nTestC\nTestD\n")
	times := putText(t, filepath.Join(dir, "times"), "7.00 TestA\n9.00 TestC\n")
	one := junitReport(t, filepath.Join(dir, "one.xml"), "TestD 2.00", "TestB 1.00", "TestB/sub 3.00", "TestA 99.00", "TestGone 5.00")
	two := junitReport(t, filepath.Join(dir, "two.xml"), "TestB 0.50")

	out, err := runFlowShards(t, "add", list, times, one, two)

	require.NoError(t, err, out)
	assert.Equal(t, "7.00 TestA\n3.00 TestB\n9.00 TestC\n2.00 TestD\n", mustReadFlow(t, times), "the lines of TestA and TestC stay, TestB takes the larger of its time and its subtest, and TestGone is not listed")
}

func TestFlowShards_AddWritesNoLineForASkippedTestAndNamesItOnStderr(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestSkipped\nTestPassed\n")
	times := putText(t, filepath.Join(dir, "times"), "7.00 TestA\n")
	report := junitReport(t, filepath.Join(dir, "r.xml"), "TestPassed 2.00", "TestSkipped 0.00 skipped")

	out, err := runFlowShards(t, "add", list, times, report)

	require.NoError(t, err, out)
	assert.Equal(t, "7.00 TestA\n2.00 TestPassed\n", mustReadFlow(t, times), "the skipped test did not run, so it gets no 0.00 line")
	assert.Contains(t, out, "  TestSkipped\n")
	assert.NotContains(t, out, "TestPassed", "a test with a line is not named")
}

func TestFlowShards_AddTakesTheLineOfASkippedTestFromAReportWhereItRan(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\n")
	times := filepath.Join(dir, "times")
	skipped := junitReport(t, filepath.Join(dir, "one.xml"), "TestA 0.00 skipped")
	ran := junitReport(t, filepath.Join(dir, "two.xml"), "TestA 4.00")

	out, err := runFlowShards(t, "add", list, times, skipped, ran)

	require.NoError(t, err, out)
	assert.Equal(t, "4.00 TestA\n", mustReadFlow(t, times))
	assert.NotContains(t, out, "TestA", "a test that ran in one report is not named as skipped")
}

func TestFlowShards_AddLeavesTheFileAloneWhenEveryTestWithNoLineWasSkipped(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\n")
	times := putText(t, filepath.Join(dir, "times"), "7.00 TestA\n")

	out, err := runFlowShards(t, "add", list, times, junitReport(t, filepath.Join(dir, "r.xml"), "TestB 0.00 skipped"))

	require.NoError(t, err, out)
	assert.Equal(t, "7.00 TestA\n", mustReadFlow(t, times), "no blank line and no 0.00 line")
	assert.Contains(t, out, "  TestB\n")
}

func TestFlowShards_AddStillRefusesATestWithNoTimeWhenAnotherTestWasSkipped(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestSkipped\nTestMissing\n")
	times := putText(t, filepath.Join(dir, "times"), "1.00 TestOld\n")

	out, err := runFlowShards(t, "add", list, times, junitReport(t, filepath.Join(dir, "r.xml"), "TestSkipped 0.00 skipped"))

	require.Error(t, err)
	assert.Contains(t, out, "  TestMissing\n")
	assert.Equal(t, "1.00 TestOld\n", mustReadFlow(t, times))
}

func TestFlowShards_AddKeepsTheLineOfATestWhoseSubtestWasSkippedAndReadsASkipOnTheTestcaseLine(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestParent\nTestInline\n")
	times := filepath.Join(dir, "times")
	report := putText(t, filepath.Join(dir, "r.xml"), `<testsuites>
  <testsuite name="pkg">
    <testcase classname="pkg" name="TestParent" time="3.00"></testcase>
    <testcase classname="pkg" name="TestParent/sub" time="0.00"><skipped message="x"></skipped></testcase>
    <testcase classname="pkg" name="TestInline" time="0.00"><skipped message="x"></skipped></testcase>
    <testcase classname="pkg" name="TestEmpty" time="0.00"/>
  </testsuite>
</testsuites>
`)

	out, err := runFlowShards(t, "add", list, times, report)

	require.NoError(t, err, out)
	assert.Equal(t, "3.00 TestParent\n", mustReadFlow(t, times), "a skipped subtest does not skip its parent, and a skip on the testcase line counts")
	assert.Contains(t, out, "  TestInline\n")
}

func TestFlowShards_AddKeepsTheTimeOfATestThatPassedAndWasSkippedInOneReportInEitherOrder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestPassFirst\nTestSkipFirst\n")
	times := filepath.Join(dir, "times")
	report := junitReport(t, filepath.Join(dir, "r.xml"), "TestPassFirst 5.00", "TestPassFirst 0.00 skipped", "TestSkipFirst 0.00 skipped", "TestSkipFirst 3.00")

	out, err := runFlowShards(t, "add", list, times, report)

	require.NoError(t, err, out)
	assert.Equal(t, "5.00 TestPassFirst\n3.00 TestSkipFirst\n", mustReadFlow(t, times), "a test with a pass result keeps the time of that result")
	assert.NotContains(t, out, "TestPassFirst")
	assert.NotContains(t, out, "TestSkipFirst")
}

func TestFlowShards_AddNamesAtMostFiveSkippedTestsInNameOrderAndCountsTheRest(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// The list holds the names in reverse order, and the script keeps the list order up to its sort.
	var names, cases []string

	for i := 40; i >= 1; i-- {
		name := fmt.Sprintf("TestS%02d", i)
		names = append(names, name)
		cases = append(cases, name+" 0.00 skipped")
	}

	list := putText(t, filepath.Join(dir, "list"), strings.Join(names, "\n")+"\n")
	times := filepath.Join(dir, "times")
	report := junitReport(t, filepath.Join(dir, "r.xml"), cases...)

	out, err := runFlowShards(t, "add", list, times, report)

	require.NoError(t, err, out)
	assert.Contains(t, out, "  TestS01\n  TestS02\n  TestS03\n  TestS04\n  TestS05\n  and 35 more\n", "the five first names in name order, then the count of the rest")
	assert.NotContains(t, out, "TestS06")
}

func TestFlowShards_AddWritesTheLineOfTheLastTestOfAReportThatEndsBeforeItsClosingTag(t *testing.T) {
	t.Parallel()

	for name, cutFirst := range map[string]bool{
		"the_next_report_does_not_take_over_the_open_case": true,
		"the_open_case_of_the_last_report_gets_its_line":   false,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\nTestC\n")
			times := filepath.Join(dir, "times")
			cut := putText(t, filepath.Join(dir, "cut.xml"), `<testsuites>
  <testsuite name="pkg">
    <testcase classname="pkg" name="TestA" time="1.00"></testcase>
    <testcase classname="pkg" name="TestB" time="2.00">
`)
			other := junitReport(t, filepath.Join(dir, "other.xml"), "TestC 3.00")
			reports := []string{other, cut}

			if cutFirst {
				reports = []string{cut, other}
			}

			out, err := runFlowShards(t, append([]string{"add", list, times}, reports...)...)

			require.NoError(t, err, out)
			assert.Equal(t, "1.00 TestA\n2.00 TestB\n3.00 TestC\n", mustReadFlow(t, times), "the open case at the end of a cut report gets its line, as before")
		})
	}
}

func TestFlowShards_AddCreatesTheTimesFileWhenThereIsNone(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestB\nTestA\n")
	times := filepath.Join(dir, "times")

	out, err := runFlowShards(t, "add", list, times, junitReport(t, filepath.Join(dir, "r.xml"), "TestB 2.00", "TestA 1.00"))

	require.NoError(t, err, out)
	assert.Equal(t, "1.00 TestA\n2.00 TestB\n", mustReadFlow(t, times))
}

func TestFlowShards_AddLeavesTheFileByteForByteWhenEveryListedTestHasALine(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\n")
	times := putText(t, filepath.Join(dir, "times"), "5.00 TestB\n1.00 TestA\n")

	out, err := runFlowShards(t, "add", list, times, junitReport(t, filepath.Join(dir, "r.xml"), "TestA 77.00", "TestB 88.00"))

	require.NoError(t, err, out)
	assert.Equal(t, "5.00 TestB\n1.00 TestA\n", mustReadFlow(t, times), "a line that exists keeps its time and its place, and no sort touches the file")
}

func TestFlowShards_AddRefusesAReportWithNoTimeForATestWithNoLineAndLeavesTheFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestNew1\nTestNew2\n")
	times := putText(t, filepath.Join(dir, "times"), "1.00 TestA\n")

	out, err := runFlowShards(t, "add", list, times, junitReport(t, filepath.Join(dir, "r.xml"), "TestNew1 4.00"))

	require.Error(t, err)
	assert.Contains(t, out, "  TestNew2\n")
	assert.NotContains(t, out, "TestNew1", "a test with a time in the report is not named")
	assert.Equal(t, "1.00 TestA\n", mustReadFlow(t, times), "a report that lacks one test adds no line of the other")
}

func TestFlowShards_AddRefusesAReportItCannotRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\n")
	times := putText(t, filepath.Join(dir, "times"), "")

	out, err := runFlowShards(t, "add", list, times, filepath.Join(dir, "nothing.xml"))

	require.Error(t, err)
	assert.Contains(t, out, "cannot read")
}

func TestFlowShards_AddWithTooFewArgumentsPrintsTheUsage(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	out, err := runFlowShards(t, "add", putText(t, filepath.Join(dir, "list"), "TestA\n"), filepath.Join(dir, "times"))

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 2, exit.ExitCode())
	assert.Contains(t, out, "usage:")
	assert.NoFileExists(t, filepath.Join(dir, "times"))
}

func TestFlowShards_AddRefusesAFileThatIsNotSortedByNameAndNamesTheFirstRowOutOfOrder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\nTestC\nTestD\nTestE\n")
	text := "1.00 TestA\n5.00 TestC\n2.00 TestB\n9.00 TestD\n"
	times := putText(t, filepath.Join(dir, "times"), text)

	out, err := runFlowShards(t, "add", list, times, junitReport(t, filepath.Join(dir, "r.xml"), "TestE 3.00"))

	require.Error(t, err)
	assert.Contains(t, out, "TestB")
	assert.NotContains(t, out, "TestD", "only the first row out of order is named")
	assert.Equal(t, text, mustReadFlow(t, times), "a file that is not sorted is not rewritten")
}

func TestFlowShards_AddEndsTheFileWithOneNewlineWhenTheFileHadNone(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\n")
	times := putText(t, filepath.Join(dir, "times"), "1.00 TestA")

	out, err := runFlowShards(t, "add", list, times, junitReport(t, filepath.Join(dir, "r.xml"), "TestB 2.00"))

	require.NoError(t, err, out)
	assert.Equal(t, "1.00 TestA\n2.00 TestB\n", mustReadFlow(t, times), "the last old row and the first new row stay on two lines")
}

// flowTimesFix is the sentence that the check prints last: run make test-times-new, then commit the file.
const flowTimesFix = "Run make test-times-new, and commit scripts/flow-test-times.txt. See docs/testing.md"

func TestFlowShards_CheckNamesEachListedTestWithNoLineAndPrintsTheStepsOfTheFixInOrder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestKnown\nTestNewQuick\nTestNewSlow\n")
	times := putText(t, filepath.Join(dir, "times"), "0.01 TestKnown\n")

	out, err := runFlowShards(t, "check", list, times, dir)

	require.Error(t, err)
	assert.Contains(t, out, "  TestNewQuick\n")
	assert.Contains(t, out, "  TestNewSlow\n")
	assert.NotContains(t, out, "TestKnown")
	assert.Contains(t, out, flowTimesFix)
}

func TestFlowShards_CheckMatchesWholeTestNamesNotPrefixes(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ line, recorded, missing string }{
		"a_line_for_the_short_name_does_not_cover_the_long_name": {"40.00 TestA\n", "TestA", "TestAB"},
		"a_line_for_the_long_name_does_not_cover_the_short_name": {"40.00 TestAB\n", "TestAB", "TestA"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			list := putText(t, filepath.Join(dir, "list"), "TestA\nTestAB\n")
			times := putText(t, filepath.Join(dir, "times"), tc.line)

			out, err := runFlowShards(t, "check", list, times, dir)

			require.Error(t, err)
			assert.Contains(t, out, "  "+tc.missing+"\n")
			assert.NotContains(t, out, "  "+tc.recorded+"\n", "the test with a line is not named")
		})
	}
}

func TestFlowShards_CheckPassesWhenEveryListedTestHasALineAndTakesALineOfATestThatAFileDeclares(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\n")
	times := putText(t, filepath.Join(dir, "times"), "1.00 TestA\n2.00 TestB\n3.00 TestElsewhere\n")
	putText(t, filepath.Join(dir, "elsewhere_test.go"), "//go:build elsewhere\n\npackage p\n\nfunc TestElsewhere(t *testing.T) {}\n")

	out, err := runFlowShards(t, "check", list, times, dir)

	require.NoError(t, err, out)
	assert.Empty(t, out)
}

func TestFlowShards_CheckRefusesALineThatNamesNoTest(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\n")
	times := putText(t, filepath.Join(dir, "times"), "1.00 TestA\n2.00 TestGone\n")
	putText(t, filepath.Join(dir, "a_test.go"), "package p\n\nfunc TestGoneNot(t *testing.T) {}\n")

	out, err := runFlowShards(t, "check", list, times, dir)

	require.Error(t, err, out)
	assert.Contains(t, out, "name no test of "+dir+":\n  TestGone\n")
	assert.NotContains(t, out, "  TestA\n")
}

func TestFlowShards_CheckRefusesAFileThatIsNotSortedByNameAndNamesTheFirstRowOutOfOrder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\n")
	times := putText(t, filepath.Join(dir, "times"), "1.00 TestB\n1.00 TestA\n")

	out, err := runFlowShards(t, "check", list, times, dir)

	require.Error(t, err, out)
	assert.Contains(t, out, "is not sorted by name: TestA comes after a larger name")
}

func TestFlowShards_CheckNamesEveryListedTestWhenThereIsNoTimesFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	list := putText(t, filepath.Join(dir, "list"), "TestA\nTestB\n")

	out, err := runFlowShards(t, "check", list, filepath.Join(dir, "missing"), dir)

	require.Error(t, err)
	assert.Contains(t, out, "  TestA\n")
	assert.Contains(t, out, "  TestB\n")
}

func TestFlowShards_CheckRefusesAListItCannotRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	out, err := runFlowShards(t, "check", filepath.Join(dir, "nolist"), putText(t, filepath.Join(dir, "times"), "1.00 TestA\n"), dir)

	require.Error(t, err)
	assert.Contains(t, out, "cannot read")
}

// flowMake runs one target of the Makefile in a folder of its own, with the fake tools in a folder first on the path.
// The folder holds links to the Makefile and to scripts/, because a sub-make does not take over the -f option.
func flowMake(t *testing.T, dir, tools string, env []string, args ...string) (string, error) {
	t.Helper()

	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is not on the path")
	}

	require.NoError(t, os.Symlink(flowRepoPath(t, "scripts"), filepath.Join(dir, "scripts")))
	require.NoError(t, os.Symlink(flowRepoPath(t, "Makefile"), filepath.Join(dir, "Makefile")))

	command := exec.CommandContext(t.Context(), "make", append([]string{"-s", "-C", dir}, args...)...) //nolint:gosec // G204: the arguments are constants and temporary folders of this test
	command.Env = append([]string{"PATH=" + tools + ":/usr/bin:/bin:/usr/sbin:/sbin"}, env...)

	out, err := command.CombinedOutput()

	return string(out), err
}

// writeTool writes a fake program into the folder of fake tools.
func writeTool(t *testing.T, tools, name, text string) {
	t.Helper()

	require.NoError(t, exectest.Write(filepath.Join(tools, name), text))
}

func TestMakefile_AFlowShardRunsTheTestsThatTheAssignmentGivesIt(t *testing.T) {
	t.Parallel()

	dir, tools := t.TempDir(), t.TempDir()
	args := filepath.Join(tools, "args")
	writeTool(t, tools, "gotestsum", "#!/bin/sh\necho \"$*\" > "+args+"\n")
	putText(t, filepath.Join(dir, "test-flow-list.log"), "TestA\nTestB\nTestC\n")
	putText(t, filepath.Join(dir, "test-flow-shards.log"), "TestA 3\nTestB 1\nTestC 3\n")

	out, err := flowMake(t, dir, tools, nil, "test-run-flow-3", "GO_TEST_PROCS=1")

	require.NoError(t, err, out)

	got, err := os.ReadFile(args) //nolint:gosec // G304: the path is in the temporary folder of this test
	require.NoError(t, err)
	assert.Contains(t, string(got), "-run ^(TestA|TestC)$ ./internal/flow", "shard 3 runs the tests that the assignment names for it, not the tests of every fifteenth line")
}

func TestMakefile_CoverageNamesEachMissingFlowProfileAndStopsBeforeTheGate(t *testing.T) {
	t.Parallel()

	tools, dir, whole := t.TempDir(), t.TempDir(), t.TempDir()
	ran := filepath.Join(tools, "ran")
	writeTool(t, tools, "go-test-coverage", "#!/bin/sh\ntouch "+ran+"\n")

	for _, folder := range []string{dir, whole} {
		for s := 1; s <= 15; s++ {
			if folder == dir && s == 4 {
				continue
			}

			text := "mode: atomic\n"
			if folder == dir && s == 9 {
				text = ""
			}

			putText(t, filepath.Join(folder, fmt.Sprintf("coverage-flow-%d.out", s)), text)
		}
	}

	out, err := flowMake(t, dir, tools, nil, "coverage")

	require.Error(t, err)
	assert.Contains(t, out, "coverage-flow-4.out is missing or empty")
	assert.Contains(t, out, "coverage-flow-9.out is missing or empty")
	assert.Equal(t, 2, strings.Count(out, "is missing or empty"), "a profile that is there is not named")
	assert.NoFileExists(t, ran, "the coverage gate must not run on a partial set of profiles")

	out, err = flowMake(t, whole, tools, nil, "coverage")

	require.NoError(t, err, out)
	assert.FileExists(t, ran, "with every profile there, the coverage gate runs")
}

// flowTestRun runs "make test" for the 15 flow shards (the job 2 of 2) over four listed tests, each of which the fake gotestsum reports
// at <seconds> seconds, except TestD at FAKE_SECONDS_D when <env> sets it. times is the text of the times file. It returns the folder of
// the run, the output and the error.
func flowTestRun(t *testing.T, times, seconds string, env ...string) (string, string, error) {
	t.Helper()

	dir, tools := t.TempDir(), t.TempDir()
	writeTool(t, tools, "go", `#!/bin/sh
case "$1" in
list) echo example.com/pkg; exit 0 ;;
esac
for a in "$@"; do
	if [ "$a" = "-list" ]; then printf 'TestA\nTestB\nTestC\nTestD\n'; exit 0; fi
done
`)
	writeTool(t, tools, "gotestsum", `#!/bin/sh
prev=
for a in "$@"; do
	case $prev in
	--junitfile) file=$a ;;
	-run) names=$a ;;
	esac
	prev=$a
done
names=${names#^(}
names=${names%)$}
{
	echo '<testsuites>'
	echo "$names" | tr '|' '\n' | while read -r n; do
		s=$FAKE_SECONDS
		if [ "$n" = TestD ]; then s=${FAKE_SECONDS_D:-$FAKE_SECONDS}; fi
		if [ -n "$n" ]; then echo "<testcase classname=\"p\" name=\"$n\" time=\"$s\"></testcase>"; fi
	done
	echo '</testsuites>'
} > "$file"
`)

	timesFile := putText(t, filepath.Join(t.TempDir(), "times"), times)
	out, err := flowMake(t, dir, tools, append([]string{"FAKE_SECONDS=" + seconds}, env...), "test", "GO_TEST_SLICE=2/2", "GO_TEST_PROCS=1", "FLOW_TIMES="+timesFile)

	return dir, out, err
}

func TestMakefile_TestRunsEachShardOnItsAssignmentAndPassesWhenTheTimesAreRecorded(t *testing.T) {
	t.Parallel()

	dir, out, err := flowTestRun(t, "40.00 TestA\n40.00 TestB\n40.00 TestC\n40.00 TestD\n", "40")

	require.NoError(t, err, out)
	assert.Equal(t, "TestA 1\nTestB 2\nTestC 3\nTestD 4\n", mustReadFlow(t, filepath.Join(dir, "test-flow-shards.log")))
	assert.Contains(t, mustReadFlow(t, filepath.Join(dir, "reports", "junit-flow-2.xml")), `name="TestB"`)
	assert.NotContains(t, mustReadFlow(t, filepath.Join(dir, "reports", "junit-flow-2.xml")), `name="TestA"`, "shard 2 runs TestB alone")
}

func TestMakefile_TestFailsOnAFlowTestWithNoRecordedTimeAtThreeRunTimesAndPrintsTheStepsOfTheFixInOrder(t *testing.T) {
	t.Parallel()

	// TestA to TestC are recorded at 40 s. TestD has no row: a quick run, a run at the recorded time and a run far over it all fail.
	for name, secondsD := range map[string]string{"a_quick_test": "1", "a_test_at_the_recorded_times": "40", "a_slow_test_under_load": "900"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, out, err := flowTestRun(t, "40.00 TestA\n40.00 TestB\n40.00 TestC\n", "40", "FAKE_SECONDS_D="+secondsD)

			require.Error(t, err)
			assert.Contains(t, out, "  TestD\n")
			assert.NotContains(t, out, "  TestA\n", "a test with a recorded time is not named")
			assert.Contains(t, out, flowTimesFix)
		})
	}
}

func TestMakefile_TestPassesWhenOneShardRunsLongerThanItsRecordedTimes(t *testing.T) {
	t.Parallel()

	_, out, err := flowTestRun(t, "700.00 TestA\n700.00 TestB\n700.00 TestC\n700.00 TestD\n", "700", "FAKE_SECONDS_D=900")

	require.NoError(t, err, out)
	assert.NotContains(t, out, "make test-times", "a shard off its plan is not a failure: the go test timeout limits a hang")
}

func TestMakefile_TestPassesALoadedRunWhoseShardsAllRunAtTheSameFactorOverTheirTimes(t *testing.T) {
	t.Parallel()

	_, out, err := flowTestRun(t, "700.00 TestA\n700.00 TestB\n700.00 TestC\n700.00 TestD\n", "910")

	require.NoError(t, err, out)
	assert.NotContains(t, out, "make test-times")
}

// flowRuns runs "make test" for the 15 flow shards on a host of 8 cores. The fake gotestsum logs the start and the end of each run and the
// GOMAXPROCS of the run, holds the run open until <together> runs have started and for a moment more, in which a run over the limit can start,
// and fails the run of shard 3 when <env> sets FAIL_SHARD_3. The first run that waits a minute for the others ends the wait of every run.
// It returns the most runs that were open at once, the number of runs, the GOMAXPROCS values, the output and the error.
func flowRuns(t *testing.T, together int, env []string, args ...string) (most, ran int, procs []string, out string, err error) {
	t.Helper()

	dir, tools := t.TempDir(), t.TempDir()
	log := filepath.Join(t.TempDir(), "runs")
	writeTool(t, tools, "nproc", "#!/bin/sh\necho 8\n")
	writeTool(t, tools, "go", "#!/bin/sh\nfor a in \"$@\"; do [ \"$a\" = -list ] && printf 'TestA\\n'; done\nexit 0\n")
	writeTool(t, tools, "gotestsum", `#!/bin/sh
echo "start $GOMAXPROCS" >> "$RUN_LOG"
end=$(($(date +%s) + 60))
until [ "$(grep -c start "$RUN_LOG")" -ge "$RUNS_TOGETHER" ] || [ -e "$RUN_LOG.late" ]; do
  [ "$(date +%s)" -lt "$end" ] || : > "$RUN_LOG.late"
  sleep 0.05
done
sleep 0.3
echo end >> "$RUN_LOG"
case "$*" in
*junit-flow-3.xml*) [ -z "$FAIL_SHARD_3" ] || exit 1 ;;
esac
`)

	times := putText(t, filepath.Join(t.TempDir(), "times"), "1.00 TestA\n")
	out, err = flowMake(t, dir, tools, append([]string{"RUN_LOG=" + log, "RUNS_TOGETHER=" + strconv.Itoa(together)}, env...), append([]string{"test", "GO_TEST_SLICE=2/2", "FLOW_TIMES=" + times}, args...)...)

	text, readErr := os.ReadFile(log) //nolint:gosec // G304: the path is in the temporary folder of this test
	if readErr != nil {
		return 0, 0, nil, out, err
	}

	open := 0

	for _, line := range strings.Split(strings.TrimSpace(string(text)), "\n") {
		if line == "end" {
			open--

			continue
		}

		open++
		ran++
		most = max(most, open)
		procs = append(procs, strings.TrimPrefix(line, "start "))
	}

	return most, ran, slices.Compact(slices.Sorted(slices.Values(procs))), out, err
}

func TestMakefile_TestStartsNoMoreRunsAtOnceThanGoTestRunsSaysAndGivesEachItsShareOfTheCores(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		env, args []string
		most      int
		procs     string
	}{
		"one":            {args: []string{"GO_TEST_RUNS=1"}, most: 1, procs: "8"},
		"two":            {args: []string{"GO_TEST_RUNS=2"}, most: 2, procs: "4"},
		"from_the_shell": {env: []string{"GO_TEST_RUNS=2"}, most: 2, procs: "4"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			most, ran, procs, out, err := flowRuns(t, tc.most, tc.env, tc.args...)

			require.NoError(t, err, out)
			assert.Equal(t, 15, ran, "every run starts")
			assert.Equal(t, tc.most, most, "the runs that are open at once")
			assert.Equal(t, []string{tc.procs}, procs, "the cores of the host divided by the runs at once")
		})
	}
}

func TestMakefile_TestWithGoTestRunsGivesTheRunOfTheOtherPackagesTheShareOfOneRun(t *testing.T) {
	t.Parallel()

	// The job has the run of the other packages and 15 flow shards. With no limit, that run gets the cores that the shards leave, and at least two.
	for name, tc := range map[string]struct{ runs, procs string }{
		"limited": {runs: "GO_TEST_RUNS=2", procs: "GOMAXPROCS=4 "},
		"unset":   {runs: "GO_TEST_RUNS=", procs: "GOMAXPROCS=2 "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tools := t.TempDir()
			writeTool(t, tools, "nproc", "#!/bin/sh\necho 8\n")

			out, err := flowMake(t, t.TempDir(), tools, nil, "-n", "-o", "liter-llm-native", "test-run-other", "GO_TEST_SLICE=1/1", tc.runs)

			require.NoError(t, err, out)
			assert.Contains(t, out, tc.procs)
		})
	}
}

func TestMakefile_TestWithNoGoTestRunsStartsTheRunsTogether(t *testing.T) {
	t.Parallel()

	for name, args := range map[string][]string{"unset": nil, "empty": {"GO_TEST_RUNS="}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			most, ran, procs, out, err := flowRuns(t, 15, nil, args...)

			require.NoError(t, err, out)
			assert.Equal(t, 15, ran)
			assert.Equal(t, 15, most, "every run is open at once")
			assert.Equal(t, []string{"1"}, procs, "8 cores divided by 15 runs, and at least one")
		})
	}
}

func TestMakefile_TestWithGoTestRunsRunsEveryPartAndFailsWhenOneFails(t *testing.T) {
	t.Parallel()

	_, ran, _, out, err := flowRuns(t, 1, []string{"FAIL_SHARD_3=1"}, "GO_TEST_RUNS=2")

	require.Error(t, err, out)
	assert.Equal(t, 15, ran, "a failed run stops no other run")
}

func TestMakefile_AGoTestRunsThatIsNotAWholeNumberOfAtLeastOneIsRefusedByName(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]string{"zero": "0", "negative": "-1", "a_word": "two", "a_fraction": "1.5", "two_numbers": "2 3"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, ran, _, out, err := flowRuns(t, 1, nil, "GO_TEST_RUNS="+value)

			require.Error(t, err, out)
			assert.Contains(t, out, `GO_TEST_RUNS must be a whole number of at least 1, not "`+value+`"`)
			assert.Zero(t, ran)
		})
	}
}

// flowReports writes the reports of flow shards 1 to <shards> in a run folder: shard 1 holds TestA and shard 2 holds TestB.
func flowReports(t *testing.T, dir string, shards int) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "reports"), 0o700))
	putText(t, filepath.Join(dir, "test-flow-list.log"), "TestA\nTestB\n")

	for s := 1; s <= shards; s++ {
		var cases []string

		switch s {
		case 1:
			cases = []string{"TestA 1.50"}
		case 2:
			cases = []string{"TestB 2.25"}
		}

		junitReport(t, filepath.Join(dir, "reports", fmt.Sprintf("junit-flow-%d.xml", s)), cases...)
	}
}

func TestMakefile_TestTimesWritesTheTimesFileFromTheReportsOfTheLastRun(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	flowReports(t, dir, 15)

	timesFile := filepath.Join(t.TempDir(), "times")
	out, err := flowMake(t, dir, t.TempDir(), nil, "test-times", "FLOW_TIMES="+timesFile)

	require.NoError(t, err, out)
	assert.Equal(t, "1.50 TestA\n2.25 TestB\n", mustReadFlow(t, timesFile))
}

func TestMakefile_TestTimesNamesTheReportOfAShardThatDidNotFinish(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	flowReports(t, dir, 14)

	timesFile := filepath.Join(t.TempDir(), "times")
	out, err := flowMake(t, dir, t.TempDir(), nil, "test-times", "FLOW_TIMES="+timesFile)

	require.Error(t, err)
	assert.Contains(t, out, "reports/junit-flow-15.xml")
	assert.NoFileExists(t, timesFile)
}

// mustReadFlow returns the text of a file that a run wrote.
func mustReadFlow(t *testing.T, path string) string {
	t.Helper()

	raw, err := os.ReadFile(path) //nolint:gosec // G304: the path is in the temporary folder of a test
	require.NoError(t, err)

	return string(raw)
}

// flowNewRun runs "make test-times-new" over four listed tests with the fake go and the fake gotestsum. See flowNewRunList.
func flowNewRun(t *testing.T, timesFile, exit string, extra ...string) (string, string, error) {
	t.Helper()

	return flowNewRunList(t, timesFile, exit, "printf 'TestA\\nTestB\\nTestC\\nTestD\\n'", extra...)
}

// flowNewRunList runs "make test-times-new" with a fake go that runs <listCommand> to list the tests and a fake gotestsum. Each run of the
// fake gotestsum appends its -run argument as a line to <run>, fails when the argument holds 131072 bytes or more (the limit of one argument
// on Linux), writes a report with 2.50 seconds for each name, and exits with <exit>. It returns the text of the run file, the output and the error.
func flowNewRunList(t *testing.T, timesFile, exit, listCommand string, extra ...string) (string, string, error) {
	t.Helper()

	dir, tools := t.TempDir(), t.TempDir()
	run := filepath.Join(tools, "run")
	writeTool(t, tools, "go", "#!/bin/sh\n"+listCommand+"\n")
	writeTool(t, tools, "gotestsum", `#!/bin/sh
prev=
for a in "$@"; do
	case $prev in
	--junitfile) file=$a ;;
	-run) names=$a ;;
	esac
	prev=$a
done
if [ "${#names}" -ge 131072 ]; then echo "fake gotestsum: argument list too long" >&2; exit 126; fi
echo "$names" >> `+run+`
names=${names#^(}
names=${names%)$}
{
	echo '<testsuites>'
	echo "$names" | tr '|' '\n' | while read -r n; do
		if [ -n "$n" ]; then echo "<testcase classname=\"p\" name=\"$n\" time=\"2.50\"></testcase>"; fi
	done
	echo '</testsuites>'
} > "$file"
exit `+exit+"\n")

	out, err := flowMake(t, dir, tools, nil, append([]string{"test-times-new", "GO_TEST_PROCS=1", "FLOW_TIMES=" + timesFile}, extra...)...)

	ran, readErr := os.ReadFile(run) //nolint:gosec // G304: the path is in the temporary folder of this test
	if readErr != nil {
		ran = nil
	}

	return string(ran), out, err
}

func TestMakefile_TestTimesNewRunsOnlyTheTestsWithNoLineAndAddsTheirLines(t *testing.T) {
	t.Parallel()

	timesFile := putText(t, filepath.Join(t.TempDir(), "times"), "7.00 TestA\n9.00 TestC\n")

	ran, out, err := flowNewRun(t, timesFile, "0")

	require.NoError(t, err, out)
	assert.Equal(t, "^(TestB|TestD)$\n", ran, "the run holds the two tests with no line and no other test")
	assert.Equal(t, "7.00 TestA\n2.50 TestB\n9.00 TestC\n2.50 TestD\n", mustReadFlow(t, timesFile))
}

func TestMakefile_TestTimesNewRunsNoTestWhenEveryTestHasALine(t *testing.T) {
	t.Parallel()

	timesFile := putText(t, filepath.Join(t.TempDir(), "times"), "1.00 TestA\n1.00 TestB\n1.00 TestC\n1.00 TestD\n")

	ran, out, err := flowNewRun(t, timesFile, "0")

	require.NoError(t, err, out)
	assert.Empty(t, ran, "no test runs")
	assert.Contains(t, out, "every flow test has a line")
	assert.Equal(t, "1.00 TestA\n1.00 TestB\n1.00 TestC\n1.00 TestD\n", mustReadFlow(t, timesFile))
}

func TestMakefile_TestTimesNewAddsNoLineWhenTheRunOfTheNewTestsFails(t *testing.T) {
	t.Parallel()

	timesFile := putText(t, filepath.Join(t.TempDir(), "times"), "7.00 TestA\n")

	_, out, err := flowNewRun(t, timesFile, "1")

	require.Error(t, err, out)
	assert.Equal(t, "7.00 TestA\n", mustReadFlow(t, timesFile), "a failed run is not a time")
}

func TestMakefile_TestTimesNewCreatesTheTimesFileWhenThereIsNone(t *testing.T) {
	t.Parallel()

	timesFile := filepath.Join(t.TempDir(), "times")

	ran, out, err := flowNewRun(t, timesFile, "0")

	require.NoError(t, err, out)
	assert.Equal(t, "^(TestA|TestB|TestC|TestD)$\n", ran)
	assert.Equal(t, "2.50 TestA\n2.50 TestB\n2.50 TestC\n2.50 TestD\n", mustReadFlow(t, timesFile))
}

func TestMakefile_TestTimesNewStopsWhenGoListsNoTest(t *testing.T) {
	t.Parallel()

	dir, tools := t.TempDir(), t.TempDir()
	writeTool(t, tools, "go", "#!/bin/sh\nexit 0\n")

	out, err := flowMake(t, dir, tools, nil, "test-times-new", "FLOW_TIMES="+filepath.Join(t.TempDir(), "times"))

	require.Error(t, err)
	assert.Contains(t, out, "go test listed no flow tests")
}

func TestMakefile_TestTimesNewGivesEachRunAtMostFlowRunBytesOfNames(t *testing.T) {
	t.Parallel()

	timesFile := filepath.Join(t.TempDir(), "times")

	ran, out, err := flowNewRun(t, timesFile, "0", "FLOW_RUN_BYTES=20")

	require.NoError(t, err, out)
	assert.Equal(t, "^(TestA|TestB|TestC)$\n^(TestD)$\n", ran, "three names fill 18 of the 20 bytes, and the fourth starts a new run")
	assert.Equal(t, "2.50 TestA\n2.50 TestB\n2.50 TestC\n2.50 TestD\n", mustReadFlow(t, timesFile), "the reports of both runs are added")
}

func TestMakefile_TestTimesNewRunsAListOverTheLimitOfOneArgumentInBatches(t *testing.T) {
	t.Parallel()

	timesFile := putText(t, filepath.Join(t.TempDir(), "times"), "")
	list := `awk 'BEGIN { for (i = 1; i <= 4000; i++) printf "TestBatchNameWithALongSuffix%05d_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n", i }'`

	ran, out, err := flowNewRunList(t, timesFile, "0", list)

	require.NoError(t, err, out)
	assert.Greater(t, strings.Count(ran, "\n"), 1, "the list is over 131072 bytes, so it takes more than one run")
	assert.Equal(t, 4000, strings.Count(mustReadFlow(t, timesFile), "\n"), "every new test gets a line")
}

func TestMakefile_TestTimesNewDependsOnNoStepOfTheGate(t *testing.T) {
	t.Parallel()

	out, err := flowMake(t, t.TempDir(), t.TempDir(), nil, "-pn", "test-times-new")

	require.NoError(t, err, out)
	assert.Regexp(t, `(?m)^test-times-new:[ \t]*$`, out, "the target has no prerequisite, so no gate step runs before it")
}

func TestMakefile_NoCommentNamesTestTimesAsTheOnlyWriterOfTheTimesFile(t *testing.T) {
	t.Parallel()

	assert.NotContains(t, mustReadFlow(t, flowRepoPath(t, "Makefile")), "the only way the file changes")
}
