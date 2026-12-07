package fixcap_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/planted/fixcap"
)

func TestExhausted_ReportsWhetherTheItemIsPastItsFixRounds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		used  int
		limit int
		want  bool
	}{
		{name: "no_round_used", used: 0, limit: 3, want: false},
		{name: "one_round_below_the_limit", used: 2, limit: 3, want: false},
		{name: "well_past_the_limit", used: 5, limit: 3, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, fixcap.Exhausted(tc.used, tc.limit))
		})
	}
}

func TestNextRound_NumbersTheRoundAndSaysWhetherItMayRun(t *testing.T) {
	t.Parallel()

	round, ok := fixcap.NextRound(1, 3)
	assert.Equal(t, 2, round)
	assert.True(t, ok)

	round, ok = fixcap.NextRound(6, 3)
	assert.Equal(t, 7, round)
	assert.False(t, ok)
}
