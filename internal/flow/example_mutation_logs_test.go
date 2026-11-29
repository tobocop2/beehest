package flow

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wholeCleanLog is the log of a mutation run that applied one mutant, killed it, and printed its end marker.
const wholeCleanLog = "mutation-pr: applied=1 killed=1 lived=0 timed_out=0\nmutation-pr: end count=0 printed=0\n"

// mutationLogFolder holds the logs of real runs of a mutation target, one file for each case, and the exit code of the run in a file with the same name and the extension rc.
const mutationLogFolder = "../../examples/remediation/mutation_logs"

// fixturePasses is the table of the fixture folder: each log, and whether the mutation step of the example passes it at exit code 0.
// A cut log is refused, and so is a whole log that reports a lived mutant.
func fixturePasses() map[string]bool {
	return map[string]bool{
		"mutmut-bare":     false,
		"mutmut-toolerr":  false,
		"target-toolerr":  false,
		"target-cut":      false,
		"target-lived":    false,
		"target-pass":     true,
		"target-na":       true,
		"gremlins-pass":   true,
		"gremlins-nocand": true,
	}
}

// fixtureLog reads the log and the exit code of one fixture.
func fixtureLog(t *testing.T, name string) (string, int) {
	t.Helper()

	log := mustRead(t, filepath.Join(mutationLogFolder, name+".log"))
	code, err := strconv.Atoi(strings.TrimSpace(string(mustRead(t, filepath.Join(mutationLogFolder, name+".rc")))))
	require.NoError(t, err)

	return string(log), code
}

// mutationFixes runs the mutation step of the example over the output of the command and returns the prompts of the fixes that the step sent the lane to.
func mutationFixes(t *testing.T, output CommandOutput) []string {
	t.Helper()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	replyInOrder(rig, output, CommandOutput{Stdout: wholeCleanLog})

	_, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)

	return fixPrompts(rig)
}

func TestMutationLogs_TheFolderHoldsOneLogAndOneExitCodeForEachCaseOfTheTable(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(mutationLogFolder)
	require.NoError(t, err)

	var got []string

	for _, entry := range entries {
		got = append(got, entry.Name())
	}

	var want []string

	for name := range fixturePasses() {
		want = append(want, name+".log", name+".rc")
	}

	slices.Sort(want)
	assert.Equal(t, want, got, "a log with no row in the table, or a row with no log, is a case that the step is not held to")
}

func TestMutationLogs_TheMutationStepPassesAFixtureAtExitCodeZeroOnlyWhenItsLogIsWholeAndReportsNoLivedMutant(t *testing.T) {
	t.Parallel()

	for name, passes := range fixturePasses() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			log, code := fixtureLog(t, name)

			assert.Equal(t, passes, len(mutationFixes(t, CommandOutput{Stdout: log})) == 0, "the verdict at exit code 0")
			assert.Equal(t, code == 0 && passes, len(mutationFixes(t, CommandOutput{Stdout: log, RC: code})) == 0, "the verdict at the recorded exit code")
		})
	}
}

// cutLogs are outputs that are not whole: each one lacks something that the contract needs.
func cutLogs() map[string]string {
	counts := "mutation-pr: applied=2 killed=1 lived=1 timed_out=0\n"
	lived := "mutation-pr: lived a.go:3 ARITHMETIC_BASE\n"
	end := "mutation-pr: end count=0 printed=0\n"

	return map[string]string{
		"it printed nothing, as a job with no log":     "",
		"it holds blank lines only":                    "\n  \n",
		"it holds no mutation-pr line":                 "the tool ran\nfinding: a.go:3: a mutant lived: X\n",
		"it has counts and no end marker":              counts,
		"it holds the end marker and no result":        end,
		"a line follows the end marker":                counts + end + "mutation-pr: note\n",
		"the marker prints fewer than were lived":      counts + lived + lived + "mutation-pr: end count=2 printed=1\n",
		"the marker prints more than were lived":       counts + lived + "mutation-pr: end count=1 printed=2\n",
		"a counts line has a word for a number":        "mutation-pr: applied=x killed=1 lived=0 timed_out=0\n" + end,
		"a counts line has four words":                 "mutation-pr: applied=1 killed=1 lived=0\n" + end,
		"a counts line has the keys out of order":      "mutation-pr: applied=1 lived=0 killed=1 timed_out=0\n" + end,
		"the end marker counts a word":                 counts + lived + "mutation-pr: end count=x printed=1\n",
		"the end marker prints a signed number":        "mutation-pr: no candidate: none\nmutation-pr: end count=0 printed=+0\n",
		"the end marker has a fifth word":              "mutation-pr: no candidate: none\nmutation-pr: end count=0 printed=0 more\n",
		"the end marker lacks its printed word":        "mutation-pr: no candidate: none\nmutation-pr: end count=0\n",
		"the end marker starts with another word":      "mutation-pr: no candidate: none\nmutation-pr: bogus count=0 printed=0\n",
		"the prefix sits inside a word":                "xmutation-pr: no candidate: none\nxmutation-pr: end count=0 printed=0\n",
		"the end marker sits inside a word":            "mutation-pr: no candidate: none\nxmutation-pr: end count=0 printed=0\n",
		"a counts number has 11 digits":                "mutation-pr: applied=99999999999 killed=0 lived=0 timed_out=0\n" + end,
		"a counts number is one above 31 bits":         "mutation-pr: applied=2147483648 killed=0 lived=0 timed_out=0\n" + end,
		"a counts number has 10 digits":                "mutation-pr: applied=1000000000 killed=0 lived=0 timed_out=0\n" + end,
		"the end marker count has 11 digits":           "mutation-pr: no candidate: none\nmutation-pr: end count=99999999999 printed=0\n",
		"a counts number is an Arabic digit":           "mutation-pr: applied=٣ killed=0 lived=0 timed_out=0\n" + end,
		"the end marker printed is a full-width digit": "mutation-pr: no candidate: none\nmutation-pr: end count=0 printed=０\n",
		"a counts number is empty":                     "mutation-pr: applied= killed=0 lived=0 timed_out=0\n" + end,
	}
}

func TestReviewFix_ALogThatIsCutAtExitCodeZeroIsRefusedWithAFindingThatNamesTheEndMarker(t *testing.T) {
	t.Parallel()

	for name, log := range cutLogs() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fixes := mutationFixes(t, CommandOutput{Stdout: log})

			require.Len(t, fixes, 1, "a cut log is not a pass")
			assert.Contains(t, fixes[0], "The mutation run failed. Each line is one finding:\n- The log of the mutation command is cut")
			assert.Contains(t, fixes[0], "mutation-pr: end count=N printed=P", "the finding names the end marker that the log must hold")
			assert.Equal(t, 1, strings.Count(fixes[0], "is cut"), "one finding")
		})
	}
}

func TestReviewFix_AWholeLogThatReportsALivedMutantAtExitCodeZeroIsRefusedWithAFindingThatNamesTheContract(t *testing.T) {
	t.Parallel()

	livedLine := "mutation-pr: lived a.go:3 ARITHMETIC_BASE\n"

	for name, log := range map[string]string{
		"the counts line says lived=2 and no lived line follows": "mutation-pr: applied=3 killed=1 lived=2 timed_out=0\nmutation-pr: end count=0 printed=0\n",
		"the counts line says lived=1 and no lived line follows": "mutation-pr: applied=2 killed=1 lived=1 timed_out=0\nmutation-pr: end count=0 printed=0\n",
		"a lived line follows a counts line with lived=0":        "mutation-pr: applied=3 killed=3 lived=0 timed_out=0\n" + livedLine + "mutation-pr: end count=1 printed=1\n",
		"the counts line and the lived line agree":               "mutation-pr: applied=1 killed=0 lived=1 timed_out=0\n" + livedLine + "mutation-pr: end count=1 printed=1\n",
		"a lived line follows a result with no counts":           "mutation-pr: no candidate: x\n" + livedLine + "mutation-pr: end count=1 printed=1\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fixes := mutationFixes(t, CommandOutput{Stdout: log})

			require.Len(t, fixes, 1, "a lived mutant at exit code 0 is not a pass")
			assert.Contains(t, fixes[0], "- The mutation command reported a lived mutant and exited with code 0")
			assert.Contains(t, fixes[0], "A lived mutant must give an exit code other than 0")
			assert.NotContains(t, fixes[0], "is cut", "the log is whole: the finding is about the lived mutant")
		})
	}
}

func TestReviewFix_AWholeLogThatReportsNoLivedMutantAtExitCodeZeroPasses(t *testing.T) {
	t.Parallel()

	for name, log := range map[string]string{
		"a counts line with lived=0":        wholeCleanLog,
		"a counts line with killed=5":       "mutation-pr: applied=1 killed=5 lived=0 timed_out=0\nmutation-pr: end count=0 printed=0\n",
		"a counts line of nine digits":      "mutation-pr: applied=999999999 killed=999999999 lived=0 timed_out=0\nmutation-pr: end count=0 printed=0\n",
		"not applicable":                    "mutation-pr: not applicable: no source change\nmutation-pr: end count=0 printed=0\n",
		"no candidate":                      "mutation-pr: no candidate: nothing to mutate\nmutation-pr: end count=0 printed=0\n",
		"noise before and after the lines":  "tool noise\nmutation-pr: not applicable: x\nmore noise\nmutation-pr: end count=0 printed=0\ntrailing noise\n",
		"indented lines and CRLF line ends": "  mutation-pr: no candidate: x\r\n\tmutation-pr: end count=0 printed=0\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, mutationFixes(t, CommandOutput{Stdout: log}), "a whole log with no lived mutant is a pass")
		})
	}
}

func TestReviewFix_ASucceededJobWhoseLogCannotBeReadIsRefusedWithAFindingThatSaysSo(t *testing.T) {
	t.Parallel()

	fixes := mutationFixes(t, CommandOutput{Stderr: "beehest: the log of the host job could not be read: connection reset"})

	require.Len(t, fixes, 1, "an unknown result is not a pass")
	assert.Contains(t, fixes[0], "- The log of the mutation job could not be read")
	assert.Contains(t, fixes[0], "connection reset", "the cause that the host gave")
	assert.NotContains(t, fixes[0], "is cut", "the host is at fault, not the command")
	assert.NotContains(t, fixes[0], "Fix the command")
}

func TestReviewFix_AFailedJobWhoseLogCannotBeReadKeepsItsExitCodeFinding(t *testing.T) {
	t.Parallel()

	fixes := mutationFixes(t, CommandOutput{Stderr: "beehest: the log of the host job could not be read: connection reset", RC: 1})

	require.Len(t, fixes, 1)
	assert.Contains(t, fixes[0], "The mutation command exited with code 1 and printed no finding")
	assert.NotContains(t, fixes[0], "could not be read")
}

func TestReviewFix_AWholeLogThatExitsWithAnotherCodeThanZeroKeepsItsFindingLines(t *testing.T) {
	t.Parallel()

	log, _ := fixtureLog(t, "target-lived")
	fixes := mutationFixes(t, CommandOutput{Stdout: log, RC: 1})

	require.Len(t, fixes, 1)

	var findings []string

	for line := range strings.SplitSeq(log, "\n") {
		if text, found := strings.CutPrefix(line, "finding: "); found {
			findings = append(findings, "- "+text+"\n")
		}
	}

	require.Len(t, findings, 2, "the fixture holds two lived mutants")
	assert.Contains(t, fixes[0], findings[0]+findings[1], "each finding line of the log, without its prefix, in order")
	assert.NotContains(t, fixes[0], "is cut", "a whole log that failed is a failed run, not a cut log")
}

func TestReviewFix_ACutLogThatExitsWithAnotherCodeThanZeroGivesItsLastLinesAsBefore(t *testing.T) {
	t.Parallel()

	log, code := fixtureLog(t, "target-toolerr")
	fixes := mutationFixes(t, CommandOutput{Stdout: log, RC: code})

	require.Len(t, fixes, 1)
	assert.Contains(t, fixes[0], "- mutation-pr: no-such-base is not a commit or branch\n")
	assert.NotContains(t, fixes[0], "is cut")
}
