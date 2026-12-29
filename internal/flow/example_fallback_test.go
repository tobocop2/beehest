package flow

import (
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
