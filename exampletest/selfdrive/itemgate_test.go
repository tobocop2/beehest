package selfdrive_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// logged is a fake tool: it writes its name and its arguments to the log and fails when RED holds its name and first argument.
// When NOISY holds them, it prints 40000 bytes.
const logged = `#!/bin/sh
echo "$(basename "$0") $*" >> "$CALLS"
case " $RED " in *" $(basename "$0"):$1 "*) echo "CAUSE-OF-$1" >&2; exit 1 ;; esac
case " $NOISY " in *" $(basename "$0"):$1 "*) yes "a line of a step that passed" | head -c 40000 ;; esac
`

// fakeGotestsum is logged with a JUnit report that holds each test that -run names. A test in ABSENT gets no line, as a test with the build tag of another system.
// A test in SKIPPED gets the lines that gotestsum writes for a skip.
const fakeGotestsum = logged + `run= prefix= last=
for word in "$@"; do
	case $last in
	--junitfile) report=$word ;;
	-run) run=$word ;;
	esac
	last=$word
done
case $run in *TestScripts*) prefix=TestScripts/ ;; esac
for test in $(printf '%s' "$run" | sed 's,TestScripts\$/,,' | tr -d '^()$' | tr '|' ' '); do
	case " $ABSENT " in
	*" $test "*) continue ;;
	esac
	echo "<testcase classname=\"p\" name=\"$prefix$test\" time=\"0.1\">" >> "$report"
	case " $SKIPPED " in
	*" $test "*) echo "<skipped message=\"=== RUN   $test\"></skipped>" >> "$report" ;;
	esac
	echo "</testcase>" >> "$report"
done
`

// fakeMake is logged with the reports of the eight parts of cmd/beehest. Each holds one test that ran. A word <part>:<test> in SKIPPED_CMD adds a skipped test to a part.
// FAILED_TESTS is a number of tests that fail in the first part. The other parts then print 40000 bytes.
const fakeMake = logged + `case "$*" in
*test-run-cmd-2*)
	for part in 1 2 3 4 5 6 7 8; do
		echo '<testcase classname="p" name="TestRan" time="0.1"></testcase>' > reports/junit-cmd-$part.xml
		for skip in $SKIPPED_CMD; do
			case $skip in
			$part:*) printf '<testcase classname="p" name="%s" time="0.1">\n<skipped message="=== RUN"></skipped>\n</testcase>\n' "${skip#*:}" >> reports/junit-cmd-$part.xml ;;
			esac
		done
	done
	if [ -n "$FAILED_TESTS" ]; then
		awk -v n="$FAILED_TESTS" 'BEGIN { for (i = 1; i <= n; i++) print "=== FAIL: cmd/beehest TestScripts/broken" i " (0.50s)" }'
		[ -z "$FAILED_NAME" ] || printf '=== FAIL: cmd/beehest %s (0.50s)\n' "$FAILED_NAME"
		echo 'make: *** [Makefile:274: test-run-cmd-1] Error 1'
		yes "a line of a part that passed" | head -c 40000
		exit 2
	fi
	;;
esac
`

// fakeGo is logged with an answer to go test -list.
const fakeGo = logged + `case "$*" in *-list*) echo TestEngine ;; esac
`

// calledScript is a script of the fixture repository that writes its path to the log.
const calledScript = "echo \"ran $0 $*\" >> \"$CALLS\"\n"

// gateRepo are the files of the fixture at the base.
func gateRepo() map[string]string {
	return map[string]string{
		"internal/readrules/rules.go":                   "package readrules\n",
		"internal/gate/gate.go":                         "package gate\n",
		"internal/gate/scripts_test.go":                 "package gate\n\n// secret-scan.sh and mutation-pr.sh\nfunc TestScan(t *testing.T) {}\n",
		"internal/gate/testdata/fix.go":                 "package fix\n",
		"internal/flow/engine.go":                       "package flow\n",
		"internal/flow/engine_test.go":                  "package flow\n\nfunc TestEngine(t *testing.T) {}\n",
		"internal/flow/testdata/golden.txt":             "golden\n",
		"cmd/beehest/main.go":                           "package main\n",
		"cmd/beehest/e2e_test.go":                       "package main\n\nfunc TestScripts(t *testing.T) {}\n\nfunc TestOther(t *testing.T) {}\n",
		"cmd/beehest/testdata/e2e/mutation-results.txt": "exec sh scripts/mutation-pr.sh\n",
		"cmd/beehest/testdata/e2e/serve.txt":            "exec beehest serve\n",
		"exampletest/use_test.go":                       "package examples_test\n",
		"exampletest/local/local_test.go":               "package local_test\n",
		"exampletest/remediation/remediation_test.go":   "package remediation_test\n",
		"examples/remediation/tools/brief/brief.go":     "package brief\n",
		"docs/design.md":                                "text\n",
		"scripts/check-aur.sh":                          calledScript,
		"scripts/check-aur-test.sh":                     calledScript,
		"scripts/casefold-test.sh":                      calledScript,
		"scripts/lonely.sh":                             calledScript,
		"scripts/mutation-pr.sh":                        calledScript,
		"scripts/secret-scan.sh":                        calledScript,
		"scripts/flow-shards.sh":                        calledScript,
		"internal/readrules/rules_test.go":              "package readrules\n\nfunc TestRules(t *testing.T) {}\n",
		scanList:                                        "./cmd/beehest\tTestOther\n./internal/gate\tTestScan\n./internal/readrules\tTestRu.*\n",
	}
}

// scanList is the path of the scan list in the repository.
const scanList = "examples/selfdrive/scripts/scan-tests.tsv"

// wholeCommand is the call that runs all tests of cmd/beehest.
const wholeCommand = "make -k test-run-cmd-1 test-run-cmd-2 test-run-cmd-3 test-run-cmd-4 test-run-cmd-5 test-run-cmd-6 test-run-cmd-7 test-run-cmd-8 CMD_SHARD_COUNT=8 GO_TEST_TIMEOUT=18m "

// gateRun is one run of the item gate in a clone whose head changes the given files.
type gateRun struct {
	out   string
	calls string
	code  int
}

func runItemGate(t *testing.T, change map[string]string, vars ...string) gateRun {
	t.Helper()

	script, err := filepath.Abs("scripts/item-gate.sh")
	require.NoError(t, err)

	repo, bin := t.TempDir(), t.TempDir()
	calls := filepath.Join(t.TempDir(), "calls")

	require.NoError(t, os.WriteFile(calls, nil, 0o600))
	require.NoError(t, exectest.Write(filepath.Join(bin, "make"), fakeMake))
	require.NoError(t, exectest.Write(filepath.Join(bin, "gotestsum"), fakeGotestsum))
	require.NoError(t, exectest.Write(filepath.Join(bin, "go"), fakeGo))

	git := func(args ...string) string {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
		require.NoError(t, err, string(out))

		return strings.TrimSpace(string(out))
	}
	commit := func(files map[string]string, message string) {
		for name, text := range files {
			path := filepath.Join(repo, name)
			if text == "" {
				git("rm", "-q", name)

				continue
			}

			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
			require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
			git("add", name)
		}

		git("commit", "-q", "-m", message)
	}

	git("init", "-q", "-b", "main")
	commit(gateRepo(), "base")
	base := git("rev-parse", "HEAD")
	commit(change, "head")

	cmd := exec.CommandContext(t.Context(), "sh", script) //nolint:gosec // the script under test
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "CALLS="+calls, "RED=", "NOISY=", "ABSENT=", "SKIPPED=", "SKIPPED_CMD=", "GO_TEST_P=", "BEEHEST_BASE_SHA="+base) //nolint:forbidigo // the script needs the tools of the environment of the test
	cmd.Env = append(cmd.Env, vars...)

	out, err := cmd.CombinedOutput()

	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		require.NoError(t, err, string(out))
	}

	text, err := os.ReadFile(calls) //nolint:gosec // the log of the test
	require.NoError(t, err)

	return gateRun{out: string(out), calls: string(text), code: cmd.ProcessState.ExitCode()}
}

func TestItemGate_RunsTheTestsThatTheChangeReachesAndNoOther(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		change map[string]string
		want   []string
		never  []string
		out    string
	}{
		"a_package_runs_whole": {
			change: map[string]string{"internal/gate/gate.go": "package gate // new\n"},
			want:   []string{wholeCommand, "-timeout 18m ./internal/gate\n"},
			never:  []string{"./internal/flow", "./exampletest", "TestScan", "TestOther"},
		},
		"a_go_file_in_testdata_runs_the_package_above_it": {
			change: map[string]string{"internal/gate/testdata/fix.go": "package fix // new\n"},
			want:   []string{wholeCommand, "-timeout 18m ./internal/gate\n"},
		},
		"a_heavy_package_runs_the_tests_of_the_changed_test_files": {
			change: map[string]string{"internal/flow/engine.go": "package flow // new\n", "internal/flow/new_test.go": "package flow\n\nfunc TestNew(t *testing.T) {}\n\nfunc TestNewer(t *testing.T) {}\n\nfunc helper() {}\n"},
			want:   []string{"-run ^(TestNew|TestNewer)$ ./internal/flow\n", wholeCommand, "ran scripts/flow-shards.sh check test-flow-list.log scripts/flow-test-times.txt internal/flow\n"},
			never:  []string{"TestEngine", "helper"},
		},
		"a_module_file_runs_the_command": {
			change: map[string]string{"go.mod": "module m\n"},
			want:   []string{wholeCommand},
		},
		"a_file_of_an_example_runs_the_command": {
			change: map[string]string{"examples/notes.md": "text\n"},
			want:   []string{wholeCommand, "-timeout 18m ./exampletest\n"},
		},
		"a_file_of_one_example_runs_the_tests_of_its_folder": {
			change: map[string]string{"examples/local/prompts/review.md": "text\n"},
			want:   []string{wholeCommand, "-timeout 18m ./exampletest/local\n"},
			never:  []string{"./exampletest/remediation"},
		},
		"a_go_file_of_the_tools_does_not_run_the_tests_of_the_example": {
			change: map[string]string{"examples/remediation/tools/brief/brief.go": "package brief // new\n"},
			want:   []string{wholeCommand, "-timeout 18m ./examples/remediation/tools/brief\n"},
			never:  []string{"./exampletest"},
		},
		"the_whole_command_runs_a_changed_end_to_end_script_once": {
			change: map[string]string{"cmd/beehest/main.go": "package main // new\n", "cmd/beehest/testdata/e2e/serve.txt": "exec beehest serve --new\n"},
			want:   []string{wholeCommand},
			never:  []string{"TestScripts"},
		},
		"a_changed_end_to_end_script_runs_alone": {
			change: map[string]string{"cmd/beehest/testdata/e2e/serve.txt": "exec beehest serve --new\n"},
			want:   []string{"-run ^TestScripts$/^(serve)$ ./cmd/beehest\n"},
			never:  []string{"mutation-results", wholeCommand},
		},
		"a_script_runs_its_test_script": {
			change: map[string]string{"scripts/check-aur.sh": calledScript + "# new\n"},
			want:   []string{"ran scripts/check-aur-test.sh \n"},
			never:  []string{"TestScripts", "-timeout 18m ./internal/gate", wholeCommand},
		},
		"a_script_runs_the_tests_that_name_it": {
			change: map[string]string{"scripts/mutation-pr.sh": calledScript + "# new\n"},
			want:   []string{"-run ^TestScripts$/^(mutation-results)$ ./cmd/beehest\n", "-timeout 18m ./internal/gate\n", "-run ^(TestOther)$ ./cmd/beehest\n"},
		},
		"a_script_that_no_test_names_is_noted": {
			change: map[string]string{"scripts/lonely.sh": calledScript + "# new\n"},
			out:    "note no test names scripts/lonely.sh\n",
		},
		"a_script_that_needs_root_is_noted": {
			change: map[string]string{"scripts/casefold-test.sh": calledScript + "# new\n"},
			never:  []string{"ran scripts/casefold-test.sh"},
			out:    "note scripts/casefold-test.sh needs root. CI runs it\n",
		},
		"a_document_runs_the_checks_of_the_examples": {
			change: map[string]string{"docs/design.md": "new\n"},
			want:   []string{"-timeout 18m ./exampletest\n"},
			never:  []string{"-timeout 18m ./internal/gate", "./internal/flow"},
		},
		"a_test_helper_of_a_heavy_package_is_noted": {
			change: map[string]string{"internal/flow/helper_test.go": "package flow\n\nfunc helper() {}\n"},
			never:  []string{"$ ./internal/flow", "-timeout 18m ./internal/flow"},
			out:    "note internal/flow changes only in files that hold no test, such as a helper or data. The batch gate runs its tests\n",
		},
		"a_name_outside_ascii_runs_its_package": {
			change: map[string]string{"internal/gate/größe.txt": "new\n"},
			want:   []string{"-timeout 18m ./internal/gate\n"},
		},
		"a_data_file_of_a_heavy_package_is_noted": {
			change: map[string]string{"internal/flow/testdata/golden.txt": "new\n"},
			never:  []string{"$ ./internal/flow", "-timeout 18m ./internal/flow"},
			out:    "note internal/flow changes only in files that hold no test, such as a helper or data. The batch gate runs its tests\n",
		},
		"a_file_that_the_program_embeds_runs_the_command": {
			change: map[string]string{"internal/workflow/lib/loop.star": "def loop():\n    pass\n"},
			want:   []string{wholeCommand},
		},
		"a_recording_of_an_agent_runs_the_command": {
			change: map[string]string{"internal/agent/claude/testdata/talk.jsonl": "{}\n"},
			want:   []string{wholeCommand},
		},
		"a_data_file_of_a_test_does_not_run_the_command": {
			change: map[string]string{"internal/gate/testdata/golden.txt": "new\n"},
			want:   []string{"-timeout 18m ./internal/gate\n"},
			never:  []string{wholeCommand},
		},
		"the_last_row_of_the_scan_list_runs_with_no_newline_after_it": {
			change: map[string]string{scanList: "./internal/gate\tTestScan\n./internal/readrules\tTestRules"},
			want:   []string{"-run ^(TestScan)$ ./internal/gate\n", "-run ^(TestRules)$ ./internal/readrules\n"},
		},
		"a_deleted_file_runs_its_package": {
			change: map[string]string{"internal/readrules/rules.go": ""},
			want:   []string{wholeCommand, "-timeout 18m ./internal/readrules\n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runItemGate(t, tc.change)

			require.Zero(t, run.code, run.out)

			for _, step := range []string{"make liter-llm-native\n", "go vet ./...\n", "make format-check\n", "make lint\n", "ran scripts/secret-scan.sh \n", "./internal/readrules\n"} {
				assert.Contains(t, run.calls, step, "each head gets the checks of the whole module")
			}

			for _, want := range tc.want {
				assert.Contains(t, run.calls, want)
			}

			for _, never := range tc.never {
				assert.NotContains(t, run.calls, never)
			}

			assert.Contains(t, run.out, tc.out)
			assert.NotContains(t, run.calls, "make check", "the batch runs the full gate, not the item")
		})
	}
}

func TestItemGate_RefusesAHeavyPackageThatChangesWithNoTest(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, map[string]string{"internal/flow/engine.go": "package flow // new\n"})

	assert.Equal(t, 1, run.code)
	assert.Contains(t, run.out, "error internal/flow changes and no test file of it changes")
	assert.Contains(t, run.out, "item-gate: failed: named-flow\n")
}

func TestItemGate_RefusesANamedRunThatRanNoTest(t *testing.T) {
	t.Parallel()

	tests := map[string]string{"internal/flow/new_test.go": "package flow\n\nfunc TestNew(t *testing.T) {}\n\nfunc TestNewer(t *testing.T) {}\n"}
	script := map[string]string{"cmd/beehest/testdata/e2e/serve.txt": "exec beehest serve --help\n"}

	for name, tc := range map[string]struct {
		change  map[string]string
		absent  string
		skipped string
		code    int
		out     string
	}{
		"every_named_test_is_absent": {change: tests, absent: "TestNew TestNewer", code: 1, out: "item-gate: failed: named-flow-ran-no-test\n"},
		"one_named_test_is_absent":   {change: tests, absent: "TestNew", out: "note TestNew did not run here. A build tag or a file name can keep it for another system\n"},
		"the_script_is_absent":       {change: script, absent: "serve", code: 1, out: "item-gate: failed: e2e-ran-no-test\n"},
		"every_named_test_skipped": {
			change: tests, skipped: "TestNew TestNewer", code: 1,
			out: "error no test of named-flow ran, so no test here judges the change. Add a test that runs on this host. Skipped here: TestNew TestNewer\n",
		},
		"one_named_test_is_absent_and_one_skipped": {change: tests, absent: "TestNew", skipped: "TestNewer", code: 1, out: "Skipped here: TestNewer\n"},
		"one_named_test_skipped":                   {change: tests, skipped: "TestNew", out: "item-gate: passed (skipped on this host: 1)\n"},
		"the_script_skipped":                       {change: script, skipped: "serve", code: 1, out: "Skipped here: TestScripts/serve\n\nitem-gate: failed: e2e-ran-no-test (skipped on this host: 1)\n"},
		"each_test_ran":                            {change: tests, out: "item-gate: passed\n"},
		"the_script_ran":                           {change: script, out: "item-gate: passed\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runItemGate(t, tc.change, "ABSENT="+tc.absent, "SKIPPED="+tc.skipped)

			assert.Equal(t, tc.code, run.code, run.out)
			assert.Contains(t, run.out, tc.out)
		})
	}
}

// A test that skips passes its run, so the gate names it.
func TestItemGate_NamesAndCountsTheTestsThatSkipped(t *testing.T) {
	t.Parallel()

	command := map[string]string{"cmd/beehest/main.go": "package main // new\n"}
	document := map[string]string{"docs/design.md": "new\n"}

	for name, tc := range map[string]struct {
		change map[string]string
		vars   []string
		notes  []string
		code   int
		end    string
	}{
		"no_test_skipped": {change: command, end: "item-gate: passed\n"},
		"a_script_in_each_part_of_the_command": {
			change: command,
			vars:   []string{"SKIPPED_CMD=1:TestScripts/incident 2:TestScripts/postgres 8:TestScripts/serve"},
			notes:  []string{"note TestScripts/incident skipped on this host\n", "note TestScripts/postgres skipped on this host\n", "note TestScripts/serve skipped on this host\n"},
			end:    "item-gate: passed (skipped on this host: 3)\n",
		},
		"a_test_of_the_scan_list": {
			change: document,
			vars:   []string{"SKIPPED=TestScan"},
			notes:  []string{"note TestScan skipped on this host\n"},
			end:    "item-gate: passed (skipped on this host: 1)\n",
		},
		"the_gate_is_red": {
			change: map[string]string{"docs/design.md": "new\n", "scripts/check-aur-test.sh": "exit 1\n"},
			vars:   []string{"SKIPPED=TestScan"},
			notes:  []string{"note TestScan skipped on this host\n"},
			code:   1,
			end:    "item-gate: failed: check-aur-test (skipped on this host: 1)\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runItemGate(t, tc.change, tc.vars...)

			assert.Equal(t, tc.code, run.code, run.out)
			assert.True(t, strings.HasSuffix(run.out, tc.end), run.out)
			assert.Equal(t, len(tc.notes), strings.Count(run.out, " skipped on this host\n"), run.out)

			for _, note := range tc.notes {
				assert.Contains(t, run.out, note)
			}
		})
	}
}

func TestItemGate_TheScanListRunsForEachHead(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, map[string]string{"docs/design.md": "new\n"})

	assert.Zero(t, run.code, run.out)

	for _, row := range []string{"-run ^(TestOther)$ ./cmd/beehest\n", "-run ^(TestScan)$ ./internal/gate\n", "-run ^(TestRu.*)$ ./internal/readrules\n"} {
		assert.Contains(t, run.calls, row)
	}

	assert.Contains(t, run.out, "STEP_RESULT name=scan-internal-gate rc=0\n")
}

func TestItemGate_RefusesAScanListWithNoRow(t *testing.T) {
	t.Parallel()

	for name, list := range map[string]string{"one_empty_line": "\n", "two_empty_lines": "\n\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runItemGate(t, map[string]string{scanList: list})

			assert.Equal(t, 1, run.code, run.out)
			assert.Contains(t, run.out, "error the scan list "+scanList+" holds no row")
			assert.Contains(t, run.out, "item-gate: failed: scan-list\n")
		})
	}
}

// go test passes when -run matches no test, so a renamed test would leave the gate with no sign.
func TestScanList_EveryRowNamesATest(t *testing.T) {
	t.Parallel()

	list, err := os.ReadFile("scripts/scan-tests.tsv")
	require.NoError(t, err)
	require.NotEmpty(t, strings.TrimSpace(string(list)), "the scan list holds no row")

	for row := range strings.Lines(string(list)) {
		folder, patterns, ok := strings.Cut(strings.TrimSuffix(row, "\n"), "\t")
		require.True(t, ok, "no tab in %q", row)

		files, err := filepath.Glob(filepath.Join("../..", folder, "*_test.go"))
		require.NoError(t, err)

		var source strings.Builder

		for _, file := range files {
			text, err := os.ReadFile(file) //nolint:gosec // the test reads the tests of its own repository
			require.NoError(t, err)
			source.Write(text)
		}

		for pattern := range strings.SplitSeq(patterns, "|") {
			assert.Regexp(t, `(?m)^func `+pattern+`\(`, source.String(), folder)
		}
	}
}

// everyTestStep is a head that reaches a named run of internal/flow, a scan row, the changed packages, all tests of cmd/beehest, the flow list and a script test.
func everyTestStep() map[string]string {
	return map[string]string{
		"internal/flow/new_test.go": "package flow\n\nfunc TestNew(t *testing.T) {}\n",
		"internal/gate/gate.go":     "package gate // new\n",
		"cmd/beehest/main.go":       "package main // new\n",
		"scripts/check-aur.sh":      calledScript + "# new\n",
	}
}

// A test run takes most of the time of the gate, so the fix agent gets the finding of a short check with no test before it.
func TestItemGate_ARedCheckEndsTheGateBeforeTheFirstTestStep(t *testing.T) {
	t.Parallel()

	const (
		held    = "named-flow scan-internal-readrules packages command flow-list flow-times check-aur-test"
		skipped = `<testcase classname="p" name="TestOld" time="0.1">` + "\n<skipped></skipped>\n</testcase>\n"
	)

	// A gate of the same folder can leave reports behind. This run reads none of them.
	stale := everyTestStep()
	stale["reports/junit-item-1.xml"], stale["reports/junit-cmd-1.xml"] = skipped, skipped

	secret := everyTestStep()
	secret["scripts/secret-scan.sh"] = "exit 1\n"

	for name, tc := range map[string]struct {
		change map[string]string
		red    string
		failed string
		held   string
	}{
		"native":       {change: everyTestStep(), red: "make:liter-llm-native", failed: "native", held: held},
		"vet":          {change: everyTestStep(), red: "go:vet", failed: "vet", held: held},
		"format":       {change: everyTestStep(), red: "make:format-check", failed: "format", held: held},
		"lint":         {change: everyTestStep(), red: "make:lint", failed: "lint", held: held},
		"secrets":      {change: secret, failed: "secrets", held: held},
		"stale_report": {change: stale, red: "make:lint", failed: "lint", held: held},
		"a_changed_end_to_end_script": {
			change: map[string]string{"cmd/beehest/testdata/e2e/serve.txt": "exec beehest serve --new\n"},
			red:    "make:lint", failed: "lint",
			held: "scan-cmd-beehest scan-internal-gate scan-internal-readrules e2e",
		},
		"a_check_of_the_script_itself_still_reports": {
			change: map[string]string{"internal/flow/engine.go": "package flow // new\n"},
			red:    "make:lint", failed: "lint named-flow",
			held: "scan-internal-gate scan-internal-readrules command flow-list flow-times",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runItemGate(t, tc.change, "RED="+tc.red)

			assert.Equal(t, 1, run.code, run.out)

			for _, check := range []string{"go vet ./...\n", "make format-check\n", "make lint\n"} {
				assert.Contains(t, run.calls, check, "the other short checks still run")
			}

			assert.Contains(t, run.out, "STEP_RESULT name=secrets rc=")

			for _, test := range []string{"gotestsum ", "make -k ", "go test ", "ran scripts/check-aur-test.sh", "ran scripts/flow-shards.sh"} {
				assert.NotContains(t, run.calls, test, "no test step starts")
			}

			assert.NotContains(t, run.out, " skipped on this host")
			assert.True(t, strings.HasSuffix(run.out, "note no test ran, because a check before the tests is red. The steps that did not run: "+tc.held+"\nitem-gate: failed: "+tc.failed+"\n"), run.out)
		})
	}
}

func TestItemGate_ARedTestStepLetsTheLaterTestStepsRun(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, everyTestStep(), "RED=gotestsum:--format", "FAILED_TESTS=1")

	assert.Equal(t, 1, run.code)

	for _, test := range []string{"./internal/flow\n", "./internal/readrules\n", "./internal/gate\n", wholeCommand, "go test -race -list", "ran scripts/flow-shards.sh", "ran scripts/check-aur-test.sh"} {
		assert.Contains(t, run.calls, test)
	}

	assert.NotContains(t, run.out, "did not run:")
	assert.True(t, strings.HasSuffix(run.out, "item-gate: failed: named-flow named-flow-ran-no-test scan-internal-readrules packages command\n"), run.out)
}

func TestItemGate_AHeadWithNoBaseRunsTheFullGate(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, map[string]string{"docs/design.md": "new\n"}, "BEEHEST_BASE_SHA=")

	assert.Zero(t, run.code, run.out)
	assert.Equal(t, "make check\n", run.calls)
}

func TestItemGate_PassesTheNumberOfPackagesThatRunAtOnce(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, map[string]string{"docs/design.md": "new\n"}, "GO_TEST_P=2")

	assert.Zero(t, run.code, run.out)
	assert.Contains(t, run.calls, "-timeout 18m -p 2 ./exampletest\n")
}

func TestItemGate_ARedRunEndsWithTheOutputOfEachFailedStep(t *testing.T) {
	t.Parallel()

	change := map[string]string{"internal/gate/gate.go": "package gate // new\n"}
	run := runItemGate(t, change, "RED=go:vet make:format-check", "NOISY=make:lint")

	require.Equal(t, 1, run.code, run.out)

	// The engine keeps the last bytes of a step only.
	end := run.out[max(0, len(run.out)-16000):]
	assert.Contains(t, end, "== failed: vet ==\nCAUSE-OF-vet\n")
	assert.Contains(t, end, "== failed: format ==\nCAUSE-OF-format-check\n")
	assert.NotContains(t, end, "is cut")
	assert.True(t, strings.HasSuffix(run.out, "item-gate: failed: vet format\n"), end)
}

// beehest keeps the last 16384 bytes of the output of a command.
const keptBytes = 16 * 1024

func TestItemGate_ARedPartOfTheCommandTestsKeepsTheNameOfItsFailedTest(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, map[string]string{"cmd/beehest/main.go": "package main // new\n"}, "FAILED_TESTS=1")

	require.Equal(t, 1, run.code, run.out)
	require.Greater(t, len(run.out), keptBytes)

	kept := run.out[len(run.out)-keptBytes:]
	assert.Contains(t, kept, "\n== failed tests and make targets ==\n=== FAIL: cmd/beehest TestScripts/broken1 (0.50s)\nmake: *** [Makefile:274: test-run-cmd-1] Error 1\n")
	assert.True(t, strings.HasSuffix(kept, "item-gate: failed: command\n"), kept)
}

func TestItemGate_ALongListOfFailedTestsIsCutAndStaysInTheKeptOutput(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, map[string]string{"cmd/beehest/main.go": "package main // new\n"}, "FAILED_TESTS=500")

	require.Equal(t, 1, run.code, run.out)

	kept := run.out[len(run.out)-keptBytes:]
	assert.Contains(t, kept, "== failed: command ==\n")
	assert.Contains(t, kept, "=== FAIL: cmd/beehest TestScripts/broken1 (0.50s)\n")
	assert.NotContains(t, kept, "TestScripts/broken500 ")
	assert.Contains(t, kept, "The list of failed tests is cut.\n")
}

// dash with LC_ALL=C adds bytes to such a name when it holds the list in a variable.
func TestItemGate_AFailedTestNameThatIsNotASCIIKeepsItsBytes(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, map[string]string{"cmd/beehest/main.go": "package main // new\n"}, "FAILED_TESTS=1", "FAILED_NAME=TestBroken/語_ü", "LC_ALL=C")

	require.Equal(t, 1, run.code, run.out)
	assert.Contains(t, run.out[len(run.out)-keptBytes:], "=== FAIL: cmd/beehest TestBroken/語_ü (0.50s)\n")
}

func TestItemGate_AStepWhoseShellIsKilledIsRed(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, map[string]string{"scripts/check-aur-test.sh": "kill -9 $PPID\nsleep 1\n"})

	assert.Equal(t, 1, run.code, run.out)
	assert.Contains(t, run.out, "STEP_RESULT name=secrets rc=0\n", "the step before it passed")
	assert.True(t, strings.HasSuffix(run.out, "item-gate: failed: check-aur-test\n"), run.out)
}

func TestItemGate_ACutOutputStartsWithAWholeCharacter(t *testing.T) {
	t.Parallel()

	run := runItemGate(t, map[string]string{"scripts/check-aur-test.sh": "yes \u00e9 | tr -d '\\n' | head -c 40000\necho\nexit 1\n"})

	require.Equal(t, 1, run.code)
	assert.Contains(t, run.out, "The start of this output is cut.")
	assert.True(t, utf8.ValidString(run.out), "the cut went through a character")
}

func TestItemGate_ARedRunSaysWhenTheOutputOfAFailedStepIsCut(t *testing.T) {
	t.Parallel()

	change := map[string]string{"internal/flow/engine.go": "package flow // new\n", "internal/gate/gate.go": "package gate // new\n"}
	run := runItemGate(t, change, "RED=make:-k", "NOISY=make:lint")

	require.Equal(t, 1, run.code, run.out)
	assert.Contains(t, run.out, "== failed: named-flow ==\nerror internal/flow changes and no test file of it changes", "a check of the script itself is printed again too")
	assert.NotContains(t, run.out, "is cut")

	long := runItemGate(t, map[string]string{"scripts/check-aur-test.sh": "yes line | head -c 40000\nexit 1\n"})
	require.Equal(t, 1, long.code, long.out)
	assert.Contains(t, long.out, "== failed: check-aur-test ==\nThe start of this output is cut. The last 12000 bytes are:\n")
}
