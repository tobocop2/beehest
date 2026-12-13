package flow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// proofEvent is one line of the output of go test -json.
type proofEvent struct {
	Action string `json:"Action"`
	Test   string `json:"Test"`
	Output string `json:"Output"`
}

// proofRun is what one go test -json run says of each test, by test name: its ends ("pass", "fail" or "skip") and the lines it printed.
type proofRun struct {
	ends   map[string][]string
	output map[string][]string
}

// readProofRun reads the output of go test -json. A line that is no event, and an event of no test, read as nothing.
func readProofRun(output []byte) proofRun {
	run := proofRun{ends: map[string][]string{}, output: map[string][]string{}}

	for line := range bytes.SplitSeq(output, []byte("\n")) {
		var event proofEvent
		if json.Unmarshal(line, &event) != nil || event.Test == "" {
			continue
		}

		switch {
		case event.Action == "output":
			run.output[event.Test] = append(run.output[event.Test], event.Output)
		case slices.Contains([]string{"pass", "fail", "skip"}, event.Action):
			run.ends[event.Test] = append(run.ends[event.Test], event.Action)
		}
	}

	return run
}

// didNotPass lists the proof tests that the run did not end with a pass: a test that did not run, one that skipped and one that failed. Each entry carries the lines that the test printed.
func (r proofRun) didNotPass(proofs []string) []string {
	var failed []string

	for _, proof := range proofs {
		ends := r.ends[proof]
		if len(ends) > 0 && !slices.ContainsFunc(ends, func(end string) bool { return end != "pass" }) {
			continue
		}

		entry := fmt.Sprintf("%s ended %v", proof, ends)
		if printed := r.output[proof]; len(printed) > 0 {
			entry += ":\n" + strings.Join(printed, "")
		}

		failed = append(failed, entry)
	}

	return failed
}

// proofRunArguments builds the arguments of one go test run of the proof tests: the folders that hold them, and a -run pattern that matches each name whole.
func proofRunArguments(folders map[string][]string) []string {
	var names, dirs []string

	for name, where := range folders {
		names = append(names, name)

		for _, dir := range where {
			if rel := "./" + filepath.ToSlash(dir); !slices.Contains(dirs, rel) {
				dirs = append(dirs, rel)
			}
		}
	}

	sort.Strings(names)
	sort.Strings(dirs)

	return append([]string{"test", "-count=1", "-json", "-run", "^(" + strings.Join(names, "|") + ")$"}, dirs...)
}

// runProofs runs the proof tests with go test from the module root and returns the ends and the printed lines of each. A run in which a test fails still returns them. A run that cannot start fails the test.
func runProofs(t *testing.T, root string, folders map[string][]string) proofRun {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "go", proofRunArguments(folders)...) //nolint:gosec // the arguments are test names and folders that this test read from the module
	cmd.Dir = root

	output, err := cmd.Output()

	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		require.NoError(t, err, "go test did not start")
	}

	return readProofRun(output)
}

func TestDocPins_EachProofTestRunsAndPasses(t *testing.T) {
	t.Parallel()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	proofs := proofTests(t, proofRoots()...)
	folders := map[string][]string{}

	for _, pin := range docPins() {
		for _, proof := range pin.proofs {
			require.NotEmpty(t, proofs[proof], "the proof test %s of the row %s does not exist", proof, pin.row)

			for _, dir := range proofs[proof] {
				abs, absErr := filepath.Abs(dir)
				require.NoError(t, absErr)

				rel, relErr := filepath.Rel(root, abs)
				require.NoError(t, relErr)

				folders[proof] = append(folders[proof], rel)
			}
		}
	}

	names := make([]string, 0, len(folders))
	for name := range folders {
		names = append(names, name)
	}

	assert.Empty(t, runProofs(t, root, folders).didNotPass(names), "a proof test of a pin must run and pass. A skipped test proves nothing")
}

func TestDocPins_AProofThatDidNotRunThatSkippedOrThatFailedIsNotAPass(t *testing.T) {
	t.Parallel()

	output := []byte(strings.Join([]string{
		`{"Action":"start","Package":"p"}`,
		`{"Action":"run","Package":"p","Test":"TestRan"}`,
		`{"Action":"pass","Package":"p","Test":"TestRan"}`,
		`{"Action":"pass","Package":"q","Test":"TestRan"}`,
		`{"Action":"skip","Package":"p","Test":"TestSkipped"}`,
		`{"Action":"fail","Package":"p","Test":"TestFailed"}`,
		`{"Action":"pass","Package":"p","Test":"TestHalf"}`,
		`{"Action":"fail","Package":"q","Test":"TestHalf"}`,
		`{"Action":"output","Package":"p","Test":"TestRan","Output":"ok"}`,
		`# p [build failed]`,
		`{"Action":"pass","Package":"p"}`,
	}, "\n"))

	run := readProofRun(output)

	assert.Equal(t, map[string][]string{
		"TestRan": {"pass", "pass"}, "TestSkipped": {"skip"}, "TestFailed": {"fail"}, "TestHalf": {"pass", "fail"},
	}, run.ends, "an action that ends no test, a line that is no event and an event of no test read as nothing")
	assert.Equal(t,
		[]string{"TestSkipped ended [skip]", "TestFailed ended [fail]", "TestHalf ended [pass fail]", "TestMissing ended []"},
		run.didNotPass([]string{"TestRan", "TestSkipped", "TestFailed", "TestHalf", "TestMissing"}))
	assert.Empty(t, run.didNotPass([]string{"TestRan"}))
}

func TestDocPins_AProofThatFailedNamesTheLinesItPrinted(t *testing.T) {
	t.Parallel()

	output := []byte(strings.Join([]string{
		`{"Action":"output","Package":"p","Test":"TestFailed","Output":"=== RUN   TestFailed\n"}`,
		`{"Action":"output","Package":"p","Test":"TestPassed","Output":"passed_test.go:3: fine\n"}`,
		`{"Action":"output","Package":"p","Test":"TestFailed","Output":"failed_test.go:9: not equal\n"}`,
		`{"Action":"output","Package":"p","Output":"FAIL\n"}`,
		`{"Action":"fail","Package":"p","Test":"TestFailed"}`,
		`{"Action":"pass","Package":"p","Test":"TestPassed"}`,
	}, "\n"))

	assert.Equal(t,
		[]string{"TestFailed ended [fail]:\n=== RUN   TestFailed\nfailed_test.go:9: not equal\n"},
		readProofRun(output).didNotPass([]string{"TestFailed", "TestPassed"}),
		"a failed proof carries its own lines in order, and not the lines of another test or of its package")
}

func TestDocPins_TheRunOfTheProofsNamesEachTestWholeAndEachFolderOnce(t *testing.T) {
	t.Parallel()

	args := proofRunArguments(map[string][]string{
		"TestB": {"internal/x", "internal/y"},
		"TestA": {"internal/x"},
	})

	assert.Equal(t, []string{"test", "-count=1", "-json", "-run", "^(TestA|TestB)$", "./internal/x", "./internal/y"}, args)
}
