package gitlab_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const commitA = "0123456789abcdef0123456789abcdef01234567"

// commitsOf prints a compare answer that holds n commits.
func commitsOf(n int) string {
	return `{"compare_timeout":false,"commits":[` + strings.TrimSuffix(strings.Repeat("{},", n), ",") + `]}`
}

func TestCompare_NamesTheStandingFromTheTwoCounts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		ahead, behind int
		want          model.Comparison
	}{
		{"identical", 0, 0, model.Comparison{Status: "identical"}},
		{"ahead", 2, 0, model.Comparison{Status: "ahead", AheadBy: 2}},
		{"behind", 0, 3, model.Comparison{Status: "behind", BehindBy: 3}},
		{"diverged", 1, 4, model.Comparison{Status: "diverged", AheadBy: 1, BehindBy: 4}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(commitsOf(tc.ahead), "from="+commitA, "to=main")
			run.on(commitsOf(tc.behind), "from=main", "to="+commitA)

			got, err := newForge(t, run).Compare(t.Context(), commitA, "main")
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCompare_ATimedOutComparisonIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"compare_timeout":true,"commits":[]}`, "repository/compare")

	_, err := newForge(t, run).Compare(t.Context(), commitA, "main")
	require.ErrorContains(t, err, "timed out")
}

func TestCompare_AFailedReadOfEitherSideIsAnError(t *testing.T) {
	t.Parallel()

	first := &fakeGlab{}
	first.fail("glab: 500", "repository/compare")

	_, err := newForge(t, first).Compare(t.Context(), commitA, "main")
	require.ErrorContains(t, err, "cannot compare")

	second := &fakeGlab{}
	second.on(commitsOf(0), "from="+commitA)
	second.fail("glab: 500", "from=main")

	_, err = newForge(t, second).Compare(t.Context(), commitA, "main")
	require.ErrorContains(t, err, "cannot compare")
	require.NotErrorIs(t, err, forge.ErrNoCapability)
}
