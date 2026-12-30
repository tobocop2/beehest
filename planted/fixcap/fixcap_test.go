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

func TestNextRound_RefusesTheRoundAfterTheLimitIsUsed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		used      int
		limit     int
		wantRound int
		wantRun   bool
		wantDone  bool
	}{
		{name: "last_allowed_round", used: 2, limit: 3, wantRound: 3, wantRun: true, wantDone: false},
		{name: "every_round_used", used: 3, limit: 3, wantRound: 4, wantRun: false, wantDone: true},
		{name: "single_round_used", used: 1, limit: 1, wantRound: 2, wantRun: false, wantDone: true},
		{name: "zero_limit", used: 0, limit: 0, wantRound: 1, wantRun: false, wantDone: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			round, ok := fixcap.NextRound(tc.used, tc.limit)
			assert.Equal(t, tc.wantRound, round)
			assert.Equal(t, tc.wantRun, ok)
			assert.Equal(t, tc.wantDone, fixcap.Exhausted(tc.used, tc.limit))
		})
	}
}
