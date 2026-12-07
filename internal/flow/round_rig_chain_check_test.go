package flow

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/ledger"
)

// chainRig is a round rig that runs the workflow of the testdata folder in place of the example.
func chainRig(t *testing.T, name string) *roundRig {
	t.Helper()

	rig := newRoundRig(t, "")
	rig.h.oldBuild()
	rig.file = filepath.Join("testdata", name)

	return rig
}

func passIDs(chain roundChain) []string {
	ids := make([]string, 0, len(chain.passes))
	for _, pass := range chain.passes {
		ids = append(ids, pass.ID)
	}

	return ids
}

func TestRoundRig_ARoundItemRunFollowsTheChainOfPassesAndAContinueIsANewRunOfTheRoundItem(t *testing.T) {
	t.Parallel()

	rig := chainRig(t, "round_chain.star")

	first := rig.runRoundItem(t)
	require.NoError(t, first.err)
	assert.Equal(t, []string{"round-main-r1-p1", "round-main-r1-p2", "round-main-r1-p3"}, passIDs(first), "the round item run asks for pass 1, and each pass asks for the next until pass 3 stops")

	second := rig.continueRoundItem(t)
	require.NoError(t, second.err)
	assert.Equal(t, []string{"round-main-r1-p4", "round-main-r1-p5", "round-main-r1-p6"}, passIDs(second), "the continue is a new run of the round item and takes the passes after the last one")

	for _, chain := range []roundChain{first, second} {
		for _, pass := range chain.passes {
			assert.Equal(t, runDone, pass.State, pass.ID)
		}
	}

	for number := 1; number <= 6; number++ {
		row, err := rig.last.ledger.PassOf(t.Context(), "main", 1, number)
		require.NoError(t, err)
		assert.Equal(t, ledger.PassState(runDone), row.State, "pass %d", number)
		assert.Equal(t, number, row.Carried.Seen, "pass %d reads the state that the pass before it carried, across the continue", number)
	}
}

func TestRoundRig_ARoundItemRunThatAsksForNoPassFollowsNoChain(t *testing.T) {
	t.Parallel()

	rig := chainRig(t, "round_chain_none.star")

	chain := rig.runRoundItem(t)
	require.NoError(t, chain.err)
	assert.Empty(t, chain.passes)
}

func TestRoundRig_AWaitInAPassIsAnsweredByTheOwnerLoopAndTheChainFollowsOn(t *testing.T) {
	t.Parallel()

	rig := chainRig(t, "round_chain_wait.star")
	rig.answer = "go"

	chain := rig.runRoundItem(t)
	require.NoError(t, chain.err)
	assert.Equal(t, []string{"round-main-r1-p1", "round-main-r1-p2"}, passIDs(chain), "pass 1 waits for the owner, and its end starts pass 2")
	assert.Equal(t, []string{"What now?"}, rig.questions)
}
