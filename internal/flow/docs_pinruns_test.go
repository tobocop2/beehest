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
}

// proofVerdicts reads the output of go test -json and lists the end of each test by test name: "pass", "fail" or "skip". A line that is no event reads as nothing.
func proofVerdicts(output []byte) map[string][]string {
	verdicts := map[string][]string{}

	for line := range bytes.SplitSeq(output, []byte("\n")) {
		var event proofEvent
		if json.Unmarshal(line, &event) != nil || event.Test == "" {
			continue
		}

		if slices.Contains([]string{"pass", "fail", "skip"}, event.Action) {
			verdicts[event.Test] = append(verdicts[event.Test], event.Action)
		}
	}

	return verdicts
}

// proofsThatDidNotPass lists the proof tests that the run did not end with a pass: a test that did not run, one that skipped and one that failed.
func proofsThatDidNotPass(proofs []string, verdicts map[string][]string) []string {
	var failed []string

	for _, proof := range proofs {
		ends := verdicts[proof]
		if len(ends) == 0 || slices.ContainsFunc(ends, func(end string) bool { return end != "pass" }) {
			failed = append(failed, fmt.Sprintf("%s ended %v", proof, ends))
		}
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

// runProofs runs the proof tests with go test from the module root and returns the verdict of each. A run in which a test fails still returns verdicts. A run that cannot start fails the test.
func runProofs(t *testing.T, root string, folders map[string][]string) map[string][]string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "go", proofRunArguments(folders)...) //nolint:gosec // the arguments are test names and folders that this test read from the module
	cmd.Dir = root

	output, err := cmd.Output()

	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		require.NoError(t, err, "go test did not start")
	}

	return proofVerdicts(output)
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

	assert.Empty(t, proofsThatDidNotPass(names, runProofs(t, root, folders)), "a proof test of a pin must run and pass. A skipped test proves nothing")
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

	verdicts := proofVerdicts(output)

	assert.Equal(t, map[string][]string{
		"TestRan": {"pass", "pass"}, "TestSkipped": {"skip"}, "TestFailed": {"fail"}, "TestHalf": {"pass", "fail"},
	}, verdicts, "an action that ends no test, a line that is no event and an event of no test read as nothing")
	assert.Equal(t,
		[]string{"TestSkipped ended [skip]", "TestFailed ended [fail]", "TestHalf ended [pass fail]", "TestMissing ended []"},
		proofsThatDidNotPass([]string{"TestRan", "TestSkipped", "TestFailed", "TestHalf", "TestMissing"}, verdicts))
	assert.Empty(t, proofsThatDidNotPass([]string{"TestRan"}, verdicts))
}

func TestDocPins_TheRunOfTheProofsNamesEachTestWholeAndEachFolderOnce(t *testing.T) {
	t.Parallel()

	args := proofRunArguments(map[string][]string{
		"TestB": {"internal/x", "internal/y"},
		"TestA": {"internal/x"},
	})

	assert.Equal(t, []string{"test", "-count=1", "-json", "-run", "^(TestA|TestB)$", "./internal/x", "./internal/y"}, args)
}
