package github_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

// bansRun answers the three reads of the merge bans: the repository, the ref of the branch main, and the rules of its rulesets.
func bansRun(t *testing.T, repository, ref any, rules ...fields) *proctest.Scripted {
	t.Helper()

	run := &proctest.Scripted{}
	run.PlanContaining(toJSON(t, fields{"data": fields{"repository": repository}}), "mergeCommitAllowed")
	run.PlanContaining(toJSON(t, fields{"data": fields{"repository": ref}}), "refUpdateRule")
	run.Plan(toJSON(t, []any{rules}), "api", "--paginate", "--slurp", "repos/"+repo+"/rules/branches/main")

	return run
}

func TestMergeBans_NamesEachRuleOnce(t *testing.T) {
	t.Parallel()

	allowed := fields{"mergeCommitAllowed": true}
	linear := fields{"ref": fields{"refUpdateRule": fields{"requiresLinearHistory": true}}}
	free := fields{"ref": fields{"refUpdateRule": fields{"requiresLinearHistory": false}}}
	linearRule := fields{"type": "required_linear_history"}
	methods := func(names ...string) fields {
		return fields{"type": "pull_request", "parameters": fields{"allowed_merge_methods": names}}
	}

	for name, one := range map[string]struct {
		run  *proctest.Scripted
		want []model.MergeBan
	}{
		"no rule":                        {bansRun(t, allowed, free, fields{"type": "deletion"}), nil},
		"no merge commit in the setting": {bansRun(t, fields{"mergeCommitAllowed": false}, free, fields{"type": "deletion"}), []model.MergeBan{model.MergeBanRepository}},
		"linear in both places":          {bansRun(t, allowed, linear, linearRule), []model.MergeBan{model.MergeBanLinear}},
		"linear in the protection":       {bansRun(t, allowed, linear, fields{"type": "deletion"}), []model.MergeBan{model.MergeBanLinear}},
		"linear in a ruleset":            {bansRun(t, allowed, free, linearRule), []model.MergeBan{model.MergeBanLinear}},
		"merge is listed":                {bansRun(t, allowed, free, methods("squash", "merge")), nil},
		"a rule that lists no method":    {bansRun(t, allowed, free, methods()), nil},
		"one of two rules lacks merge":   {bansRun(t, allowed, free, methods("merge"), methods("squash")), []model.MergeBan{model.MergeBanMethods}},
		"every rule":                     {bansRun(t, fields{"mergeCommitAllowed": false}, linear, methods("rebase")), []model.MergeBan{model.MergeBanLinear, model.MergeBanMethods, model.MergeBanRepository}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := newForge(t, repo, one.run).MergeBans(t.Context(), "main")

			require.NoError(t, err)
			assert.Equal(t, one.want, got)
			require.Len(t, one.run.Calls, 3)
			assert.Contains(t, one.run.Calls[1], "r=refs/heads/main")
		})
	}
}

func TestMergeBans_AnAnswerThatDoesNotSayItIsAnErrorBesideTheBansThatWereRead(t *testing.T) {
	t.Parallel()

	linear := fields{"ref": fields{"refUpdateRule": fields{"requiresLinearHistory": true}}}
	linearRule := fields{"type": "required_linear_history"}

	for name, one := range map[string]struct {
		run  *proctest.Scripted
		want []model.MergeBan
		says string
	}{
		"no word on merge commits": {bansRun(t, fields{}, linear, fields{"type": "deletion"}), []model.MergeBan{model.MergeBanLinear}, "the answer does not say whether a merge commit is allowed"},
		"no repository":            {bansRun(t, fields{"mergeCommitAllowed": false}, nil, fields{"type": "deletion"}), []model.MergeBan{model.MergeBanRepository}, "cannot read the protection of the branch main: the answer holds no repository"},
		"no protection is shown":   {bansRun(t, fields{"mergeCommitAllowed": false}, fields{"ref": fields{"refUpdateRule": nil}}, fields{"type": "deletion"}), []model.MergeBan{model.MergeBanRepository}, "GitHub shows no protection of the branch main: the branch has none, or the token may not read it"},
		"no branch is shown":       {bansRun(t, fields{"mergeCommitAllowed": true}, fields{"ref": nil}, linearRule), []model.MergeBan{model.MergeBanLinear}, "GitHub shows no protection of the branch main"},
		"no answer that parses":    {bansRun(t, "x", linear, fields{"type": "deletion"}), []model.MergeBan{model.MergeBanLinear}, "cannot read the merge methods of the repository"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := newForge(t, repo, one.run).MergeBans(t.Context(), "main")

			require.ErrorContains(t, err, one.says)
			assert.Equal(t, one.want, got)
		})
	}
}

func TestMergeBans_EachFailedReadIsNamedInTheError(t *testing.T) {
	t.Parallel()

	f, _ := failing(t, "gh: Resource not accessible (HTTP 403)")

	got, err := f.MergeBans(t.Context(), "main")

	assert.Empty(t, got)
	require.ErrorContains(t, err, "cannot read the merge methods of the repository")
	require.ErrorContains(t, err, "cannot read the protection of the branch main")
	require.ErrorContains(t, err, "cannot read the rules of the branch main")
	require.ErrorContains(t, err, "HTTP 403")
}
