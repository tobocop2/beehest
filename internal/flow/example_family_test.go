package flow

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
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

// publishedWaiver runs settings(facts()) in a child run of the example file and returns what the parent reads from the key review_family_waiver of the child: "False" when the child published nothing.
func publishedWaiver(t *testing.T, vars map[string]any) string {
	t.Helper()

	h := newHarness(t)
	h.facts = func(project string) model.Project { return model.Project{Name: project, Vars: vars} }

	text, err := os.ReadFile(filepath.Join("..", "..", "examples", "remediation", "workflow.star"))
	require.NoError(t, err)

	renamed := strings.Replace(string(text), "def main(item):", "def _unused_main(item):", 1)
	require.NotEqual(t, string(text), renamed)

	flow := renamed + `
def worker(item):
    settings(facts())

def main(item):
    runs = spawn(items = ["21"], entry = "worker", name = "fan")
    gather(runs, name = "fan")
    p = progress(runs, "review_family_waiver", name = "peek")[0]
    fail("W=%s|%s" % (p.set, p.value))
`
	file := filepath.Join(t.TempDir(), "workflow.star")
	require.NoError(t, os.WriteFile(file, []byte(flow), 0o600)) //nolint:gosec // the copy of the example file goes to a temporary folder of the test

	_, err = h.engine(t).RunFile(testItem, testProject, file, modeOff())
	require.Error(t, err)

	_, shown, found := strings.Cut(err.Error(), "W=")
	require.True(t, found, err.Error())

	line, _, _ := strings.Cut(shown, "\n")

	return line
}

func TestExampleSettings_AReviewStepAndAnImplementStepOfOneFamilyAreRefusedAndTheErrorNamesBothSteps(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		families map[string]string
		other    string
	}{
		"the implement step": {map[string]string{"review": "f1", "implement": "f1"}, "implement"},
		"the fix step":       {map[string]string{"review": "f1", "fix": "f1"}, "fix"},
		"the fix_late step":  {map[string]string{"review": "f1", "fix_late": "f1"}, "fix_late"},
		"a trailing space":   {map[string]string{"review": "f1 ", "fix_late": "f1 "}, "fix_late"},
	} {
		got := refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(test.families)})))

		assert.Contains(t, got, "vars.round.steps.review.family is", name)
		assert.Contains(t, got, "the family of the "+test.other+" step", name)
		assert.Contains(t, got, "vars.round.steps."+test.other+".family", name+": the fix names the other step")
	}

	// A blank waiver is no waiver, whether the project writes an empty text or spaces.
	for _, blank := range []string{"", "  "} {
		got := refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"review": "f1", "implement": "f1"}), "review_family_waiver": blank})))

		assert.Contains(t, got, "vars.round.steps.review.family is \"f1\", the family of the implement step", "a blank waiver")
	}

	// A blank waiver refuses the default tiers too, which are one family.
	got := refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"fix": "claude"}), "review_family_waiver": ""})))
	assert.Contains(t, got, "the family of the implement step")

	// A step that names the default family is a stated family: the default waiver does not cover its pair with the review step.
	got = refusalOf(t, roundVars(with(roundSettings(), map[string]any{"steps": familySteps(map[string]string{"fix": "claude"})})))
	assert.Contains(t, got, "the family of the fix step")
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
