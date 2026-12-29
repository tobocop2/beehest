package flow

import (
	"maps"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

// fallbackEntry is a valid fallback of a step, with the keys in change replaced or, for a nil value, removed.
func fallbackEntry(change map[string]any) map[string]any {
	entry := map[string]any{"model": "free-model", "runner": "oc-free", "family": "other", "free": true}

	for key, value := range change {
		if value == nil {
			delete(entry, key)
		} else {
			entry[key] = value
		}
	}

	return entry
}

// implementWith is the vars of a round whose implement step names a runner and the given fallback.
func implementWith(fallback any) map[string]any {
	entry := map[string]any{"model": "glm", "runner": "oc-go", "family": "glm"}
	if fallback != nil {
		entry["fallback"] = fallback
	}

	return roundVars(with(roundSettings(), map[string]any{"steps": map[string]any{"implement": entry}}))
}

func TestExampleSettings_AFallbackOfARoleIsValidated(t *testing.T) {
	t.Parallel()

	shown, err := settingsOf(t, implementWith(nil))
	require.NoError(t, err)
	require.NotContains(t, shown, "oc-free", "a role with no fallback is the control")

	shown, err = settingsOf(t, implementWith(fallbackEntry(nil)))
	require.NoError(t, err)
	require.Contains(t, shown, "oc-free")

	refusals := []struct {
		name     string
		fallback any
		want     []string
	}{
		{"missing model", fallbackEntry(map[string]any{"model": nil}), []string{"fallback.model", "missing"}},
		{"missing runner", fallbackEntry(map[string]any{"runner": nil}), []string{"fallback.runner", "missing"}},
		{"missing family", fallbackEntry(map[string]any{"family": nil}), []string{"fallback.family", "missing"}},
		{"missing free", fallbackEntry(map[string]any{"free": nil}), []string{"fallback.free", "missing"}},
		{"not free", fallbackEntry(map[string]any{"free": false}), []string{"fallback.free", "paid"}},
		{"not a dict", "x", []string{"fallback", "dict"}},
		{"unknown key", fallbackEntry(map[string]any{"cost": 1}), []string{"fallback.cost"}},
		{"blank model", fallbackEntry(map[string]any{"model": " "}), []string{"fallback.model", "non-blank"}},
		{"same runner", fallbackEntry(map[string]any{"runner": "oc-go"}), []string{"same runner"}},
		{"nested", fallbackEntry(map[string]any{"fallback": fallbackEntry(nil)}), []string{"fallback.fallback"}},
	}

	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			t.Parallel()

			shown, err := settingsOf(t, implementWith(refusal.fallback))
			require.Error(t, err)

			for _, word := range refusal.want {
				require.Contains(t, shown+err.Error(), word)
			}
		})
	}
}

func TestExampleSettings_AReviewFallbackOfTheFamilyOfAnImplementerStepNeedsTheWaiver(t *testing.T) {
	t.Parallel()

	review := func(waiver string) map[string]any {
		steps := map[string]any{
			"implement": map[string]any{"model": "glm", "runner": "oc-go", "family": "glm"},
			"review":    map[string]any{"model": "mm", "runner": "oc-mm", "family": "mm", "fallback": fallbackEntry(map[string]any{"family": "glm"})},
		}

		return roundVars(with(roundSettings(), map[string]any{"steps": steps, "review_family_waiver": waiver}))
	}

	_, err := settingsOf(t, review(""))
	require.ErrorContains(t, err, "steps.review.fallback.family")

	steps := map[string]any{
		"implement": map[string]any{"model": "glm", "runner": "oc-go", "family": "glm", "fallback": fallbackEntry(map[string]any{"family": "mm"})},
		"review":    map[string]any{"model": "mm", "runner": "oc-mm", "family": "mm"},
	}
	_, err = settingsOf(t, roundVars(with(roundSettings(), map[string]any{"steps": steps, "review_family_waiver": ""})))
	require.ErrorContains(t, err, "steps.review.family", "the fallback of the implementer step shares the family of the review step")

	shown, err := settingsOf(t, review("the free tier has one family"))
	require.NoError(t, err)
	require.Contains(t, shown, "oc-mm")
}

// The sweep step loads a skill and names the fallback of the implement step, so a fallback on a runner that cannot load one stops the run before any agent is paid.
func TestExampleFallback_AnImplementFallbackOnARunnerWithNoSkillLineIsRefusedBeforeAnyAgentStarts(t *testing.T) {
	t.Parallel()

	for name, loads := range map[string]bool{"a runner that loads skills": true, "a runner with no skill line": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			rig.project.RunnerSkillLoads = map[string]bool{"oc-free": loads}
			rig.setRound("review_family_waiver", "one family on purpose")
			rig.setRound("steps", map[string]any{"implement": map[string]any{"fallback": fallbackEntry(nil)}})

			_, err := runPipeline(rig.h.engine(t), file)

			if loads {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, "the fallback runner oc-free of step implement has no line that loads a skill before the first turn")
			require.Empty(t, rig.h.agents.seen(), "no agent started")
		})
	}
}

// reviewRemedy finds the two ways out that the refusal offers beside the waiver: the keys of the review step, and the keys of the other step.
var reviewRemedy = regexp.MustCompile(`Review on another family: set (.+) or (.+), or state the reason`)

var familyKey = regexp.MustCompile(`vars\.round\.steps\.(\w+)\.((?:fallback\.)?family)`)

// A review step and an implementer step can meet on a family through either fallback. Each way out that the refusal names must end in settings that pass.
func TestExampleSettings_EachRemedyOfTheReviewFamilyRefusalPasses(t *testing.T) {
	t.Parallel()

	entry := func(family, fallbackFamily string) map[string]any {
		got := map[string]any{}
		if family != "" {
			got = map[string]any{"model": "m-" + family, "runner": "oc-go", "family": family}
		}

		if fallbackFamily != "" {
			got["fallback"] = fallbackEntry(map[string]any{"family": fallbackFamily})
		}

		return got
	}

	cases := []struct {
		name          string
		review, other map[string]any
		step          string
		want          []string
	}{
		{"no fallback", entry("", ""), entry("claude", ""), "implement", []string{"the family of the implement step", "set vars.round.steps.review.family or vars.round.steps.implement.family, or state"}},
		{"the other fallback", entry("", ""), entry("x", "claude"), "implement", []string{"the family of the fallback of the implement step", "vars.round.steps.implement.fallback.family"}},
		{"both families of the other step", entry("r", ""), entry("r", "r"), "implement", []string{"vars.round.steps.implement.family", "vars.round.steps.implement.fallback.family"}},
		{"crossed families", entry("r", "s"), entry("s", "r"), "implement", []string{"vars.round.steps.implement.family", "vars.round.steps.implement.fallback.family"}},
		{"the review fallback", entry("r", "s"), entry("s", ""), "implement", []string{`is "s"`, "vars.round.steps.review.fallback.family"}},
		{"the fallback of the fix step", entry("r", ""), entry("x", "r"), "fix", []string{"the family of the fallback of the fix step", "vars.round.steps.fix.fallback.family"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			requireEachRemedyPasses(t, map[string]map[string]any{"review": c.review, c.step: c.other}, c.want)
		})
	}
}

// requireEachRemedyPasses requires that the steps are refused with the wanted words, and that each way out of the refusal passes.
func requireEachRemedyPasses(t *testing.T, steps map[string]map[string]any, want []string) {
	t.Helper()

	shown, err := settingsWithNoWaiver(t, steps, nil)
	require.Error(t, err)

	refusal := shown + err.Error()
	for _, word := range want {
		require.Contains(t, refusal, word)
	}

	remedies := reviewRemedy.FindStringSubmatch(refusal)
	require.NotEmpty(t, remedies, refusal)

	for _, remedy := range remedies[1:] {
		keys := familyKey.FindAllStringSubmatch(remedy, -1)
		require.NotEmpty(t, keys, remedy)

		_, err := settingsWithNoWaiver(t, steps, keys)
		require.NoError(t, err, "the remedy %q of %q", remedy, refusal)
	}
}

// settingsWithNoWaiver reads the settings of the steps, with each named key set to a family that no other step has.
func settingsWithNoWaiver(t *testing.T, steps map[string]map[string]any, keys [][]string) (string, error) {
	t.Helper()

	changed := map[string]any{}

	for name, step := range steps {
		if copied := withNewFamilies(name, step, keys); len(copied) > 0 {
			changed[name] = copied
		}
	}

	return settingsOf(t, roundVars(with(roundSettings(), map[string]any{"steps": changed, "review_family_waiver": ""})))
}

// withNewFamilies returns a copy of the step of the name, with the family of each key of that step set to "z".
func withNewFamilies(name string, step map[string]any, keys [][]string) map[string]any {
	copied := maps.Clone(step)
	var fallback map[string]any
	if got, ok := copied["fallback"].(map[string]any); ok {
		fallback = maps.Clone(got)
		copied["fallback"] = fallback
	}

	for _, key := range keys {
		switch {
		case key[1] != name:
		case key[2] == "family":
			copied["family"] = "z"
		default:
			fallback["family"] = "z"
		}
	}

	return copied
}

// A step with only a fallback counts as a step that names its family, so the default waiver does not cover the pair.
func TestExampleSettings_AStepWithOnlyAFallbackNamesItsFamily(t *testing.T) {
	t.Parallel()

	steps := map[string]any{"implement": map[string]any{"fallback": fallbackEntry(map[string]any{"family": "claude"})}}

	_, err := settingsOf(t, roundVars(with(roundSettings(), map[string]any{"steps": steps, "review_family_waiver": ""})))
	require.ErrorContains(t, err, "steps.review.family")
}

// Only the value True makes a fallback free.
func TestExampleSettings_AFallbackWhoseFreeIsNotTrueIsRefused(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]any{"one": 1, "a word": "yes", "nothing": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fallback := fallbackEntry(nil)
			fallback["free"] = value

			shown, err := settingsOf(t, implementWith(fallback))
			require.Error(t, err)
			require.Contains(t, shown+err.Error(), "fallback.free")
			require.Contains(t, shown+err.Error(), "paid")
		})
	}
}
