package gate

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// buildFailedRun is a command that writes the run of a suite whose package did not build: a json file with the fail event that carries FailedBuild and no final line,
// a JUnit report with the old test only, and the list of its one run.
const buildFailedRun = `mkdir -p reports; printf '%s\n' '{"Action":"output","Package":"p/a","Output":"FAIL\tp/a [build failed]\n"}' '{"Action":"fail","Package":"p/a","FailedBuild":"p/a [p/a.test]"}' > reports/j.json; printf '%s\n' reports/j.json > ` + runsList + `; printf '%s' '<testsuites><testsuite><testcase classname="a" name="TestOld"></testcase></testsuite></testsuites>' > reports/j.xml`

// completeVars are the variables of the step for a runner with no go test -json file: NEW_TESTS_COMPLETE in place of NEW_TESTS_RUNS.
func completeVars(baseSHA, command, complete, cache string) []string {
	vars := stepVars(baseSHA, command, "reports/*.xml", "tests/*", cache)

	for i, v := range vars {
		if strings.HasPrefix(v, "NEW_TESTS_RUNS=") {
			vars[i] = "NEW_TESTS_COMPLETE=" + complete
		}
	}

	return vars
}

// countingSuite is a suite command that appends one line to a file in a folder of the test each time it starts. It returns the command and a function that counts the runs.
func countingSuite(t *testing.T) (command string, runs func() int) {
	t.Helper()

	count := filepath.Join(t.TempDir(), "runs")

	return "echo run >> " + count + "; sh suite.sh", func() int {
		text, err := os.ReadFile(count) //nolint:gosec // a file of the test
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}

		require.NoError(t, err)

		return strings.Count(string(text), "run")
	}
}

func TestNewTestsStep_ANewTestThatDoesNotBuildOnTheMergeBaseIsRedAndNamedNotRun(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	writeHeadReport(t, repo)

	// The base suite finishes. The revert run, which runs in a folder named revert, finds a package that does not build, so the new test has no case.
	command := "case $PWD in */revert) " + buildFailedRun + " ;; *) sh suite.sh ;; esac"

	out, code := runStepScript(t, repo, stepVars(tip, command, "reports/*.xml", "tests/*", t.TempDir())...)

	require.Zero(t, code, out)
	require.Contains(t, out, "new a TestNew\n")
	require.Contains(t, out, "not-run a TestNew\n")
	require.NotContains(t, out, "base-pass")
	require.Contains(t, out, "end new=1 failed=0 base_pass=0 not_run=1\n")
}

func TestNewTestsStep_ANewTestThatHasACaseOnTheMergeBaseIsNeverNamedNotRun(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestRed": "check", "TestGuard": "always"})
	out, code := newTestsStep(t, repo, tip)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "base-pass a TestGuard\n")
	require.NotContains(t, out, "not-run")
	require.Contains(t, out, "end new=2 failed=0 base_pass=1 not_run=0\n")
}

func TestNewTestsStep_TheNotRunLinesAreCappedAtFiftyAndTheEndLineCountsEveryTest(t *testing.T) {
	t.Parallel()

	tests := map[string]string{}

	for i := range 60 {
		tests[fmt.Sprintf("TestNew%02d", i)] = "check"
	}

	repo, tip := scriptRepo(t, "fixed", tests)
	writeHeadReport(t, repo)

	command := "case $PWD in */revert) " + buildFailedRun + " ;; *) sh suite.sh ;; esac"

	out, code := runStepScript(t, repo, stepVars(tip, command, "reports/*.xml", "tests/*", t.TempDir())...)

	require.Zero(t, code, out)
	require.Equal(t, 50, linesWith(out, "not-run a "), "the not-run lines are capped")
	require.Contains(t, out, "end new=60 failed=0 base_pass=0 not_run=60\n")
}

func TestNewTestsStep_ABaseSuiteThatDoesNotBuildIsStillAnError(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	writeHeadReport(t, repo)

	// The allowance for a package whose build failed covers the revert run only: the merge base itself must build.
	command := "case $PWD in */base) " + buildFailedRun + " ;; *) sh suite.sh ;; esac"
	cache := t.TempDir()

	out, code := runStepScript(t, repo, stepVars(tip, command, "reports/*.xml", "tests/*", cache)...)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "error the base suite of "+tip+" did not run to its end (reports/j.json: no package ran to its end), so its report is not kept")
	require.NotContains(t, out, "end new=")

	kept, err := os.ReadDir(cache)
	require.NoError(t, err)
	require.Empty(t, kept)
}

func TestNewTestsStep_AHeadThatChangesOnlyExemptPathsSkipsAndRunsNoSuite(t *testing.T) {
	t.Parallel()

	// The head changes code.txt and adds a file below tests/. Both match the exempt globs.
	repo, tip := scriptRepo(t, "fixed", map[string]string{"notes.md": "text"})
	command, runs := countingSuite(t)

	out, code := runStepScript(t, repo, append(stepVars(tip, command, "reports/*.xml", "tests/*", t.TempDir()), "NEW_TESTS_EXEMPT=code.txt tests/*")...)

	require.Zero(t, code, out)
	require.Equal(t, "skip the head changes only exempt paths, so it needs no new test\n", out)
	require.Zero(t, runs(), "the step ran no suite, neither on the merge base nor in the revert run")
}

func TestNewTestsStep_AHeadThatChangesAPathOutsideTheExemptGlobsAndAddsNoTestIsRefused(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, exempt string }{
		{name: "the_exempt_list_names_one_changed_path_only", exempt: "code.txt"},
		{name: "a_star_does_not_cross_a_slash", exempt: "*"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// The head changes code.txt and a test file of the base in place: a path outside the globs, and no new test.
			repo, tip := scriptRepoOn(t, map[string]string{"TestBase": "always"}, "fixed", map[string]string{"TestBase": "always\n# changed"})
			writeHeadReport(t, repo)

			out, code := runStepScript(t, repo, append(stepVars(tip, "sh suite.sh", "reports/*.xml", "tests/*", t.TempDir()), "NEW_TESTS_EXEMPT="+c.exempt)...)

			require.Equal(t, 1, code, out)
			require.NotContains(t, out, "skip ")
			require.Contains(t, out, "end new=0 failed=0 base_pass=0 not_run=0\n")
		})
	}
}

func TestNewTestsStep_AHeadThatChangesNothingIsNotSkippedByTheExemptGlobs(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	git := func(args ...string) {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
		require.NoError(t, err, string(out))
	}

	git("checkout", "-q", "main")
	git("checkout", "-q", "-b", "same")
	writeHeadReport(t, repo)

	out, code := runStepScript(t, repo, append(stepVars(tip, "sh suite.sh", "reports/*.xml", "tests/*", t.TempDir()), "NEW_TESTS_EXEMPT=*")...)

	require.Equal(t, 1, code, out)
	require.NotContains(t, out, "skip ")
	require.Contains(t, out, "end new=0 ")
}

func TestNewTestsStep_ACompletenessCommandJudgesTheRunInPlaceOfTheRunsList(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	writeHeadReport(t, repo)

	// The suite moves its list away, so a judge that read the list would call every run a crash. NEW_TESTS_COMPLETE needs none.
	command := "sh suite.sh; mv " + runsList + " reports/unused.txt"

	out, code := runStepScript(t, repo, completeVars(tip, command, "test -s reports/j.xml", t.TempDir())...)

	require.Zero(t, code, out)
	require.Contains(t, out, "end new=1 failed=0 base_pass=0 not_run=0\n")
}

func TestNewTestsStep_ACompletenessCommandThatFailsIsAnErrorOnTheBaseSuiteAndOnTheRevertRun(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, folder, want string }{
		{name: "base_suite", folder: "base", want: "error the base suite of %s did not run to its end (the command in NEW_TESTS_COMPLETE exited with 1), so its report is not kept"},
		{name: "revert_run", folder: "revert", want: "error the revert run on %s did not run to its end (the command in NEW_TESTS_COMPLETE exited with 1), so a test that it cut off is not a pass on the merge base"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			writeHeadReport(t, repo)

			complete := "case $PWD in */" + c.folder + ") exit 1 ;; esac"

			out, code := runStepScript(t, repo, completeVars(tip, "sh suite.sh", complete, t.TempDir())...)

			require.Equal(t, 1, code, out)
			require.Contains(t, out, fmt.Sprintf(c.want, tip))
			require.NotContains(t, out, "end new=", "a run that did not end gives no verdict")
		})
	}
}

func TestNewTestsStep_AHeadWithNoNewTestGivesTheEndLineAndNothingElse(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", nil)
	out, code := newTestsStep(t, repo, tip)

	require.Equal(t, 1, code, out)
	require.Equal(t, "end new=0 failed=0 base_pass=0 not_run=0\n", out, "no stray line from a list file that the step never wrote")
}

func TestNewTestsStep_AnotherCompletenessCommandForTheSameMergeBaseRunsTheBaseSuiteAgain(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
	writeHeadReport(t, repo)

	cache := t.TempDir()

	out, code := runStepScript(t, repo, completeVars(tip, "sh suite.sh", "true", cache)...)
	require.Zero(t, code, out)

	// The same suite command, report glob and merge base, with a command that the base folder fails: a base report kept under the first command must not serve it.
	out, code = runStepScript(t, repo, completeVars(tip, "sh suite.sh", "case $PWD in */base) exit 1 ;; esac", cache)...)

	require.Equal(t, 1, code, out)
	require.Contains(t, out, "error the base suite of "+tip+" did not run to its end")
}

func TestNewTestsStep_NeitherOrBothCompletenessVariablesIsOneErrorLineThatNamesBothAndRunsNoSuite(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		vars func(tip, command, cache string) []string
	}{
		{name: "neither", vars: func(tip, command, cache string) []string {
			return completeVars(tip, command, "", cache)
		}},
		{name: "both", vars: func(tip, command, cache string) []string {
			return append(stepVars(tip, command, "reports/*.xml", "tests/*", cache), "NEW_TESTS_COMPLETE=true")
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"TestNew": "check"})
			command, runs := countingSuite(t)

			out, code := runStepScript(t, repo, c.vars(tip, command, t.TempDir())...)

			require.Equal(t, 1, code, out)
			require.Equal(t, 1, strings.Count(out, "\n"), "one line: "+out)
			require.True(t, strings.HasPrefix(out, "error "), out)
			require.Contains(t, out, "NEW_TESTS_RUNS")
			require.Contains(t, out, "NEW_TESTS_COMPLETE")
			require.Zero(t, runs(), "the step ran no suite")
		})
	}
}

func TestNewTestsStep_ADeletedTestIsNeitherNewNorNamed(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepoOn(t, map[string]string{"TestGone": "always"}, "fixed", map[string]string{"TestNew": "check"})

	for _, args := range [][]string{{"rm", "-q", "tests/TestGone"}, {"commit", "-q", "-m", "delete a test"}} {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
		require.NoError(t, err, string(out))
	}

	out, code := newTestsStep(t, repo, tip)

	require.Zero(t, code, out)
	require.Contains(t, out, "new a TestNew\n")
	require.NotContains(t, out, "TestGone")
	require.Contains(t, out, "end new=1 failed=0 base_pass=0 not_run=0\n")
}

func TestNewTestsStep_ACodeFileRenamedIntoAnExemptPathIsNotSkipped(t *testing.T) {
	t.Parallel()

	repo, tip := scriptRepo(t, "fixed", nil)

	for _, args := range [][]string{{"mv", "code.txt", "code.md"}, {"commit", "-q", "-m", "rename"}} {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
		require.NoError(t, err, string(out))
	}

	writeHeadReport(t, repo)

	out, code := runStepScript(t, repo, append(stepVars(tip, "sh suite.sh", "reports/*.xml", "tests/*", t.TempDir()), "NEW_TESTS_EXEMPT=*.md")...)

	// The base path code.txt is not exempt: a rename that lists only the new name would hide it.
	require.Equal(t, 1, code, out)
	require.NotContains(t, out, "skip ")
	require.Contains(t, out, "end new=0 ")
}

func TestNewTestsStep_AFailingListOfTheChangedPathsIsAnErrorForEachOfTheTwoCalls(t *testing.T) {
	t.Parallel()

	realGit, err := exec.LookPath("git")
	require.NoError(t, err)

	for _, failing := range []string{"1", "2"} {
		t.Run("call_"+failing, func(t *testing.T) {
			t.Parallel()

			repo, tip := scriptRepo(t, "fixed", map[string]string{"notes.md": "text"})

			// A git that fails the failing-th listing of the changed paths of the exempt check, and runs every other call.
			bin := t.TempDir()
			count := filepath.Join(t.TempDir(), "calls")
			fake := "#!/bin/sh\ncase \" $* \" in *\" diff --name-only --no-renames \"*)\n\techo x >> " + count + "\n\t[ \"$(wc -l < " + count + ")\" -ne " + failing + " ] || exit 1\n\t;;\nesac\nexec " + realGit + " \"$@\"\n"
			require.NoError(t, exectest.Write(filepath.Join(bin, "git"), fake))

			out, code := runStepScript(t, repo, append(stepVars(tip, "sh suite.sh", "reports/*.xml", "tests/*", t.TempDir()), "NEW_TESTS_EXEMPT=*", "PATH="+bin+":/usr/bin:/bin")...)

			require.Equal(t, 1, code, out)
			require.Equal(t, "error the paths that the head changes cannot be listed\n", out)
		})
	}
}

// pyExt is the extension of the files that the pytest cases write.
const pyExt = ".p" + "y"

// pytestRepo makes a repository with a module and one test on main, then a branch whose head changes the module and adds the given test file. It returns the repository at the head and the tip of main.
func pytestRepo(t *testing.T, newTest string) (repo, tip string) {
	t.Helper()

	repo = t.TempDir()
	git := func(args ...string) string {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
		require.NoError(t, err, string(out))

		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(text), 0o600))
	}

	require.NoError(t, os.MkdirAll(filepath.Join(repo, "tests"), 0o750))
	write("lib"+pyExt, "def value():\n    return 1\n")
	write("tests/test_old"+pyExt, "def test_old():\n    assert True\n")
	git("init", "-q", "-b", "main")
	git("add", "lib"+pyExt, "tests")
	git("commit", "-q", "-m", "base")

	tip = git("rev-parse", "HEAD")

	git("checkout", "-q", "-b", "feature")
	write("lib"+pyExt, "def value():\n    return 2\n")
	write("tests/test_new"+pyExt, newTest)
	git("add", "lib"+pyExt, "tests")
	git("commit", "-q", "-m", "head")

	return repo, tip
}

func TestNewTestsStep_ANewPytestTestIsJudgedAtTheMergeBaseThroughACompletenessCommand(t *testing.T) {
	t.Parallel()

	probe := exec.CommandContext(t.Context(), "python3", "-c", "import pytest")
	probe.Env = scriptEnv(t)

	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("pytest is not installed for python3: %s", out)
	}

	cases := []struct {
		name, test string
		code       int
		want       string
	}{
		{name: "a_test_that_fails_on_the_merge_base_passes", test: "from lib import value\n\n\ndef test_new():\n    assert value() == 2\n", code: 0, want: "end new=1 failed=0 base_pass=0 not_run=0\n"},
		{name: "a_test_that_passes_on_the_merge_base_is_refused", test: "from lib import value\n\n\ndef test_new():\n    assert value() > 0\n", code: 1, want: "base-pass tests.test_new test_new\n"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			repo, tip := pytestRepo(t, c.test)
			suite := "python3 -m pytest -q -p no:cacheprovider --junitxml=reports/junit.xml tests; true"

			head := exec.CommandContext(t.Context(), "sh", "-c", suite)
			head.Dir = repo
			head.Env = scriptEnv(t)
			out, err := head.CombinedOutput()
			require.NoError(t, err, string(out))

			vars := []string{"BEEHEST_BASE_SHA=" + tip, "NEW_TESTS_COMMAND=" + suite, "NEW_TESTS_REPORT=reports/junit.xml", "NEW_TESTS_COMPLETE=test -s reports/junit.xml", "NEW_TESTS_PATHS=tests/*" + pyExt, "NEW_TESTS_CACHE=" + t.TempDir()}
			got, code := runStepScript(t, repo, vars...)

			require.Equal(t, c.code, code, got)
			require.Contains(t, got, c.want)
		})
	}
}
