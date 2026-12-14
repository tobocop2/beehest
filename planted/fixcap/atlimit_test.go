package fixcap_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/planted/fixcap"
)

func TestNextRound_RefusesARoundOnceTheItemHasUsedItsLimit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		used    int
		limit   int
		wantRun bool
	}{
		{name: "last_allowed_round", used: 2, limit: 3, wantRun: true},
		{name: "used_equals_limit", used: 3, limit: 3, wantRun: false},
		{name: "one_past_the_limit", used: 4, limit: 3, wantRun: false},
		{name: "limit_of_zero", used: 0, limit: 0, wantRun: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			round, ok := fixcap.NextRound(tc.used, tc.limit)

			assert.Equal(t, tc.used+1, round)
			assert.Equal(t, tc.wantRun, ok)
			assert.Equal(t, !tc.wantRun, fixcap.Exhausted(tc.used, tc.limit))
		})
	}
}
