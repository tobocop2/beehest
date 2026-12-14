package flow

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// skillCheckFlow is a workflow of one agent step, and then the statements of after. The prompt of the step declares one skill by the template function and one by an input.
// The step names a third skill with the skill keyword.
func skillCheckFlow(t *testing.T, after string) string {
	t.Helper()

	file := writeFlow(t, bodyFlow("agent(model = \"m\", prompt = \"a.md\", name = \"a\", skill = \"from-keyword\", inputs = {\"named\": \"from-input\"})\n"+after))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "a.md"), []byte("Run {{ skill \"from-template\" }} and {{ skill .named }}.\n"), 0o600))

	return file
}

func TestDryRun_TheSkillsThatThePromptsDeclareAreReported(t *testing.T) {
	t.Parallel()

	var (
		out  bytes.Buffer
		seen []string
	)

	check := WithSkillCheck(func(skills []string) string {
		seen = skills

		return ""
	})

	require.NoError(t, DryRun(t.Context(), flowModules(), skillCheckFlow(t, ""), "12", map[string]string{}, &out, check), out.String())
	assert.Equal(t, []string{"from-template", "from-input", "from-keyword"}, seen, "the template function, the input and the skill keyword, in the order of the request")
}

func TestDryRun_ASkillCheckThatReturnsTextPrintsItAndFailsTheRun(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	err := DryRun(t.Context(), flowModules(), skillCheckFlow(t, ""), "12", map[string]string{}, &out, WithSkillCheck(func([]string) string { return "runner b: no skill" }))

	require.ErrorIs(t, err, errSkillsMissing)
	assert.Contains(t, out.String(), "runner b: no skill\n")
	assert.Contains(t, out.String(), "agent:a#1", "the steps print before the problem")
}

func TestDryRun_ASkillCheckThatReturnsNothingPassesAndNoCheckPasses(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	require.NoError(t, DryRun(t.Context(), flowModules(), skillCheckFlow(t, ""), "12", map[string]string{}, &out, WithSkillCheck(func([]string) string { return "" })), out.String())
	require.NoError(t, DryRun(t.Context(), flowModules(), skillCheckFlow(t, ""), "12", map[string]string{}, &out, WithSkillCheck(nil)), out.String())
}

func TestDryRun_ASkillThatTwoStepsDeclareIsReportedOnce(t *testing.T) {
	t.Parallel()

	var (
		out  bytes.Buffer
		seen []string
	)

	file := writeFlow(t, bodyFlow(
		"agent(model = \"m\", prompt = \"a.md\", name = \"a\", skill = \"from-keyword\", inputs = {\"named\": \"from-input\"})\n"+
			"agent(model = \"m\", prompt = \"a.md\", name = \"b\", skill = \"from-keyword\", inputs = {\"named\": \"from-input\"})\n"))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "a.md"), []byte("Run {{ skill \"from-template\" }} and {{ skill .named }}.\n"), 0o600))

	check := WithSkillCheck(func(skills []string) string {
		seen = skills

		return ""
	})

	require.NoError(t, DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &out, check), out.String())
	assert.Equal(t, []string{"from-template", "from-input", "from-keyword"}, seen, "two steps declare the same three skills, and each is reported once")
}

func TestDryRun_ARunThatFailsInTheFileDoesNotCallTheSkillCheck(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	called := false
	check := WithSkillCheck(func([]string) string {
		called = true

		return "runner b: no skill"
	})

	err := DryRun(t.Context(), flowModules(), skillCheckFlow(t, "fail(\"the file fails\")\n"), "12", map[string]string{}, &out, check)

	require.Error(t, err)
	require.NotErrorIs(t, err, errSkillsMissing)
	assert.False(t, called, "the failure of the file is the problem to fix first")
}

func TestDryRun_ARunThatEndsEarlyStillChecksTheSkillsOfTheStepsItRanAndExitsWithTheSkillProblem(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	after := "send(to = \"item:30\", topic = \"landed\", value = \"pr 5\", name = \"tell\")\n"
	err := DryRun(t.Context(), flowModules(), skillCheckFlow(t, after), "12", map[string]string{}, &out, WithSkillCheck(func([]string) string { return "runner b: no skill" }))

	require.ErrorIs(t, err, errSkillsMissing, out.String())
	require.NotErrorIs(t, err, ErrDryRunEndedEarly, "a missing skill ends the run with exit 1, not 3")

	out.Reset()

	err = DryRun(t.Context(), flowModules(), skillCheckFlow(t, after), "12", map[string]string{}, &out, WithSkillCheck(func([]string) string { return "" }))

	require.ErrorIs(t, err, ErrDryRunEndedEarly, "with no skill problem the run still ends early")
}
