package forgetest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
)

// alerting serves the alert read and the ready-mark read. down fails the alert read.
type alerting struct {
	memOptional
}

func (a alerting) OpenAlerts(context.Context, int, string) ([]model.Alert, error) {
	if a.down {
		return nil, errDown
	}

	return nil, nil
}

func TestCheckAbilities_AcceptsTheDeclaredSetAndFailsAWrongOne(t *testing.T) {
	t.Parallel()

	target := alerting{}

	r := &recorder{}
	forgetest.CheckAbilities(r, target, []forge.Ability{forge.AbilityAlerts, forge.AbilityAssignees, forge.AbilityReadyMarks})
	assert.Empty(t, r.failures, "the declared set is the set that the forge has")

	r = &recorder{}
	forgetest.CheckAbilities(r, target, []forge.Ability{forge.AbilityAssignees, forge.AbilityReadyMarks})
	require.Len(t, r.failures, 1, "an ability that the forge has and the set lacks")
	assert.Contains(t, r.failures[0], "security alerts")

	r = &recorder{}
	forgetest.CheckAbilities(r, target, []forge.Ability{forge.AbilityAlerts, forge.AbilityAssignees, forge.AbilityReadyMarks, forge.AbilityQueue})
	require.Len(t, r.failures, 1, "an ability that the set lists and the forge lacks")
	assert.Contains(t, r.failures[0], "queued merges")
}

func TestCheckAbilities_ABareForgeHasNoOptionalAbility(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckAbilities(r, memForge{}, nil)
	assert.Empty(t, r.failures, "the fake that lacks every optional ability has the empty set")

	r = &recorder{}
	forgetest.CheckAbilities(r, memForge{}, []forge.Ability{forge.AbilityStatuses})
	assert.Len(t, r.failures, 1, "a set that lists an ability that the bare forge lacks fails")
}

func TestTestForgeAbilities_PassesTheDeclaredSetOfAForge(t *testing.T) {
	t.Parallel()

	forgetest.TestForgeAbilities(t, memForge{}, nil)
}

func TestCheckAlertsFail_AcceptsAForgeThatErrorsAndFailsOneThatReadsAnEmptyList(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckAlertsFail(r, alerting{memOptional{down: true}})
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckAlertsFail(r, alerting{})
	assert.Equal(t, []string{"OpenAlerts: want an error from a failed command, got none"}, r.failures)
}

// merging serves the merged read of Fake for every base, as a forge that lists more than the base asked. Each flag breaks one part of the answer.
type merging struct {
	down         bool
	noBase       bool
	dropsClosing bool
	askedBase    bool
	dropsPull    bool
	extraNoBase  bool
}

func (m merging) MergedPulls(_ context.Context, base string) ([]model.MergedPull, error) {
	if m.down {
		return nil, errDown
	}

	pulls := []model.MergedPull{forgetest.SevenMerged(), forgetest.OtherMerged()}

	for i := range pulls {
		switch {
		case m.noBase:
			pulls[i].Base = ""
		case m.askedBase:
			pulls[i].Base = base
		case m.dropsClosing:
			pulls[i].Closing = nil
		}
	}

	if m.dropsPull {
		return pulls[:1], nil
	}

	if m.extraNoBase {
		pulls = append(pulls, model.MergedPull{Number: forgetest.MergedOtherPull + 1})
	}

	return pulls, nil
}

// A pull request with no base is on no asked base, so the comparison of the pull requests of a base never sees it. Only the check of the base field fails this forge.
func TestCheckMergedPulls_FailsAForgeThatListsOneExtraPullRequestWithNoBaseOnTheBaseFieldAlone(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckMergedPulls(r, merging{extraNoBase: true})

	require.NotEmpty(t, r.failures)

	for _, failure := range r.failures {
		assert.Contains(t, failure, "has no base, so the queue cannot judge it")
	}
}

func TestCheckMergedPulls_AcceptsAForgeThatListsEveryBaseAndFailsOneThatBreaksTheAnswer(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckMergedPulls(r, merging{})
	assert.Empty(t, r.failures)

	for name, broken := range map[string]merging{
		"a pull request with no base":           {noBase: true},
		"a closing list that is dropped":        {dropsClosing: true},
		"every pull request on the asked base":  {askedBase: true},
		"a merged pull request that is missing": {dropsPull: true},
		"a failed read":                         {down: true},
	} {
		r = &recorder{}
		forgetest.CheckMergedPulls(r, broken)
		assert.NotEmpty(t, r.failures, name)
	}
}

func TestCheckMergedFails_AcceptsAForgeThatErrorsAndFailsOneThatReadsAnEmptyList(t *testing.T) {
	t.Parallel()

	r := &recorder{}
	forgetest.CheckMergedFails(r, merging{down: true})
	assert.Empty(t, r.failures)

	r = &recorder{}
	forgetest.CheckMergedFails(r, merging{})
	assert.Equal(t, []string{"MergedPulls: want an error from a failed command, got none"}, r.failures)
}
