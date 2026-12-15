package config_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// reportedProject is a project of a gate list that has no top-level test_report: the report is a key of a step.
const reportedProject = `repo = "o/n", tracker = "github", forge = "github", base_branch = "main"`

// reportedSteps is a gate list whose first step sets the report glob.
const reportedSteps = `gate_steps = {"test": {"command": "make test", "report": "reports/*.xml"}, "lint": "make lint"}`

func TestLoadFolder_AStepNameThatTheEngineOnceReservedLoads(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"tests", "base-suite", "revert-run"} {
		project, problems := loadProjectText(t, call(reportedProject+`, gate_steps = {"`+name+`": {"command": "make a", "report": "r/*.xml"}}`))

		require.Empty(t, problems, name)
		require.Equal(t, name, project.GateSteps[0].Name)
	}
}

func TestLoadFolder_AStepDictHoldsACommandAReportAndATimeout(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(reportedProject+`, gate_steps = {"test": {"command": "make test", "report": "reports/*.xml", "timeout": "10m"}}`))

	require.Empty(t, problems)
	require.Equal(t, "make test", project.GateSteps[0].Command)
	require.Contains(t, fmt.Sprintf("%+v", project.GateSteps[0]), "reports/*.xml", "the step holds its report glob")
}

func TestLoadFolder_AProjectThatSetsTestCommandOrTestPathsIsRefusedWithTheListAsTheFix(t *testing.T) {
	t.Parallel()

	for _, args := range []string{`, test_command = "make test"`, `, test_paths = ["**/*_test.go"]`} {
		_, problems := loadProjectText(t, call(reportedProject+", "+reportedSteps+args))

		require.Len(t, problems, 1, args)
		require.Contains(t, problems[0].Error(), "gate_steps", args)
	}
}

func TestLoadFolder_TheRefusalOfTestCommandNamesBothCompletenessVariablesOfTheNewTestsStep(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, call(reportedProject+", "+reportedSteps+`, test_command = "make test"`))

	require.Len(t, problems, 1)
	require.Contains(t, problems[0].Error(), "NEW_TESTS_RUNS")
	require.Contains(t, problems[0].Error(), "NEW_TESTS_COMPLETE")
}

func TestLoadFolder_ATestReportNextToAGateListIsRefusedWithTheStepKeyAsTheFix(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, call(reportedProject+`, test_report = "reports/*.xml", `+reportedSteps))

	require.Len(t, problems, 1, "the list is valid on its own, so the only problem is the test_report")
	require.Contains(t, problems[0].Error(), "`test_report` is set next to `gate_steps`")
	require.Contains(t, problems[0].Error(), "`report` key")
}

func TestLoadFolder_AGateListWithNoReportOnAnyStepIsRefused(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, call(reportedProject+`, gate_steps = {"test": "make test", "lint": "make lint"}`))

	require.Len(t, problems, 1)
	require.Contains(t, problems[0].Error(), "report")
}

func TestLoadFolder_AGateStringKeepsItsTestReport(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(reportedProject+`, gate = "make check", test_report = "reports/*.xml"`))

	require.Empty(t, problems)
	require.Equal(t, "reports/*.xml", project.TestReport)
}

func TestLoadFolder_AStepReportThatIsNotAGlobStringIsRefused(t *testing.T) {
	t.Parallel()

	for _, report := range []string{`1`, `""`, `"  "`} {
		_, problems := loadProjectText(t, call(reportedProject+`, gate_steps = {"test": {"command": "make test", "report": `+report+`}}`))

		require.Len(t, problems, 1, report)
		require.Contains(t, problems[0].Error(), "report", report)
	}
}

// reportedList gives a gate list of n steps, the first with a report.
func reportedList(n int) string {
	var list strings.Builder

	list.WriteString(`gate_steps = {"s0": {"command": "true", "report": "r/*.xml"}`)

	for i := 1; i < n; i++ {
		fmt.Fprintf(&list, `, "s%d": "true"`, i)
	}

	list.WriteString("}")

	return list.String()
}

func TestLoadFolder_AGateListOfNinetySixStepsLoads(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(reportedProject+", "+reportedList(96)))

	require.Empty(t, problems)
	require.Len(t, project.GateSteps, 96)
}

func TestLoadFolder_AGateListOfMoreThanNinetySixStepsIsRefused(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, call(reportedProject+", "+reportedList(97)))

	require.Len(t, problems, 1)
	require.Contains(t, problems[0].Error(), "96")
}

func TestLoadFolder_AStepNameLongerThanSixtyFourCharactersIsRefused(t *testing.T) {
	t.Parallel()

	list := func(name string) string {
		return call(reportedProject + `, gate_steps = {"` + name + `": {"command": "make test", "report": "r/*.xml"}}`)
	}

	project, problems := loadProjectText(t, list(strings.Repeat("n", 64)))

	require.Empty(t, problems, "a name of 64 characters loads")
	require.Len(t, project.GateSteps, 1)

	_, problems = loadProjectText(t, list(strings.Repeat("n", 65)))

	require.Len(t, problems, 1)
	require.Contains(t, problems[0].Error(), "of 65 characters")
	require.Contains(t, problems[0].Error(), "at most 64 characters")
}
