package gate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// runChecker runs json-complete.sh on a list that holds the given lines. The paths of the lines are relative to testdata/json, where the checker runs.
// It returns the output and the exit code.
func runChecker(t *testing.T, lines ...string) (string, int) {
	t.Helper()

	list := filepath.Join(t.TempDir(), "runs.txt")
	require.NoError(t, os.WriteFile(list, []byte(strings.Join(lines, "\n")+"\n"), 0o600))

	return runCheckerOn(t, list)
}

// runCheckerOn runs json-complete.sh with the given arguments in testdata/json. It returns the output and the exit code.
func runCheckerOn(t *testing.T, args ...string) (string, int) {
	t.Helper()

	dir, err := filepath.Abs(filepath.Join("testdata", "json"))
	require.NoError(t, err)

	check := exec.CommandContext(t.Context(), "sh", append([]string{projectScript(t, "json-complete.sh")}, args...)...) //nolint:gosec // the script under test
	check.Dir = dir
	check.Env = scriptEnv(t)

	out, err := check.CombinedOutput()
	if err == nil {
		return string(out), 0
	}

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit, string(out))

	return string(out), exit.ExitCode()
}

// The files of testdata/json are the output of real runs: go test -json and gotestsum --jsonfile, made by a fixture module of packages with the shapes below.
func TestJSONComplete_OnlyTheBareLineOfAPackageCounts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, file, why string
		code            int
	}{
		{name: "a_bare_pass_line_with_no_test_field", file: "pass-bare.json", code: 0},
		{name: "a_bare_fail_line_with_no_test_field", file: "fail-bare.json", code: 0},
		{name: "pass_only_in_the_output_of_a_test", file: "pass-only-in-a-test.json", code: 1, why: "no package ran to its end"},
		{name: "pass_inside_a_longer_output_text", file: "pass-in-longer-text.json", code: 1, why: "no package ran to its end"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			out, code := runChecker(t, c.file)

			require.Equal(t, c.code, code, out)

			if c.code == 0 {
				require.Empty(t, out)

				return
			}

			require.Equal(t, c.file+": "+c.why+"\n", out)
		})
	}
}

func TestJSONComplete_AShardThatCrashedIsNotHiddenByAFinishedShard(t *testing.T) {
	t.Parallel()

	out, code := runChecker(t, "shard1.json", "shard2.json")
	require.Zero(t, code, "the control: both shards finished, so the list is read as finished: "+out)

	out, code = runChecker(t, "shard2-cut.json")
	require.Equal(t, 1, code, "the control: the cut shard alone is a crash: "+out)

	out, code = runChecker(t, "shard1.json", "shard2-cut.json")

	require.Equal(t, 1, code, "shard 1 finished the same package, and shard 2 is cut: "+out)
	require.Equal(t, "shard2-cut.json: no package ran to its end\n", out, "the line names the cut file and not the finished one")
}

func TestJSONComplete_ALastPathWithNoNewlineIsStillJudged(t *testing.T) {
	t.Parallel()

	list := filepath.Join(t.TempDir(), "runs.txt")

	require.NoError(t, os.WriteFile(list, []byte("shard1.json\nshard2.json\n"), 0o600))

	out, code := runCheckerOn(t, list)
	require.Zero(t, code, "the control: both paths end with a newline and both shards finished: "+out)

	require.NoError(t, os.WriteFile(list, []byte("shard1.json\nshard2-cut.json"), 0o600))

	out, code = runCheckerOn(t, list)

	require.Equal(t, 1, code, "the last path has no newline and its shard is cut: "+out)
	require.Equal(t, "shard2-cut.json: no package ran to its end\n", out)
}

func TestJSONComplete_EveryBadFileOfTheListIsNamed(t *testing.T) {
	t.Parallel()

	out, code := runChecker(t, "shard1.json", "shard2-cut.json", "never-written.json", "pass-only-in-a-test.json")

	require.Equal(t, 1, code, out)
	require.Equal(t, "shard2-cut.json: no package ran to its end; never-written.json: no json file; pass-only-in-a-test.json: no package ran to its end\n", out)
}

func TestJSONComplete_AListedFileThatWasNeverWrittenIsACrash(t *testing.T) {
	t.Parallel()

	out, code := runChecker(t, "shard1.json", "shard2-never-written.json")

	require.Equal(t, 1, code, out)
	require.Equal(t, "shard2-never-written.json: no json file\n", out, "shard 1 finished, and the file of shard 2 does not exist")
}

func TestJSONComplete_WithoutTheOptionAPackageWhoseBuildFailedIsStillACrash(t *testing.T) {
	t.Parallel()

	list := filepath.Join(t.TempDir(), "runs.txt")
	require.NoError(t, os.WriteFile(list, []byte("build-failed.json\n"), 0o600))

	out, code := runCheckerOn(t, list)

	require.Equal(t, 1, code, out)
	require.Equal(t, "build-failed.json: no package ran to its end\n", out)
}

func TestJSONComplete_TheBuildFailedOptionAcceptsAPackageWhoseBuildFailedAndNothingElse(t *testing.T) {
	t.Parallel()

	list := filepath.Join(t.TempDir(), "runs.txt")
	require.NoError(t, os.WriteFile(list, []byte("build-failed.json\n"), 0o600))

	out, code := runCheckerOn(t, "--build-failed", list)

	require.Zero(t, code, out)
	require.Empty(t, out)

	// The option takes a failed build only: a package that was cut off in a test is still a crash.
	require.NoError(t, os.WriteFile(list, []byte("shard2-cut.json\n"), 0o600))

	out, code = runCheckerOn(t, "--build-failed", list)

	require.Equal(t, 1, code, out)
	require.Equal(t, "shard2-cut.json: no package ran to its end\n", out)
}

func TestJSONComplete_AnUnknownOptionIsAUsageError(t *testing.T) {
	t.Parallel()

	out, code := runCheckerOn(t, "--other", "runs.txt")

	require.Equal(t, 2, code, out)
	require.Contains(t, out, "error usage: json-complete.sh [--build-failed] <list>")
}

func TestJSONComplete_ATestMainThatPrintsTheLineItselfIsReadAsFinished(t *testing.T) {
	t.Parallel()

	// The limit that the header of the script and docs/design/gate.md state: the package ends with a fail event after its own PASS line, and the checker does not compare them.
	out, code := runChecker(t, "testmain-prints-pass.json")

	require.Zero(t, code, out)
	require.Empty(t, out)
}

func TestJSONComplete_AListThatHoldsNoRunIsACrash(t *testing.T) {
	t.Parallel()

	empty := filepath.Join(t.TempDir(), "empty.txt")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))

	blank := filepath.Join(t.TempDir(), "blank.txt")
	require.NoError(t, os.WriteFile(blank, []byte("\n\n"), 0o600))

	cases := []struct{ name, list, want string }{
		{name: "the_list_does_not_exist", list: filepath.Join(t.TempDir(), "none.txt"), want: "no list of runs in "},
		{name: "the_list_is_empty", list: empty, want: "no list of runs in " + empty},
		{name: "the_list_holds_blank_lines_only", list: blank, want: "no run in the list " + blank},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			out, code := runCheckerOn(t, c.list)

			require.Equal(t, 1, code, out)
			require.Contains(t, out, c.want)
		})
	}
}

func TestJSONComplete_AnyNumberOfListsButOneIsAUsageErrorWithOrWithoutTheOption(t *testing.T) {
	t.Parallel()

	cases := map[string][]string{
		"no_argument":              nil,
		"two_arguments":            {"a.txt", "b.txt"},
		"option_alone":             {"--build-failed"},
		"option_and_two_arguments": {"--build-failed", "a.txt", "b.txt"},
	}

	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, code := runCheckerOn(t, args...)

			require.Equal(t, 2, code, out)
			require.Equal(t, "error usage: json-complete.sh [--build-failed] <list>\n", out)
		})
	}
}
