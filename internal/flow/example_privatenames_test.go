package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rows of vars.private_names in the remediation example. The name is Acme Bank, and each public text holds it in another case.

const (
	privateName = "Acme Bank"
	privateText = "The ACME bank file fails."
)

// refusesTheName asserts that the run ended with the refusal of a posting step, and that the refusal holds no part of the name.
func refusesTheName(t *testing.T, err error) {
	t.Helper()

	require.ErrorContains(t, err, "matches the forbidden pattern 6 of the list", "the names follow the five attribution patterns")
	assert.NotContains(t, strings.ToLower(err.Error()), "acme")
}

func TestExamplePrivateNames_APostThatHoldsANameIsRefusedAndTheRefusalHoldsNoName(t *testing.T) {
	t.Parallel()

	names := []any{privateName}

	// The words of a lane go back to a fix. This is the draft of a run that took none, so its title is the title of the issue.
	t.Run("the pull request", func(t *testing.T) {
		t.Parallel()

		rig, file := exampleRig(t, func(int) string { return "approve" })
		rig.project.Vars["private_names"] = names
		oldExample(t, file, `patched("draft-text") and not `)
		rig.h.items.fields["title"] = privateText

		_, err := runPipeline(rig.h.engine(t), file)

		refusesTheName(t, err)
		assert.Empty(t, rig.h.forge.opened)
	})

	t.Run("the approval comment", func(t *testing.T) {
		t.Parallel()

		rig, file := exampleRig(t, func(int) string { return "approve" })
		rig.project.Vars["private_names"] = names
		withPlanText(rig, planPoints+"Fix the retry.\n\n"+privateText)

		_, err := runPipeline(rig.h.engine(t), file)

		refusesTheName(t, err)
		assert.Empty(t, rig.h.forge.notes)
	})

	t.Run("a filed issue", func(t *testing.T) {
		t.Parallel()

		_, writer, outcome := parkedRigWith(t, strings.Replace(parkedOne, "It spins.", privateText, 1), nil, func(rig *agentRig) {
			rig.project.Vars["private_names"] = names
		})

		refusesTheName(t, outcome.err)
		assert.Empty(t, writer.created)
	})

	t.Run("a hold note", func(t *testing.T) {
		t.Parallel()

		note := strings.Replace(holdNote, `"question":"`, `"question":"`+privateText+" ", 1)
		require.NotEqual(t, holdNote, note)

		rig, writer, file := holdingRig(t, "implement", note, "changes", 1)
		rig.project.Vars["private_names"] = names

		_, err := runPipeline(rig.h.engine(t), file)

		refusesTheName(t, err)
		assert.Empty(t, writer.notes)
	})
}

// The guard of the merge tests each line of the body and of the commit messages, and names a pattern by its position (internal/merge). These rows show that it gets the names.
func TestExamplePrivateNames_TheMergeAndTheHandOffGetTheNames(t *testing.T) {
	t.Parallel()

	holdsName := func(t *testing.T, patterns []string) {
		t.Helper()

		require.Len(t, patterns, 6)
		assert.Regexp(t, patterns[5], privateText)
		assert.NotRegexp(t, patterns[5], "a bank")
	}

	t.Run("merge", func(t *testing.T) {
		t.Parallel()

		rig := newRoundRig(t, "1")
		rig.project.Vars["private_names"] = []any{privateName}

		_, err := rig.run(t)

		require.NoError(t, err)
		require.NotEmpty(t, rig.merger.given)
		holdsName(t, rig.merger.given[0].ForbidText)
	})

	t.Run("hand-off", func(t *testing.T) {
		t.Parallel()

		rig := handOffRound(t, fakePull{State: "OPEN", Draft: true}, fakePull{State: "MERGED"})
		rig.project.Vars["private_names"] = []any{privateName}

		_, err := rig.run(t)

		require.NoError(t, err)
		require.Len(t, rig.merger.handed, 1)
		holdsName(t, rig.merger.handed[0].settings.ForbidText)
	})
}

func TestExamplePrivateNames_ARoundBranchThatHoldsANameIsRefusedByItsPosition(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		key, private, branch string
	}{
		"the base in another case":        {"base", "acmebank", "integration/AcmeBank-1"},
		"the branch of the next round":    {"next_base", "acmebank", "integration/acmebank-2"},
		"a space as a hyphen":             {"base", privateName, "integration/acme-bank-1"},
		"a space as an underscore":        {"next_base", privateName, "integration/acme_bank-2"},
		"a space as a dot":                {"base", privateName, "integration/acme.bank"},
		"a space as a slash":              {"base", privateName, "acme/bank/1"},
		"a space left out":                {"base", privateName, "integration/acmebank"},
		"a hyphen of the name left out":   {"base", "acme-bank", "integration/acmebank"},
		"a hyphen of the name as a slash": {"next_base", "acme-bank", "acme/bank"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			vars := varsWith("private_names", []any{"other", tc.private})
			round, found := vars["round"].(map[string]any)
			require.True(t, found)

			vars["round"] = with(round, map[string]any{tc.key: tc.branch})

			got := refusalOf(t, vars)

			assert.Contains(t, got, "REFUSE: vars.private_names has the entry 2 in the name of the branch vars.round."+tc.key+".")
			assert.NotContains(t, strings.ToLower(got), "acme")
		})
	}
}

func TestExamplePrivateNames_AWrongListIsRefusedWithoutItsValue(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]any{
		"a text":        "acmebank",
		"a short name":  []any{"acm"},
		"spaces only":   []any{"      "},
		"signs only":    []any{"-_./-_./"},
		"a short word":  []any{"a.c-m"},
		"a space after": []any{"acmebank "},
		"a space first": []any{" acmebank"},
		"a bool":        []any{true},
		"a backslash":   []any{`acme\Ebank`},
		"a line break":  []any{"acme\nbank"},
		"a later entry": []any{"acmebank", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := refusalOf(t, varsWith("private_names", value))

			assert.Contains(t, got, "REFUSE: vars.private_names ")
			assert.NotContains(t, got, "acm")
		})
	}

	_, err := settingsOf(t, varsWith("private_names", []any{privateName}))
	require.NoError(t, err)
}
