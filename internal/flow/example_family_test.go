package flow

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests cover the family check of the settings function of the example file: the review step must run on another model family than the implement, fix and fix_late steps.

// familySteps is vars.round.steps with a family on each named step, and the model of the step as its name.
func familySteps(families map[string]string) map[string]any {
	steps := map[string]any{}

	for step, family := range families {
		steps[step] = map[string]any{"model": "m-" + step, "family": family}
	}

	return steps
}

func TestExampleSettings_AReviewStepAndAnImplementStepOfOneFamilyAreRefusedAndTheErrorNamesBothSteps(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		families map[string]string
		other    string
	}{
		"the implement step":                     {map[string]string{"review": "f1", "implement": "f1"}, "implement"},
		"the fix step":                           {map[string]string{"review": "f1", "fix": "f1"}, "fix"},
		"the fix_late step":                      {map[string]string{"review": "f1", "fix_late": "f1"}, "fix_late"},
		"a case on the implement side only":      {map[string]string{"review": "f1", "implement": "F1"}, "implement"},
		"a case on the review side only":         {map[string]string{"review": "F1", "implement": "f1"}, "implement"},
		"a space on the review side only":        {map[string]string{"review": "f1 ", "implement": "f1"}, "implement"},
		"a space on the implement side only":     {map[string]string{"review": "f1", "fix_late": " f1"}, "fix_late"},
		"the review step states the default":     {map[string]string{"review": "Claude"}, "implement"},
		"the other step states the default":      {map[string]string{"fix": " CLAUDE "}, "fix"},
		"the review states it, the fix does not": {map[string]string{"review": "claude", "implement": "f1"}, "fix"},
	} {
		got := refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(test.families)})))

		assert.Contains(t, got, "vars.round.steps.review.family is", name)
		assert.Contains(t, got, "the family of the "+test.other+" step", name)
		assert.Contains(t, got, "vars.round.steps."+test.other+".family", name+": the fix names the other step")
	}

	// A blank waiver is no waiver, whether the project writes an empty text or spaces: a pair in which a step states its family is still refused.
	for _, blank := range []string{"", "  "} {
		got := refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"review": "f1", "implement": "f1"}), "review_family_waiver": blank})))

		assert.Contains(t, got, "vars.round.steps.review.family is \"f1\", the family of the implement step", "a blank waiver")

		got = refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"fix": "claude"}), "review_family_waiver": blank})))

		assert.Contains(t, got, "the family of the fix step", "a blank waiver covers the default pairs by default, and the pair of a stated family stays refused")
	}

	// A step that names the default family is a stated family: the default waiver does not cover its pair with the review step.
	got := refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"fix": "claude"})})))
	assert.Contains(t, got, "the family of the fix step")
}

func TestExampleSettings_AReviewStepOfTheFamilyOfTheFixStepOrTheFixLateStepIsRefusedAndTheErrorNamesThatStep(t *testing.T) {
	t.Parallel()

	for _, step := range []string{"fix", "fix_late"} {
		got := refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"review": "f1", "implement": "f2", step: "f1"})})))

		assert.Contains(t, got, "vars.round.steps.review.family is \"f1\", the family of the "+step+" step", step)

		// The same review step passes when the fix steps are of another family, and the implement step holds one family with the review step.
		_, err := settingsOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"review": "f1", "implement": "f2", step: "f3"})})))
		require.NoError(t, err, step)
	}
}

func TestExampleSettings_AWaiverThatLetsAReviewPassIsPublishedWithItsReasonAsTheValue(t *testing.T) {
	t.Parallel()

	same := familySteps(map[string]string{"review": "f1", "implement": "f1"})

	assert.Equal(t, "True|one vendor by contract", publishedWaiver(t, roundVars(with(roundSettings(), map[string]any{"steps": same, "review_family_waiver": "one vendor by contract"}))))
	assert.Equal(t, "False|None", publishedWaiver(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"review": "f2", "implement": "f1"}), "review_family_waiver": "one vendor by contract"}))), "a waiver that no review needs publishes nothing")
}

func TestExampleSettings_AReviewStepOfAnotherFamilyThanTheImplementStepPasses(t *testing.T) {
	t.Parallel()

	shown, err := settingsOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"review": "f2", "implement": "f1", "fix": "f1", "fix_late": "f1"})})))
	require.NoError(t, err)
	assert.Contains(t, shown, `"review": {"model": "m-review", "runner": "", "family": "f2"}`)
	assert.Contains(t, shown, `"fix_late": {"model": "m-fix_late", "runner": "", "family": "f1"}`)

	// The default steps carry no family and no waiver of the project: they are the Claude Code tiers, and the default waiver lets them pass with nothing published.
	shown, err = settingsOf(t, roundVars(roundSettings()))
	require.NoError(t, err)
	assert.Contains(t, shown, `"review": {"model": "opus", "runner": "", "family": "claude"}`)
	assert.Contains(t, shown, `"implement": {"model": "sonnet", "runner": "", "family": "claude"}`)

	// A project that names the family of one step keeps the default waiver for each pair of steps that name none.
	shown, err = settingsOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"implement": "f1"})})))
	require.NoError(t, err)
	assert.Contains(t, shown, `"implement": {"model": "m-implement", "runner": "", "family": "f1"}`)
	assert.Contains(t, shown, `"fix": {"model": "sonnet", "runner": "", "family": "claude"}`)

	// A blank waiver is no waiver, so the default waiver still covers the default tiers and nothing is published.
	for _, blank := range []string{"", "  "} {
		vars := roundVars(with(roundSettings(), map[string]any{"review_family_waiver": blank}))

		_, err = settingsOf(t, vars)
		require.NoError(t, err, "a blank waiver on the default tiers")
		assert.Equal(t, "False|None", publishedWaiver(t, vars), "a blank waiver is not published")
	}

	// The families that differ by case or by spaces on both sides are one family, and a different family stays different.
	shown, err = settingsOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"review": " F2 ", "implement": "f1", "fix": "f1", "fix_late": "f1"})})))
	require.NoError(t, err)
	assert.Contains(t, shown, `"review": {"model": "m-review", "runner": "", "family": "f2"}`, "the family is kept trimmed and folded")

	assert.Equal(t, "False|None", publishedWaiver(t, roundVars(roundSettings())), "the default waiver is not published")
	assert.Equal(t, "False|None", publishedWaiver(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"review": "f2", "implement": "f1"}), "review_family_waiver": "unused"}))), "a waiver that no review needs is not published")
}

func TestExampleSettings_ABlankOrMissingFamilyOnAStepOfAnotherRunnerIsRefusedAndNamesTheStep(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		entry map[string]any
		want  string
	}{
		"a runner and no family":    {map[string]any{"runner": "oc"}, "vars.round.steps.fix.family is missing"},
		"a model and no family":     {map[string]any{"model": "m"}, "vars.round.steps.fix.family is missing"},
		"a blank family":            {map[string]any{"runner": "oc", "family": " "}, "vars.round.steps.fix.family is \" \""},
		"an empty family":           {map[string]any{"model": "m", "family": ""}, "vars.round.steps.fix.family is \"\""},
		"a number as family":        {map[string]any{"model": "m", "family": json.Number("3")}, "vars.round.steps.fix.family is"},
		"a family and nothing else": {map[string]any{"family": " "}, "vars.round.steps.fix.family is \" \""},
	} {
		assert.Contains(t, refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": map[string]any{"fix": test.entry}}))), test.want, name)
	}

	// A family alone names the family of the default model of the step.
	shown, err := settingsOf(t, roundVars(with(roundSettings(), map[string]any{"steps": map[string]any{"review": map[string]any{"family": "f2"}}})))
	require.NoError(t, err)
	assert.Contains(t, shown, `"review": {"model": "opus", "runner": "", "family": "f2"}`)
}

func TestExampleSettings_AWaiverWithAReasonPassesAndIsPublishedToTheRun(t *testing.T) {
	t.Parallel()

	same := familySteps(map[string]string{"review": "f1", "implement": "f1"})

	shown, err := settingsOf(t, roundVars(with(roundSettings(), map[string]any{"steps": same, "review_family_waiver": "one vendor by contract"})))
	require.NoError(t, err)
	assert.Contains(t, shown, `"review_family_waiver": "one vendor by contract"`)

	assert.Equal(t, "True|one vendor by contract", publishedWaiver(t, roundVars(with(roundSettings(), map[string]any{"steps": same, "review_family_waiver": "one vendor by contract"}))))

	got := refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": same, "review_family_waiver": json.Number("3")})))
	assert.Contains(t, got, "vars.round.review_family_waiver is")
}
