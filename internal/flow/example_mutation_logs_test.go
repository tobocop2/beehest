package flow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/mutation"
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
		// The lilbee rows are logs of make mutation-pr of lilbee at bedf62b2, run on a probe branch with one edit of one small module each.
		"lilbee-na":            true,
		"lilbee-nocand":        true,
		"lilbee-pass-tokenize": true,
		"lilbee-pass-idf":      true,
		"lilbee-lived":         false,
		"lilbee-toolerr":       false,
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
			// At the recorded exit code 0 this run is the one above, so it is made only for a log that recorded another exit code.
			if code != 0 {
				assert.NotEmpty(t, mutationFixes(t, CommandOutput{Stdout: log, RC: code}), "a recorded exit code that is not 0 is never a pass")
			}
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
		"a counts line has a sixth word":               "mutation-pr: applied=1 killed=1 lived=0 timed_out=0 extra\n" + end,
		"a counts line has a signed number":            "mutation-pr: applied=+1 killed=1 lived=0 timed_out=0\n" + end,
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
		"a counts line with lived=0":                       wholeCleanLog,
		"a counts line with killed=5":                      "mutation-pr: applied=1 killed=5 lived=0 timed_out=0\nmutation-pr: end count=0 printed=0\n",
		"a counts line of nine digits":                     "mutation-pr: applied=999999999 killed=999999999 lived=0 timed_out=0\nmutation-pr: end count=0 printed=0\n",
		"not applicable":                                   "mutation-pr: not applicable: no source change\nmutation-pr: end count=0 printed=0\n",
		"no candidate":                                     "mutation-pr: no candidate: nothing to mutate\nmutation-pr: end count=0 printed=0\n",
		"noise before and after the lines":                 "tool noise\nmutation-pr: not applicable: x\nmore noise\nmutation-pr: end count=0 printed=0\ntrailing noise\n",
		"a note with the prefix inside it follows the end": "mutation-pr: no candidate: x\nmutation-pr: end count=0 printed=0\nsee mutation-pr: lived a.go:1 X\n",
		"a no-break space starts each line":                "\u00a0mutation-pr: no candidate: x\n\u00a0mutation-pr: end count=0 printed=0\n",
		"indented lines and CRLF line ends":                "  mutation-pr: no candidate: x\r\n\tmutation-pr: end count=0 printed=0\r\n",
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

func TestReviewFix_ACutLogThatExitsWithAnotherCodeThanZeroGivesItsLastLinesInOneFinding(t *testing.T) {
	t.Parallel()

	log, code := fixtureLog(t, "target-toolerr")
	fixes := mutationFixes(t, CommandOutput{Stdout: log, RC: code})

	require.Len(t, fixes, 1)
	assert.Contains(t, fixes[0], "- The mutation command exited with code "+strconv.Itoa(code)+" and printed no finding.")
	assert.Contains(t, fixes[0], "\n  mutation-pr: no-such-base is not a commit or branch\n", "the line belongs to the finding above it")
	assert.NotContains(t, fixes[0], "is cut")
}

// fixtureCounts is the table of the numbers that the step line shows for each fixture. A fixture whose log is cut, holds no counts line, or is the log of a tool error shows none.
func fixtureCounts() map[string]*mutation.Counts {
	return map[string]*mutation.Counts{
		"mutmut-bare":     nil,
		"mutmut-toolerr":  nil,
		"target-toolerr":  nil,
		"target-cut":      nil,
		"target-lived":    {Applied: 8, Killed: 4, Lived: 2, TimedOut: 2},
		"target-pass":     {Applied: 8, Killed: 6, Lived: 0, TimedOut: 2},
		"target-na":       nil,
		"gremlins-pass":   {Applied: 2, Killed: 2, Lived: 0, TimedOut: 0},
		"gremlins-nocand": nil,

		"lilbee-na":            nil,
		"lilbee-nocand":        nil,
		"lilbee-pass-tokenize": {Applied: 4, Killed: 4, Lived: 0, TimedOut: 0},
		"lilbee-pass-idf":      {Applied: 32, Killed: 32, Lived: 0, TimedOut: 0},
		"lilbee-lived":         {Applied: 7, Killed: 5, Lived: 2, TimedOut: 0},
		"lilbee-toolerr":       nil,
	}
}

func TestMutationLogs_TheStepLineShowsTheFourNumbersOfEachFixtureThatCarriesThemAndNoOtherFixture(t *testing.T) {
	t.Parallel()

	want := fixtureCounts()

	for name := range fixturePasses() {
		_, hasRow := want[name]
		assert.True(t, hasRow, "%s: a fixture with no row in the table of the numbers is a case that the step line is not held to", name)
	}

	for name, counts := range want {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			log, code := fixtureLog(t, name)

			assert.Equal(t, counts, numbersOf(t, commandLine(t, CommandOutput{Stdout: log, RC: code})))
		})
	}
}

func TestMutationLogs_TheStepLineReaderNeverCallsALogWholeThatTheStepCallsCut(t *testing.T) {
	t.Parallel()

	logs := map[string]string{}
	for name, log := range cutLogs() {
		logs[name] = log
	}

	// A fixture that passes is run through the step by the test above, which asserts that the step gives no finding at all, so no finding says the log is cut.
	// Each log run here costs one whole pipeline, so only the fixtures that do not pass are run again.
	for name, passes := range fixturePasses() {
		if !passes {
			logs[name], _ = fixtureLog(t, name)
		}
	}

	for name, log := range logs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, shown := mutation.ReadCounts(log)
			if !shown {
				return
			}

			for _, fix := range mutationFixes(t, CommandOutput{Stdout: log}) {
				assert.NotContains(t, fix, "is cut", "the step line shows numbers of a log that the step refuses as cut")
			}
		})
	}

	for name, log := range cutLogs() {
		_, shown := mutation.ReadCounts(log)
		assert.False(t, shown, "%s: a cut log shows no numbers", name)
	}
}

func TestLilbeeTarget_ANotApplicableAndANoCandidateRunPassAndShowNoNumbers(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"lilbee-na", "lilbee-nocand"} {
		log, code := fixtureLog(t, name)

		assert.Zero(t, code, name)
		assert.Empty(t, mutationFixes(t, CommandOutput{Stdout: log, RC: code}), "%s: the target decided the result, and the step passes it", name)
		assert.Nil(t, numbersOf(t, commandLine(t, CommandOutput{Stdout: log, RC: code})), name)
	}
}

func TestLilbeeTarget_AMutantThatIsAppliedAndKilledPassesAndTheStepLineShowsLivedZero(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"lilbee-pass-tokenize", "lilbee-pass-idf"} {
		log, code := fixtureLog(t, name)
		line := commandLine(t, CommandOutput{Stdout: log, RC: code})

		assert.Empty(t, mutationFixes(t, CommandOutput{Stdout: log, RC: code}), name)
		require.NotNil(t, numbersOf(t, line), name)
		assert.Positive(t, numbersOf(t, line).Applied, name)
		assert.Zero(t, numbersOf(t, line).Lived, name)

		data, err := json.Marshal(line)
		require.NoError(t, err)
		assert.Contains(t, string(data), `"lived":0`, "%s: the status JSON shows lived=0 in the fields of the mutation step", name)
	}
}

func TestLilbeeTarget_ALivedMutantGivesTheFixLaneOneFindingForEachMutantThatNamesTheFileTheLineAndTheMutator(t *testing.T) {
	t.Parallel()

	log, code := fixtureLog(t, "lilbee-lived")

	assert.NotZero(t, code)

	var findings []string

	for _, line := range strings.Split(log, "\n") {
		if text, found := strings.CutPrefix(line, "finding: "); found {
			findings = append(findings, text)
		}
	}

	require.Len(t, findings, 2, "the log of the target holds one finding line for each lived mutant")

	fixes := mutationFixes(t, CommandOutput{Stdout: log, RC: code})

	require.Len(t, fixes, 1, "one fix for the failed run")

	for _, finding := range findings {
		assert.Regexp(t, `^\S+:[0-9]+: a mutant lived: [A-Z_]+$`, finding, "the finding names the file, the line and the mutator")
		assert.Equal(t, 1, strings.Count(fixes[0], "\n- "+finding), "one finding in the fix for %s", finding)
	}

	assert.Equal(t, len(findings), strings.Count(fixes[0], "a mutant lived"), "no other finding")
	assert.Equal(t, len(findings), numbersOf(t, commandLine(t, CommandOutput{Stdout: log, RC: code})).Lived)
}

func TestLilbeeTarget_AToolErrorAndAZeroAppliedRunFailTheStep(t *testing.T) {
	t.Parallel()

	toolError, code := fixtureLog(t, "lilbee-toolerr")
	zero := "mutation-pr: error: no mutant ran for 1 selected function(s)\n"

	for name, log := range map[string]string{"a tool error of the target": toolError, "zero applied on a diff that holds a candidate": zero} {
		fixes := mutationFixes(t, CommandOutput{Stdout: log, RC: code})

		require.Len(t, fixes, 1, name)
		assert.Contains(t, fixes[0], "mutation-pr: error: ", "%s: the finding is the error line of the target", name)
		assert.Nil(t, numbersOf(t, commandLine(t, CommandOutput{Stdout: log, RC: code})), name)
	}
}
