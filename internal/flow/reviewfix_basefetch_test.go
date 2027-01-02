package flow

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// loopBaseStep is the recorded step in which review_fix fetches its base.
const loopBaseStep = "base_fetch:loop-base#1"

func TestReviewFix_FetchesItsBaseBeforeTheFirstCheckReadsIt(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")
	refreshed := &ensureLog{}
	rig.h.trees.refreshed = refreshed

	run := driveLoop(t, rig, "", func() {})

	assert.True(t, run.value.Approved)
	assert.Equal(t, []string{testItem + " ", testItem + " main"}, refreshed.all(), "the project names no base branch, so main is a base that only the loop names")

	fetched := slices.Index(run.names, loopBaseStep)
	check := slices.IndexFunc(run.names, func(name string) bool { return strings.HasPrefix(name, "command:candidate-before-review-ancestor") })

	require.NotEqual(t, -1, fetched, "%v", run.names)
	assert.Less(t, fetched, check)
}

func TestReviewFix_ALoopWithNoRoundsFetchesNoBase(t *testing.T) {
	t.Parallel()

	rig := workRig(t, "src/a.go")
	refreshed := &ensureLog{}
	rig.h.trees.refreshed = refreshed
	rig.h.facts = nil
	file := flowFile(t, strings.Replace(refusalFlow, "rounds = 2%s", "rounds = 0", 1), "")

	for _, name := range []string{"impl", "review", "fix"} {
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "prompts", name+".md"), []byte("X\n"), 0o600))
	}

	_, err := runPipelineOf(rig.h.engine(t), testItem, file)

	require.NoError(t, err)
	assert.Equal(t, []string{testItem + " "}, refreshed.all())
}

func TestReviewFix_AnOpenRunFromBeforeTheFetchGoesOn(t *testing.T) {
	t.Parallel()

	now := repositoryText(t, "..", "workflow", "lib", "review_fix.star")
	before := strings.Replace(now, "    if rounds > 0:\n        base_fetch(base = base, name = \"loop-base\")\n", "", 1)
	require.NotContains(t, before, "base_fetch(", "control: the text that the run starts on has no fetch")
	require.NotEqual(t, now, before)

	for name, tc := range map[string]struct {
		hang    int
		fetches int
	}{
		"in the implement step, before the loop": {hang: 1, fetches: 1},
		"in the first review of the loop":        {hang: 2},
		"in the fix":                             {hang: 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newUnmovedRig(t, unmovedCase{red: 1, fixes: []unmovedFix{{commits: true}}})
			own := filepath.Join(filepath.Dir(rig.file), "review_fix.star")
			require.NoError(t, os.WriteFile(rig.file, []byte(strings.Replace(unmovedFlow, "@beehest//review_fix.star", "//review_fix.star", 1)), 0o600))

			resume := openThenAdopt(t, rig.h, own, before, now, tc.hang,
				func(engine *Engine) { _, _ = runPipelineOf(engine, testItem, rig.file) }) //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

			_, err := resume()
			require.NoError(t, err)

			names, err := rig.h.client(t, testVersion).stepNames(testRun)
			require.NoError(t, err)
			assert.Len(t, namesWith(names, loopBaseStep), tc.fetches, "%v", names)
			assert.Len(t, namesWith(names, "DBOS.patch-"+baseFetchPatch), tc.fetches, "a run that is past the fetch records no marker")
			assert.EqualValues(t, 2, rig.gate.runs.Load(), "the run goes on to the gate of the fixed head")
		})
	}
}
