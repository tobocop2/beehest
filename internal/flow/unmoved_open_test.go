package flow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// checkAgain is the first answer of the small examples to a fix that made no commit.
const checkAgain = "check the commit again"

// redLint is a gate that failed its step lint at the head.
func redLint(head string) GateResult {
	return GateResult{Head: head, Report: "== lint (exit code 2) ==\nTHE-CAUSE\n", Steps: []GateStep{{Name: "lint", Status: failStatus, RC: 2, Output: "THE-CAUSE"}}}
}

// openThenAdopt starts the run on the old text of target, stops the engine while the agent start number hang holds, and puts the new text of target over the open run.
// It returns a function that resumes the run on the new text and waits for its end.
func openThenAdopt(t *testing.T, h *harness, target, before, now string, hang int, start func(*Engine)) func() (ItemResult, error) {
	t.Helper()

	require.NoError(t, os.WriteFile(target, []byte(before), 0o600))

	h.agents.hangAt = hang
	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	go start(first)

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= hang }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(h)
	require.NoError(t, os.WriteFile(target, []byte(now), 0o600))

	h.agents.hangAt = 0
	require.NoError(t, h.client(t, testVersion).ResumeOnThisFile(testItem))

	engine := h.engine(t)

	return func() (ItemResult, error) {
		return ItemResult{}, acc933Last(t, engine, run.terminal).Status.Error
	}
}

// repositoryText reads a file of the repository, named from the folder of this package.
func repositoryText(t *testing.T, elements ...string) string {
	t.Helper()

	text, err := os.ReadFile(filepath.Join(elements...)) //nolint:gosec // a test reads files of the repository
	require.NoError(t, err)

	return string(text)
}

func TestUnmovedFix_AnOpenRunOfTheOldLoopGoesOnOnTheNewOne(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		hang    int
		answers []string
		pushes  int
		gates   int32
	}{
		"past the push of the fix":    {hang: 4, pushes: 1, gates: 2},
		"in the fix, before its push": {hang: 3, answers: []string{gateAgain}, gates: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newUnmovedRig(t, unmovedCase{red: 1, fixes: []unmovedFix{{}}})
			own := filepath.Join(filepath.Dir(rig.file), "review_fix.star")
			require.NoError(t, os.WriteFile(rig.file, []byte(strings.Replace(unmovedFlow, "@beehest//review_fix.star", "//review_fix.star", 1)), 0o600))

			resume := openThenAdopt(t, rig.h, own, repositoryText(t, "testdata", "review_fix_before_unmoved.star"), repositoryText(t, "..", "workflow", "lib", "review_fix.star"), tc.hang,
				func(engine *Engine) { _, _ = runPipelineOf(engine, testItem, rig.file) }) //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

			_, questions, err := answerInOrder(t, rig.h, tc.answers, resume)

			require.NoError(t, err)
			assert.Len(t, questions, len(tc.answers))
			assert.Equal(t, tc.gates, rig.gate.runs.Load())

			names, err := rig.h.client(t, testVersion).stepNames(testRun)
			require.NoError(t, err)
			assert.Len(t, namesWith(names, "push:push-fix"), tc.pushes, "%v", names)
			assert.Len(t, namesWith(names, "DBOS.patch-unmoved-fix"), len(tc.answers), "a run that is past the fix records no marker")
		})
	}
}
