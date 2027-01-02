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
		name          string
		used          int
		limit         int
		wantRound     int
		wantMayRun    bool
		wantExhausted bool
	}{
		{name: "last_round_below_the_limit_may_run", used: 2, limit: 3, wantRound: 3, wantMayRun: true, wantExhausted: false},
		{name: "every_round_used_refuses_the_next", used: 3, limit: 3, wantRound: 4, wantMayRun: false, wantExhausted: true},
		{name: "a_limit_of_one_refuses_the_second_round", used: 1, limit: 1, wantRound: 2, wantMayRun: false, wantExhausted: true},
		{name: "a_round_past_the_limit_stays_refused", used: 4, limit: 3, wantRound: 5, wantMayRun: false, wantExhausted: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			round, ok := fixcap.NextRound(tc.used, tc.limit)
			assert.Equal(t, tc.wantRound, round)
			assert.Equal(t, tc.wantMayRun, ok)
			assert.Equal(t, tc.wantExhausted, fixcap.Exhausted(tc.used, tc.limit))
		})
	}
}
