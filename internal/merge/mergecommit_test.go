package merge_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

func TestRefuseMergeBans_NamesEachRuleAndWhatToChange(t *testing.T) {
	t.Parallel()

	require.NoError(t, merge.RefuseMergeBans("main", nil, "go on"))

	err := merge.RefuseMergeBans("main", []model.MergeBan{model.MergeBanRepository, model.MergeBanLinear, model.MergeBanMethods}, "start the round again")

	require.Error(t, err)
	assert.Equal(t, "REFUSE: the base main does not accept a merge commit, and beehest merges with a merge commit only.\n"+
		"        The repository does not allow merge commits. Allow them in the settings of the repository.\n"+
		"        A rule on main requires a linear history. Remove it from the branch protection and the rulesets, or give the round a base that the rule does not match.\n"+
		"        A ruleset on main does not list `merge` in its allowed merge methods. Add `merge` to them, or give the round a base that the ruleset does not match.\n"+
		"        Then start the round again.", err.Error())
}
