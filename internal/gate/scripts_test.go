package gate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// projectScript is the path of a script of the project, which the gate of the project runs as a step.
func projectScript(t *testing.T, name string) string {
	t.Helper()

	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", name))
	require.NoError(t, err)
	require.FileExists(t, script, "the project holds the script %s", name)

	return script
}

// scriptEnv is the environment of a step script: a fixed path, a home of its own, the temporary folder of the test run, and the given variables. A gate under
// the sandbox can write its own temporary folder and not /tmp, so the script must get TMPDIR.
func scriptEnv(t *testing.T, vars ...string) []string {
	t.Helper()

	return append([]string{"PATH=/usr/bin:/bin:/usr/local/bin", "HOME=" + t.TempDir(), "TMPDIR=" + os.TempDir()}, vars...)
}

// suiteScript is a suite that writes a JUnit report. Each file below tests/ is a test case. It passes when the code holds the word fixed or the file holds the word always.
// A file with the word skipped is a skipped case. A file with the word flaky is skipped until the code holds the word fixed. Each line "also <name>" of a file adds a passing case.
const suiteScript = `mkdir -p reports
{
  echo '<testsuites><testsuite>'
  echo '<testcase classname="a" name="TestOld"></testcase>'
  for f in tests/*; do
    [ -f "$f" ] || continue
    if grep -q skipped "$f" || { grep -q flaky "$f" && ! grep -q fixed code.txt; }; then
      echo "<testcase classname=\"a\" name=\"$(basename "$f")\"><skipped message=\"s\"/></testcase>"
    elif grep -q fixed code.txt || grep -q always "$f"; then
      echo "<testcase classname=\"a\" name=\"$(basename "$f")\"></testcase>"
    else
      echo "<testcase classname=\"a\" name=\"$(basename "$f")\"><failure message=\"f\">x</failure></testcase>"
    fi
    for extra in $(sed -n 's/^also //p' "$f"); do
      echo "<testcase classname=\"a\" name=\"$extra\"></testcase>"
    done
  done
  echo '</testsuite></testsuites>'
} > reports/j.xml
printf '%s\n' '{"Action":"output","Package":"p/a","Output":"PASS\n"}' '{"Action":"pass","Package":"p/a"}' '{"Action":"output","Package":"p/b","Output":"PASS\n"}' '{"Action":"pass","Package":"p/b"}' '{"Action":"skip","Package":"p/c"}' > reports/j.json
printf '%s\n' reports/j.json > reports/json-runs.txt
`

// runsList is the list of the runs of a suite, relative to the clone. The commands of the tests write it as make test does.
const runsList = "reports/json-runs.txt"

// ranToItsEnd is a command that writes the json of a suite that ran to its end, in the two packages p/a and p/b that have test files, and the list of its one run.
const ranToItsEnd = `mkdir -p reports; printf '%s\n' '{"Action":"output","Package":"p/a","Output":"PASS\n"}' '{"Action":"output","Package":"p/b","Output":"FAIL\n"}' > reports/j.json; printf '%s\n' reports/j.json > ` + runsList

// cutOff is a command that writes the json of a suite that stopped inside the package p/b (p/a ran to its end and p/b has no final line), and the list of its one run.
const cutOff = `mkdir -p reports; printf '%s\n' '{"Action":"output","Package":"p/a","Output":"PASS\n"}' '{"Action":"run","Package":"p/b","Test":"TestCut"}' > reports/j.json; printf '%s\n' reports/j.json > ` + runsList

// scriptRepo makes a repository with the suite and a code file on main, then a branch whose head adds the given test files and the given code. It returns the
// repository, which has the head checked out, and the tip of main.
func scriptRepo(t *testing.T, headCode string, tests map[string]string) (repo, tip string) {
	t.Helper()

	return scriptRepoOn(t, nil, headCode, tests)
}

// scriptRepoOn is scriptRepo with the test files baseTests on main already. A file of tests with the same name is a change of that file on the head.
func scriptRepoOn(t *testing.T, baseTests map[string]string, headCode string, tests map[string]string) (repo, tip string) {
	t.Helper()

	repo = t.TempDir()
	git := func(args ...string) string {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
		require.NoError(t, err, string(out))

		return strings.TrimSpace(string(out))
	}

	require.NoError(t, os.WriteFile(filepath.Join(repo, "suite.sh"), []byte(suiteScript), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "code.txt"), []byte("broken\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "tests"), 0o750))

	for name, text := range baseTests {
		require.NoError(t, os.WriteFile(filepath.Join(repo, "tests", name), []byte(text+"\n"), 0o600))
	}

	git("init", "-q", "-b", "main")
	git("add", "suite.sh", "code.txt")

	if len(baseTests) > 0 {
		git("add", "tests")
	}

	git("commit", "-q", "-m", "base")

	tip = git("rev-parse", "HEAD")

	git("checkout", "-q", "-b", "feature")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "code.txt"), []byte(headCode+"\n"), 0o600))

	for name, text := range tests {
		require.NoError(t, os.WriteFile(filepath.Join(repo, "tests", name), []byte(text+"\n"), 0o600))
	}

	git("add", "code.txt")

	if len(tests) > 0 {
		git("add", "tests")
	}

	git("commit", "-q", "-m", "head")

	return repo, tip
}

// newTestsStep runs the step script in the clone, after the suite wrote the report of the head. It returns the output and the exit code.
func newTestsStep(t *testing.T, repo, baseSHA string) (string, int) {
	t.Helper()

	writeHeadReport(t, repo)

	return runStepScript(t, repo, stepVars(baseSHA, "sh suite.sh", "reports/*.xml", "tests/*", t.TempDir())...)
}

// writeHeadReport runs the suite in the clone, which writes the report of the head.
func writeHeadReport(t *testing.T, repo string) {
	t.Helper()

	suite := exec.CommandContext(t.Context(), "sh", "suite.sh")
	suite.Dir = repo
	out, err := suite.CombinedOutput()
	require.NoError(t, err, string(out))
}

// stepVars are the variables of the step script, in the order that its header lists them.
func stepVars(baseSHA, command, report, paths, cache string) []string {
	return []string{"BEEHEST_BASE_SHA=" + baseSHA, "NEW_TESTS_COMMAND=" + command, "NEW_TESTS_REPORT=" + report, "NEW_TESTS_RUNS=" + runsList, "NEW_TESTS_PATHS=" + paths, "NEW_TESTS_CACHE=" + cache}
}

// runStepScript runs the step script in the clone with the given variables. It returns the output and the exit code.
func runStepScript(t *testing.T, repo string, vars ...string) (string, int) {
	t.Helper()

	step := exec.CommandContext(t.Context(), "sh", projectScript(t, "gate-new-tests.sh")) //nolint:gosec // the script under test
	step.Dir = repo
	step.Env = scriptEnv(t, vars...)

	out, err := step.CombinedOutput()
	if err == nil {
		return string(out), 0
	}

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit, string(out))

	return string(out), exit.ExitCode()
}

// The step script makes its work folder in TMPDIR. The suite runs below that folder, so its working folder shows where the script made it.
func TestNewTestsStep_TheWorkFolderIsMadeInTheTMPDIRThatTheStepGets(t *testing.T) {
	own, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("TMPDIR", own)

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	writeHeadReport(t, repo)

	seen := filepath.Join(t.TempDir(), "seen")
	out, code := runStepScript(t, repo, stepVars(tip, "pwd -P >> "+seen+"; sh suite.sh", "reports/*.xml", "tests/*", t.TempDir())...)
	require.Zero(t, code, out)

	folders, err := os.ReadFile(seen) //nolint:gosec // a file of the test
	require.NoError(t, err)

	ran := strings.Fields(string(folders))
	require.Len(t, ran, 2, "the suite ran on the merge base and in the revert run")

	for _, folder := range ran {
		require.True(t, strings.HasPrefix(folder, filepath.Join(own, "gate-new-tests.")), "the suite ran in %s, outside %s", folder, own)
	}
}

func TestNewTestsStep_ANewTestThatFailsOnTheBaseAndPassesOnTheHeadPasses(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	out, code := newTestsStep(t, repo, tip)

	require.Zero(t, code, out)
	require.Contains(t, out, "new a TestNew\n")
	require.Contains(t, out, "end new=1 failed=0 base_pass=0 not_run=0\n")
}

func TestNewTestsStep_ANewTestThatPassesOnTheBaseFailsTheStepAndIsNamed(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "broken", map[string]string{"TestNew": "always"})
	out, code := newTestsStep(t, repo, tip)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "base-pass a TestNew\n")
	require.Contains(t, out, "end new=1 failed=0 base_pass=1 not_run=0\n")
}

func TestNewTestsStep_ANewTestThatFailsOnTheHeadFailsTheStepAndIsNamed(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "broken", map[string]string{"TestNew": "check"})
	out, code := newTestsStep(t, repo, tip)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "failed fail a TestNew\n")
	require.Contains(t, out, "end new=1 failed=1 ")
}

func TestNewTestsStep_AHeadWithNoNewTestFailsTheStep(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", nil)
	out, code := newTestsStep(t, repo, tip)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "end new=0 failed=0 base_pass=0 not_run=0\n")
}

func TestNewTestsStep_AGateWithNoBaseRunsNoSuiteAndSkips(t *testing.T) {
	t.Parallel()

	repo, _ := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	out, code := newTestsStep(t, repo, "")

	require.Zero(t, code, out)
	require.Contains(t, out, "skip ")
}

func TestNewTestsStep_ASecondRunForTheSameMergeBaseReadsTheCachedBaseReport(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	count := filepath.Join(t.TempDir(), "runs")
	counting := "echo run >> " + count + "; sh suite.sh"
	cache := t.TempDir()

	suite := exec.CommandContext(t.Context(), "sh", "suite.sh")
	suite.Dir = repo
	out, err := suite.CombinedOutput()
	require.NoError(t, err, string(out))

	runs := func() int {
		step := exec.CommandContext(t.Context(), "sh", projectScript(t, "gate-new-tests.sh")) //nolint:gosec // the script under test
		step.Dir = repo
		step.Env = scriptEnv(t, stepVars(tip, counting, "reports/*.xml", "tests/*", cache)...)

		stepOut, stepErr := step.CombinedOutput()
		require.NoError(t, stepErr, string(stepOut))

		text, readErr := os.ReadFile(count) //nolint:gosec // a file of the test
		require.NoError(t, readErr)

		return strings.Count(string(text), "run")
	}

	require.Equal(t, 2, runs(), "the first run makes the base report and the revert run")
	require.Equal(t, 3, runs(), "the second run reads the cached base report and makes only the revert run")
}

// linesWith is the number of lines of the text that start with the prefix.
func linesWith(text, prefix string) int {
	count := 0

	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			count++
		}
	}

	return count
}

func TestNewTestsStep_EachKindOfLineIsCappedAtFiftyAndTheEndLineCountsEveryTest(t *testing.T) {
	t.Parallel()

	tests := map[string]string{}

	for i := range 60 {
		tests[fmt.Sprintf("TestPass%02d", i)] = "always"
		tests[fmt.Sprintf("TestFail%02d", i)] = "check"
	}

	repo, tip := scriptRepo(t, "broken", tests)
	out, code := newTestsStep(t, repo, tip)

	require.Equal(t, 1, code, out)
	require.Equal(t, 50, linesWith(out, "new a "), "the new lines are capped")
	require.Equal(t, 50, linesWith(out, "failed fail a "), "the failed lines are capped")
	require.Equal(t, 50, linesWith(out, "base-pass a "), "the base-pass lines are capped")
	require.Contains(t, out, "end new=120 failed=60 base_pass=60 not_run=0\n")
}

func TestNewTestsStep_ANewTestThatIsSkippedOnTheHeadFailsTheStepAndIsNamed(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "skipped"})
	out, code := newTestsStep(t, repo, tip)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "failed skipped a TestNew\n")
	require.Contains(t, out, "end new=1 failed=1 ")
}

func TestNewTestsStep_ANewTestThatIsSkippedOnTheBaseCountsAsPassingThereAndFailsTheStep(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "flaky"})
	out, code := newTestsStep(t, repo, tip)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "base-pass a TestNew\n")
	require.Contains(t, out, "end new=1 failed=0 base_pass=1 not_run=0\n")
}

func TestNewTestsStep_ATestFileThatTheHeadChangedIsCopiedOntoTheMergeBaseForTheRevertRun(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepoOn(t, map[string]string{"TestBase": "always"}, "broken", map[string]string{"TestBase": "always\nalso TestAdded"})
	out, code := newTestsStep(t, repo, tip)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "new a TestAdded\n")
	require.Contains(t, out, "base-pass a TestAdded\n", "the changed file reached the merge base, where the added test passes")
}

func TestNewTestsStep_AVariableThatIsNotSetStopsTheStepWithAnErrorThatNamesIt(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"NEW_TESTS_COMMAND", "NEW_TESTS_REPORT", "NEW_TESTS_PATHS", "NEW_TESTS_CACHE"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			vars := stepVars(tip, "sh suite.sh", "reports/*.xml", "tests/*", t.TempDir())

			for i, v := range vars {
				if strings.HasPrefix(v, name+"=") {
					vars[i] = name + "="
				}
			}

			out, code := runStepScript(t, repo, vars...)

			require.Equal(t, 1, code, out)
			require.True(t, strings.HasPrefix(out, "error "+name+" is not set"), out)
		})
	}
}

func TestNewTestsStep_AnotherSuiteCommandOrReportGlobForTheSameMergeBaseRunsTheBaseSuiteAgain(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, command, report string }{
		{name: "another_suite_command", command: " # another command", report: "reports/*.xml"},
		{name: "another_report_glob", command: "", report: "reports/j*.xml"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			writeHeadReport(t, repo)

			count, cache := filepath.Join(t.TempDir(), "runs"), t.TempDir()
			counting := "echo run >> " + count + "; sh suite.sh"

			out, code := runStepScript(t, repo, stepVars(tip, counting, "reports/*.xml", "tests/*", cache)...)
			require.Zero(t, code, out)

			out, code = runStepScript(t, repo, stepVars(tip, counting+c.command, c.report, "tests/*", cache)...)
			require.Zero(t, code, out)

			text, err := os.ReadFile(count) //nolint:gosec // a file of the test
			require.NoError(t, err)
			require.Equal(t, 4, strings.Count(string(text), "run"), "each run makes its own base report and its revert run")
		})
	}
}

func TestNewTestsStep_AnotherReaderForTheSameMergeBaseRunsTheBaseSuiteAgain(t *testing.T) {
	t.Parallel()

	for _, changed := range []string{"junit-names.sh", "json-complete.sh"} {
		t.Run(changed, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			writeHeadReport(t, repo)

			scripts := t.TempDir()

			for _, name := range []string{"gate-new-tests.sh", "junit-names.sh", "json-complete.sh"} {
				text, err := os.ReadFile(projectScript(t, name))
				require.NoError(t, err)
				require.NoError(t, exectest.Write(filepath.Join(scripts, name), string(text)))
			}

			count := filepath.Join(t.TempDir(), "runs")
			vars := stepVars(tip, "echo run >> "+count+"; sh suite.sh", "reports/*.xml", "tests/*", t.TempDir())
			run := func() {
				step := exec.CommandContext(t.Context(), "sh", filepath.Join(scripts, "gate-new-tests.sh")) //nolint:gosec // the script under test
				step.Dir = repo
				step.Env = scriptEnv(t, vars...)

				out, err := step.CombinedOutput()
				require.NoError(t, err, string(out))
			}

			run()

			reader := filepath.Join(scripts, changed)
			text, err := os.ReadFile(reader) //nolint:gosec // a file of the test
			require.NoError(t, err)
			require.NoError(t, exectest.Write(reader, string(text)+"# another reader\n"))

			run()

			runs, err := os.ReadFile(count) //nolint:gosec // a file of the test
			require.NoError(t, err)
			require.Equal(t, 4, strings.Count(string(runs), "run"), "the cache of one reader does not serve another: each run makes its own base report and its revert run")
		})
	}
}

func TestNewTestsStep_ASuiteThatFailsOnTheMergeBaseStillGivesItsReportToTheCompare(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	writeHeadReport(t, repo)

	cache := t.TempDir()
	out, code := runStepScript(t, repo, stepVars(tip, "sh suite.sh; exit 3", "reports/*.xml", "tests/*", cache)...)

	require.Zero(t, code, out)
	require.Contains(t, out, "new a TestNew\n")
	require.Contains(t, out, "end new=1 failed=0 base_pass=0 not_run=0\n")
	require.NotContains(t, out, "error ")

	kept, err := os.ReadDir(cache)
	require.NoError(t, err)
	require.Len(t, kept, 1, "the report of a red base suite is cached")
}

func TestNewTestsStep_AFinishedFailingBaseSuiteIsCached(t *testing.T) {
	t.Parallel()

	for name, command := range map[string]string{
		"make_gives_exit_2":    "sh suite.sh; " + ranToItsEnd + "; exit 2",
		"go_test_gives_exit_1": "sh suite.sh; " + ranToItsEnd + "; exit 1",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			writeHeadReport(t, repo)

			cache := t.TempDir()
			out, code := runStepScript(t, repo, stepVars(tip, command, "reports/*.xml", "tests/*", cache)...)

			require.Zero(t, code, out)
			require.Contains(t, out, "end new=1 failed=0 base_pass=0 not_run=0\n")

			kept, err := os.ReadDir(cache)
			require.NoError(t, err)
			require.Len(t, kept, 1, "a base suite with a failing test prints FAIL for its package, so it ran to its end and its report is cached")
		})
	}
}

func TestNewTestsStep_APackageWithNoTestFilesIsIgnored(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	writeHeadReport(t, repo)

	command := "sh suite.sh; " + ranToItsEnd + `; printf '%s\n' '{"Action":"skip","Package":"p/none"}' >> reports/j.json`
	out, code := runStepScript(t, repo, stepVars(tip, command, "reports/*.xml", "tests/*", t.TempDir())...)

	require.Zero(t, code, out)
	require.Contains(t, out, "end new=1 failed=0 base_pass=0 not_run=0\n", "p/none has only a skip event and no final line")
}

func TestNewTestsStep_ABaseSuiteThatCrashedLeavesNoCacheEntry(t *testing.T) {
	t.Parallel()

	// Each crash leaves the json of a suite that stopped inside p/b. The exit code is the one that the runner gives for it.
	cases := []struct{ name, crash string }{
		{name: "a_panic_or_os_exit_gives_exit_1", crash: cutOff + "; exit 1"},
		{name: "make_gives_exit_2", crash: cutOff + "; exit 2"},
		{name: "a_timeout_gives_exit_124", crash: cutOff + "; exit 124"},
		{name: "a_signal_kills_the_shell", crash: cutOff + "; kill -KILL $$"},
		{name: "the_last_test_crashes_after_a_full_junit_report", crash: "sh suite.sh; " + cutOff + "; exit 1"},
		{name: "a_package_that_did_not_finish_with_exit_0", crash: cutOff},
	}

	for _, c := range cases {
		crash := c.crash

		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			writeHeadReport(t, repo)

			// The first run crashes. A later run finishes.
			flag := filepath.Join(t.TempDir(), "crashed")
			partial := "mkdir -p reports; echo '<testsuite><testcase classname=\"a\" name=\"TestOld\"></testcase></testsuite>' > reports/j.xml"
			command := "if [ -e " + flag + " ]; then sh suite.sh; else touch " + flag + "; " + partial + "; " + crash + "; fi"

			cache := t.TempDir()
			vars := stepVars(tip, command, "reports/*.xml", "tests/*", cache)

			out, code := runStepScript(t, repo, vars...)

			require.Equal(t, 1, code, out)
			require.Contains(t, out, "error the base suite of "+tip+" did not run to its end (reports/j.json: no PASS or FAIL line for p/b), so its report is not kept", "the error names the merge base and the package")

			kept, err := os.ReadDir(cache)
			require.NoError(t, err)
			require.Empty(t, kept, "a base suite that did not run to its end leaves no cache entry")

			out, code = runStepScript(t, repo, vars...)

			require.Zero(t, code, out)
			require.Contains(t, out, "end new=1 failed=0 base_pass=0 not_run=0\n")

			kept, err = os.ReadDir(cache)
			require.NoError(t, err)
			require.Len(t, kept, 1, "the next gate runs the base suite again and caches its finished report")
		})
	}
}

func TestNewTestsStep_ABaseReportThatCannotBeUsedIsAnErrorAndLeavesNothingInTheCache(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"a_suite_that_writes_no_report":  "true",
		"a_report_with_no_test_case":     "mkdir -p reports; echo '<testsuite></testsuite>' > reports/j.xml",
		"a_report_that_holds_a_tab_name": "mkdir -p reports; printf '<testsuite><testcase classname=\"a\" name=\"T\tx\"></testcase></testsuite>' > reports/j.xml",
	}

	for name, command := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			writeHeadReport(t, repo)

			cache := t.TempDir()
			out, code := runStepScript(t, repo, stepVars(tip, ranToItsEnd+"; "+command, "reports/*.xml", "tests/*", cache)...)

			require.Equal(t, 1, code, out)
			require.True(t, strings.HasPrefix(out, "error the base report"), out)

			kept, err := os.ReadDir(cache)
			require.NoError(t, err)
			require.Empty(t, kept)
		})
	}
}

func TestNewTestsStep_ARevertRunThatCrashedIsAnError(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, crash string }{
		{name: "a_panic_or_os_exit_gives_exit_1", crash: "sh suite.sh; " + cutOff + "; exit 1"},
		{name: "make_gives_exit_2", crash: "sh suite.sh; " + cutOff + "; exit 2"},
		{name: "a_signal_kills_the_shell", crash: "sh suite.sh; " + cutOff + "; kill -KILL $$"},
	}

	for _, c := range cases {
		crash := c.crash

		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			writeHeadReport(t, repo)

			// The base run finishes. The revert run, which runs in a folder named revert, crashes after the report of the new test.
			command := "case $PWD in */revert) " + crash + " ;; *) sh suite.sh ;; esac"
			cache := t.TempDir()

			out, code := runStepScript(t, repo, stepVars(tip, command, "reports/*.xml", "tests/*", cache)...)

			require.Equal(t, 1, code, out)
			require.Contains(t, out, "error the revert run on "+tip+" did not run to its end (reports/j.json: no PASS or FAIL line for p/b)")
			require.NotContains(t, out, "end new=", "a crashed revert run gives no verdict")

			kept, err := os.ReadDir(cache)
			require.NoError(t, err)
			require.Len(t, kept, 1, "the base report of the finished base run stays in the cache")
		})
	}
}

func TestNewTestsStep_ABaseSuiteWithNoJSONIsAnError(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, command, why string }{
		{name: "the_list_names_a_file_that_was_never_written", command: "sh suite.sh; printf '%s\\n' reports/never.json > " + runsList, why: "reports/never.json: no json file"},
		{name: "the_list_is_empty", command: "sh suite.sh; : > " + runsList, why: "no list of runs in " + runsList},
		{name: "the_file_is_empty", command: "sh suite.sh; : > reports/j.json", why: "reports/j.json: no package in the json"},
		{name: "the_only_package_has_no_test_files", command: `sh suite.sh; printf '%s\n' '{"Action":"skip","Package":"p/c"}' > reports/j.json`, why: "reports/j.json: no package ran to its end"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			writeHeadReport(t, repo)

			cache := t.TempDir()

			out, code := runStepScript(t, repo, stepVars(tip, c.command, "reports/*.xml", "tests/*", cache)...)

			require.Equal(t, 1, code, out)
			require.Contains(t, out, "error the base suite of "+tip+" did not run to its end ("+c.why+"), so its report is not kept")

			kept, err := os.ReadDir(cache)
			require.NoError(t, err)
			require.Empty(t, kept)
		})
	}
}

func TestNewTestsStep_AMergeBaseThatWroteNoListIsAnErrorThatSaysToRebase(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	writeHeadReport(t, repo)

	// The merge base is older than the check: its suite writes the json and the JUnit report, and no list. The head writes the list.
	command := "sh suite.sh; case $PWD in */base) mv " + runsList + " reports/old-name.txt ;; esac"
	cache := t.TempDir()

	out, code := runStepScript(t, repo, stepVars(tip, command, "reports/*.xml", "tests/*", cache)...)

	require.Equal(t, 1, code, out)
	require.Equal(t, "error the suite of the merge base "+tip+" wrote no list of its runs in "+runsList+". The merge base is older than the check. Rebase the branch onto "+tip+"\n", out)

	kept, err := os.ReadDir(cache)
	require.NoError(t, err)
	require.Empty(t, kept, "a merge base with no list leaves no cache entry, and no fallback reads its json or its exit code")
}

func TestNewTestsStep_AChangeOfTheRunsListIsNotServedFromTheCache(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	writeHeadReport(t, repo)

	count, cache := filepath.Join(t.TempDir(), "runs"), t.TempDir()
	counting := "echo run >> " + count + "; sh suite.sh; cp " + runsList + " reports/other-runs.txt"

	out, code := runStepScript(t, repo, stepVars(tip, counting, "reports/*.xml", "tests/*", cache)...)
	require.Zero(t, code, out)

	vars := append(stepVars(tip, counting, "reports/*.xml", "tests/*", cache), "NEW_TESTS_RUNS=reports/other-runs.txt")
	out, code = runStepScript(t, repo, vars...)
	require.Zero(t, code, out)

	text, err := os.ReadFile(count) //nolint:gosec // a file of the test
	require.NoError(t, err)
	require.Equal(t, 4, strings.Count(string(text), "run"), "another list is another base result: each run makes its own base report and its revert run")
}

func TestJUnitNames_ATestCaseThatTwoReportFilesHoldIsOneLine(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	xml := `<testsuite><testcase classname="a" name="TestSame"></testcase></testsuite>`

	require.NoError(t, os.WriteFile(filepath.Join(dir, "one.xml"), []byte(xml), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "two.xml"), []byte(xml), 0o600))

	out, err := exec.CommandContext(t.Context(), "sh", projectScript(t, "junit-names.sh"), dir).Output() //nolint:gosec // the script under test

	require.NoError(t, err)
	require.Equal(t, "a\tTestSame\tpass\n", string(out))
}

func TestJUnitNames_ATestCaseThatTwoReportFilesHoldWithTwoStatesIsOneLineWithTheWorstState(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, one, two, want string }{
		{name: "pass_and_fail_is_fail", one: `<testcase classname="a" name="T"></testcase>`, two: `<testcase classname="a" name="T"><failure/></testcase>`, want: "fail"},
		{name: "pass_and_skipped_is_skipped", one: `<testcase classname="a" name="T"></testcase>`, two: `<testcase classname="a" name="T"><skipped/></testcase>`, want: "skipped"},
		{name: "skipped_and_fail_is_fail", one: `<testcase classname="a" name="T"><failure/></testcase>`, two: `<testcase classname="a" name="T"><skipped/></testcase>`, want: "fail"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			require.NoError(t, os.WriteFile(filepath.Join(dir, "one.xml"), []byte("<testsuite>"+c.one+`<testcase classname="b" name="U"></testcase></testsuite>`), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "two.xml"), []byte("<testsuite>"+c.two+"</testsuite>"), 0o600))

			out, err := exec.CommandContext(t.Context(), "sh", projectScript(t, "junit-names.sh"), dir).Output() //nolint:gosec // the script under test

			require.NoError(t, err)
			require.Equal(t, "a\tT\t"+c.want+"\nb\tU\tpass\n", string(out))
		})
	}
}

func TestJUnitNames_EveryTestCaseIsOneSortedLineOfClassNameAndState(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	xml := `<testsuites><testsuite>` +
		`<testcase classname="b" name="TestB"></testcase>` +
		`<testcase classname="a" name="TestSkip"><skipped message="s"/></testcase>` +
		`<testcase classname="a" name="TestFail"><failure message="f">x</failure></testcase>` +
		`<testcase classname="a" name="TestError"><error type="e"/></testcase>` +
		`<testcase classname="a" name="TestSelf" time="0"/>` +
		`</testsuite></testsuites>`

	require.NoError(t, os.WriteFile(filepath.Join(dir, "j.xml"), []byte(xml), 0o600))

	out, err := exec.CommandContext(t.Context(), "sh", projectScript(t, "junit-names.sh"), dir).Output() //nolint:gosec // the script under test

	require.NoError(t, err)
	require.Equal(t, "a\tTestError\tfail\na\tTestFail\tfail\na\tTestSelf\tpass\na\tTestSkip\tskipped\nb\tTestB\tpass\n", string(out))
}

func TestJUnitNames_ATestNameWithATabGivesExitCodeThreeAndAnErrorLine(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(dir, "j.xml"), []byte("<testsuite><testcase classname=\"a\" name=\"T\tx\"></testcase></testsuite>\n"), 0o600))

	out, err := exec.CommandContext(t.Context(), "sh", projectScript(t, "junit-names.sh"), dir).Output() //nolint:gosec // the script under test

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit)
	require.Equal(t, 3, exit.ExitCode())
	require.True(t, strings.HasPrefix(string(out), "error "), string(out))
}

func TestJUnitNames_AFolderWithNoReportFileGivesExitCodeTwo(t *testing.T) {
	t.Parallel()

	out, err := exec.CommandContext(t.Context(), "sh", projectScript(t, "junit-names.sh"), t.TempDir()).Output() //nolint:gosec // the script under test

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit)
	require.Equal(t, 2, exit.ExitCode())
	require.True(t, strings.HasPrefix(string(out), "error "), string(out))
}
