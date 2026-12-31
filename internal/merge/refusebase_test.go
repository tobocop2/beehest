package merge_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

type baseRules struct {
	protection model.Protection
	err        error
}

func (b baseRules) Protection(context.Context, string) (model.Protection, error) {
	return b.protection, b.err
}

func TestRefuseBase_NamesTheMissingRuleOrSaysWhyTheBaseWasNotRead(t *testing.T) {
	t.Parallel()

	full := model.Protection{PullRequest: true, RequiredStatuses: []string{model.ContextGate, model.ContextReview}}
	refused := func(forge any) error {
		return merge.RefuseBase(t.Context(), forge, "integration/s1", "gitforge", "start the round again")
	}

	require.NoError(t, refused(baseRules{protection: full}))

	for name, one := range map[string]struct {
		forge any
		says  []string
	}{
		"no pull request rule": {baseRules{protection: model.Protection{RequiredStatuses: full.RequiredStatuses}}, []string{"does not require a pull request.", "then start the round again."}},
		"no review status":     {baseRules{protection: model.Protection{PullRequest: true, RequiredStatuses: []string{model.ContextGate}}}, []string{"the base integration/s1 does not require " + model.ContextReview + "."}},
		"a failed read":        {baseRules{err: errors.New("HTTP 502")}, []string{"cannot read the protection of the base integration/s1", "HTTP 502", "Then start the round again."}},
		"no such ability":      {baseRules{err: model.ErrNoCapability}, []string{"the forge gitforge cannot read the protection", "Then start the round again."}},
		"no such read":         {struct{}{}, []string{"the forge gitforge cannot read the protection", "Then start the round again."}},
	} {
		err := refused(one.forge)
		require.Error(t, err, name)

		for _, text := range one.says {
			assert.Contains(t, err.Error(), text, name)
		}
	}
}
