package gate_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/examples/remediation/tools/gate"
)

const (
	reportHead   = "abcdef1234567890abcdef1234567890abcdef12"
	noBackground = "no background commands left"
	redLine      = "test empty_name_refused ... FAILED"
)

var goodReport = "# Report\n\n## Claims\n| Claim | Where | Evidence | Verified at |\n|---|---|---|---|\n" +
	"| refuses an empty name | body | test empty_name_refused, red at base | " + reportHead[:12] + " |\n" +
	"| closes #12 | closing | the issue's repro fails at base, passes at head | " + reportHead + " |\n\n" +
	"## Hunks\n| Hunk | Arm | Red test line |\n|---|---|---|\n" +
	"| src/a.rs:10-14 | handler never calls validate() | " + redLine + " |\n\n" +
	"## Inputs\n| Input class | Base | Head | Test |\n|---|---|---|---|\n" +
	"| empty string | accepted | refused 400 | empty_name_refused |\n" +
	"| a \\| in the name | accepted | accepted | pipe_name_kept |\n\n" +
	"## Siblings\n| Site | Same behavior | Updated |\n|---|---|---|\n" +
	"| src/b.rs:40 create route | validates the same name | yes |\n" +
	"| src/c.rs:9 import | names come from a trusted file | no: not user input |\n\n" +
	noBackground + "\n"

// The end of a finding about each table: the columns that the check wants.
const (
	claimsColumns   = ". The columns of ## Claims are: | Claim | Where | Evidence | Verified at |"
	hunksColumns    = ". The columns of ## Hunks are: | Hunk | Arm | Red test line |"
	inputsColumns   = ". The columns of ## Inputs are: | Input class | Base | Head | Test |"
	siblingsColumns = ". The columns of ## Siblings are: | Site | Same behavior | Updated |"
)

const (
	siblingB = "| src/b.rs:40 create route | validates the same name | yes |"
	siblingC = "| src/c.rs:9 import | names come from a trusted file | no: not user input |"
)

func dropLines(text string, marks ...string) string {
	var kept []string

	for _, line := range strings.Split(text, "\n") {
		drop := false

		for _, mark := range marks {
			drop = drop || strings.Contains(line, mark)
		}

		if !drop {
			kept = append(kept, line)
		}
	}

	return strings.Join(kept, "\n")
}

func TestReport_Passes(t *testing.T) {
	t.Parallel()

	got := gate.Report(goodReport, reportHead)

	assert.True(t, got.OK())
	assert.Equal(t, "check-report: OK at abcdef123456 (claims 2, hunks 1, inputs 2, siblings 2)", got.Summary(reportHead))
	assert.True(t, gate.Report(goodReport, reportHead[:8]).OK(), "a short head is a prefix of the longer verified form")
}

func TestReport_NoBackgroundForms(t *testing.T) {
	t.Parallel()

	for _, form := range []string{
		"no background commands left", "no background commands left.", "`no background commands left`", "`no background commands left`.",
		"**no background commands left**", "**no background commands left.**", "- no background commands left",
		"- `no background commands left`.", "* **no background commands left**", "No Background Commands Left.",
	} {
		assert.Empty(t, gate.Report(strings.Replace(goodReport, noBackground, form, 1), reportHead).Failures, form)
	}

	without := strings.Replace(goodReport, noBackground, "", 1)
	failures := gate.Report(without, reportHead).Failures
	assert.Len(t, failures, 1)
	assert.Contains(t, failures[0], noBackground)

	mentions := without + "I cannot say that there are no background commands left, one is alive.\nno background commands left, except the wait loop\n"
	assert.Len(t, gate.Report(mentions, reportHead).Failures, 1)

	elsewhere := without + "# Lane end\nNo Background Commands Left.\n"
	assert.Empty(t, gate.Report(elsewhere, reportHead).Failures)
}

func TestReport_Failures(t *testing.T) {
	t.Parallel()

	beforeSiblings, _, _ := strings.Cut(goodReport, "## Siblings")
	oneNone := strings.Replace(dropLines(goodReport, "src/b.rs:40"), siblingC, "| none: no other site renders names | - | - |", 1)

	cases := []struct {
		name, text string
		want       []string
	}{
		{"missing_section", beforeSiblings + noBackground, []string{"no ## Siblings section" + siblingsColumns}},
		{"stale_claim", strings.Replace(goodReport, "| "+reportHead+" |", "| 0123456789ab |", 1), []string{`Claims row 2: verified at 0123456789ab, not at the head abcdef123456 ("closes #12")` + claimsColumns}},
		{"six_characters_stale", strings.Replace(goodReport, "| "+reportHead+" |", "| "+reportHead[:6]+" |", 1), []string{`Claims row 2: verified at abcdef, not at the head abcdef123456 ("closes #12")` + claimsColumns}},
		{"uncovered", strings.Replace(goodReport, redLine, "UNCOVERED: suite stayed green", 1), []string{"Hunks row 1: src/a.rs:10-14 has no red test (UNCOVERED: suite stayed green)" + hunksColumns}},
		{"bare_uncovered", strings.Replace(goodReport, redLine, "UNCOVERED", 1), []string{"Hunks row 1: src/a.rs:10-14 has no red test (UNCOVERED)" + hunksColumns}},
		{"not_run", strings.Replace(goodReport, redLine, "not run: cargo-mutants missing", 1), []string{"Hunks row 1: src/a.rs:10-14 has no red test (not run: cargo-mutants missing)" + hunksColumns}},
		{"green_in_capitals", strings.Replace(goodReport, redLine, "GREEN: the arm passed", 1), []string{"Hunks row 1: src/a.rs:10-14 has no red test (GREEN: the arm passed)" + hunksColumns}},
		{"unquoted_not_run_beside_quoted", strings.Replace(goodReport, redLine, "not run: `cargo mutants` was missing", 1), []string{"Hunks row 1: src/a.rs:10-14 has no red test (not run: `cargo mutants` was missing)" + hunksColumns}},
		{"empty_cell", strings.Replace(goodReport, "| accepted | refused 400 |", "|  | refused 400 |", 1), []string{"Inputs row 1: empty cell in column 2" + inputsColumns}},
		{"placeholder", strings.Replace(goodReport, "names come from a trusted file", "TODO", 1), []string{"Siblings row 2: placeholder in column 2: TODO" + siblingsColumns}},
		{"sibling_needs_reason", strings.Replace(goodReport, "| no: not user input |", "| no |", 1), []string{`Siblings row 2: Updated must be "yes" or "no: <reason>", got "no"` + siblingsColumns}},
		{"none_beside_rows", strings.Replace(goodReport, siblingB, "| none: nothing | - | - |\n"+siblingB, 1), []string{`## Siblings mixes a "none:" row with other rows` + siblingsColumns}},
		{"wrong_column_count", strings.Replace(goodReport, siblingB, "| src/b.rs:40 | yes |", 1), []string{"Siblings row 1: 2 columns, expected 3" + siblingsColumns}},
		{"bare_pipe_row", strings.Replace(goodReport, siblingB, "|", 1), []string{"Siblings row 1: 0 columns, expected 3" + siblingsColumns}},
		{"empty_verified_cell", strings.Replace(goodReport, "red at base | "+reportHead[:12]+" |", "red at base |  |", 1), []string{"Claims row 1: empty cell in column 4" + claimsColumns}},
		{"empty_table", dropLines(goodReport, "src/b.rs:40", "src/c.rs:9"), []string{`## Siblings has no rows. A table with nothing to list has one "none: <reason>" row` + siblingsColumns}},
		{"table_outside_sections_ignored", strings.Replace(goodReport, "# Report\n", "# Report\n\n## Notes\n| a | b |\n|--|--|\n| TODO | x |\n", 1), nil},
		{"one_none_row_passes", oneNone, nil},
		{"quoted_output_is_evidence", strings.Replace(goodReport, redLine, redLine+": `child test did not run exactly one passing test`", 1), nil},
		{"green_inside_a_name", strings.Replace(goodReport, redLine, "test green_path_refused ... FAILED", 1), nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, gate.Report(tc.text, reportHead).Failures)
		})
	}
}

func TestReport_AHunkWithNoFailedTestPassesWithAReason(t *testing.T) {
	t.Parallel()

	assert.Contains(t, gate.ReportFormat(), "has `none: <reason>` as its `Red test line`")

	report := func(cell string) string { return strings.Replace(goodReport, redLine, cell, 1) }

	assert.Empty(t, gate.Report(report("none: a text only"), reportHead).Failures)
	assert.Len(t, gate.Report(report("not run"), reportHead).Failures, 1)
}

func TestReport_CarriageReturnsStayInTheText(t *testing.T) {
	t.Parallel()

	got := gate.Report(strings.ReplaceAll(goodReport, "\n", "\r\n"), reportHead)

	assert.Equal(t, []string{
		"no ## Claims section" + claimsColumns,
		"no ## Hunks section" + hunksColumns,
		"no ## Inputs section" + inputsColumns,
		"no ## Siblings section" + siblingsColumns,
		`no line says "no background commands left" and nothing else. Stop every background command you started, by task id, then say so on a line of its own`,
	}, got.Failures)
}

func TestReport_SummaryCutsAHeadByCharacters(t *testing.T) {
	t.Parallel()

	assert.Contains(t, gate.Report(goodReport, reportHead).Summary("héad"), "OK at héad (")
}

func TestReport_TheTermEndToEndWithNoRealServerLineIsRefused(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"spaces":                    goodReport + "The fix is proven end to end.\n",
		"hyphens":                   goodReport + "The fix is proven End-To-End.\n",
		"two spaces":                goodReport + "The fix is proven end  to  end.\n",
		"a line wrap":               goodReport + "The fix is proven end to\nend.\n",
		"a real server only":        goodReport + "End to end: a real server answered.\n",
		"a real model only":         goodReport + "End to end: a real model answered.\n",
		"a negated real server":     goodReport + "End to end: no real server was used.\nThe real model read the diff.\n",
		"a fake server, not a real": goodReport + "End to end: the fake server, not a real server.\nThe real model read the diff.\n",
		"a negated real model":      goodReport + "End to end: a real server answered.\nWe did not use a real model.\n",
		"a contraction":             goodReport + "End to end: a real server answered.\nThe run didn't reach a real model.\n",
	} {
		failures := gate.Report(text, reportHead).Failures

		assert.Len(t, failures, 1, name)
		assert.Contains(t, failures[0], `"end to end"`, name)
	}

	control := goodReport + "End to end: a real server answered.\nThe real model read the diff.\n"

	assert.Empty(t, gate.Report(control, reportHead).Failures, "both lines let the term stand")
	assert.Empty(t, gate.Report(goodReport+"End to end with a real server and a real model.\n", reportHead).Failures, "one line may hold both")
	assert.Empty(t, gate.Report(goodReport+"Proven end  to\nend.\nA real server answered, not a fake one.\nThe real model read the diff.\n", reportHead).Failures, "a wrapped term with the two lines stands, and a negation after the words does not refuse the line")
}

// The check reads a negation only before the words and in the same sentence, and the docs say so. Four forms pass by choice, and two kinds of known false refusal stay as they behave.
func TestReport_OnlyANegationBeforeTheWordsInTheSameSentenceCounts(t *testing.T) {
	t.Parallel()

	const modelLine = "The real model read the diff.\n"

	const serverLine = "A real server answered.\n"

	for name, text := range map[string]string{
		"a negation after the real server":               goodReport + "End to end.\nThe real server was not reachable.\n" + modelLine,
		"a negation after the real model":                goodReport + "End to end.\n" + serverLine + "A real model: never used.\n",
		"a negation in an earlier sentence, server line": goodReport + "End to end.\nNo mocks. A real server answered.\n" + modelLine,
		"a negation in an earlier sentence, model line":  goodReport + "End to end.\n" + serverLine + "No mocks. A real model answered.\n",
	} {
		assert.Empty(t, gate.Report(text, reportHead).Failures, name+" passes by choice: the rule reads only the words before, in the same sentence")
	}

	for name, text := range map[string]string{
		"no-op, the hyphen ends the word":       goodReport + "End to end.\nThe no-op run used a real server.\n" + modelLine,
		"a negation earlier in the same clause": goodReport + "End to end.\nWith no mocks, a real server answered.\n" + modelLine,
		"a negation earlier on the model line":  goodReport + "End to end.\n" + serverLine + "With no mocks, a real model answered.\n",
	} {
		failures := gate.Report(text, reportHead).Failures

		assert.Len(t, failures, 1, name+" is refused today, a known false refusal")
		assert.Contains(t, failures[0], `"end to end"`, name)
	}
}

// The short form e2e is not the term: the check reads only the words end to end, and the docs say so.
func TestReport_TheShortFormE2EIsNotReadAsTheTerm(t *testing.T) {
	t.Parallel()

	assert.Empty(t, gate.Report(goodReport+"The fix is proven by the e2e tests.\n", reportHead).Failures)
}

func TestReport_ADifferentTermIsNotRefused(t *testing.T) {
	t.Parallel()

	text := goodReport + "The run used a real host against a fake server named fakeforge.\nThe fix is proven by an integration test.\nA trend line shows the extender.\n"

	assert.Empty(t, gate.Report(text, reportHead).Failures)
}

const probesLine = "- three probes: go test ./x/ -run TestProbes: ok  0.4s\n"

func TestReport_ABeforeReviewSectionThatIsMissingOrEmptyIsRefusedWhenTheFlagIsSet(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		text string
		want []string
	}{
		{"absent", goodReport, []string{"no ## Before review section"}},
		{"empty", goodReport + "\n## Before review\n", []string{"## Before review is empty. Quote the last line of each check there"}},
		{"blank_lines_only", goodReport + "\n## Before review\n\n  \t\n\n", []string{"## Before review is empty. Quote the last line of each check there"}},
		{"ended_by_the_next_heading", goodReport + "\n## Before review\n\n## Notes\n" + probesLine, []string{"## Before review is empty. Quote the last line of each check there"}},
		{"filled", goodReport + "\n## Before review\n\n" + probesLine, nil},
		{"filled_before_another_section", goodReport + "\n## Before review\n" + probesLine + "\n## Notes\n", nil},
		// The heading is a whole line `## Before review`, spelled as the four table sections are: another case or depth is not the section.
		{"lowercase_heading", goodReport + "\n## before review\n" + probesLine, []string{"no ## Before review section"}},
		{"three_hash_heading", goodReport + "\n### Before review\n" + probesLine, []string{"no ## Before review section"}},
		{"table_only", goodReport + "\n## Before review\n| Check | Result |\n|---|---|\n| probes | ok |\n", nil},
		{"before_the_tables", "# Report\n\n## Before review\n" + probesLine + "\n" + strings.TrimPrefix(goodReport, "# Report\n\n"), nil},
		{"repeated_empty_then_filled", goodReport + "\n## Before review\n\n## Notes\n\n## Before review\n" + probesLine, nil},
		{"repeated_filled_then_empty", goodReport + "\n## Before review\n" + probesLine + "\n## Notes\n\n## Before review\n\n", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, gate.ReportBeforeReview(tc.text, reportHead).Failures)
		})
	}
}

func TestReport_TheBeforeReviewFlagKeepsEveryOtherFailureAndTheSummary(t *testing.T) {
	t.Parallel()

	filled := goodReport + "\n## Before review\n" + probesLine
	got := gate.ReportBeforeReview(filled, reportHead)

	assert.Equal(t, gate.Report(goodReport, reportHead).Summary(reportHead), got.Summary(reportHead), "the summary counts the four tables only")

	noHunks := strings.Replace(goodReport, "## Hunks", "## Notes", 1)

	assert.Equal(t, []string{"no ## Hunks section" + hunksColumns}, gate.ReportBeforeReview(noHunks+"\n## Before review\n"+probesLine, reportHead).Failures, "a missing table is reported with the section filled")
	assert.Equal(t, []string{"no ## Hunks section" + hunksColumns, "no ## Before review section"}, gate.ReportBeforeReview(noHunks, reportHead).Failures, "both failures are reported, the tables first")
}

func TestReport_WithoutTheFlagAMissingBeforeReviewSectionPasses(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"absent": goodReport,
		"empty":  goodReport + "\n## Before review\n",
		"blank":  goodReport + "\n## Before review\n\n   \n",
		"filled": goodReport + "\n## Before review\n" + probesLine,
	} {
		assert.Empty(t, gate.Report(text, reportHead).Failures, name)
	}
}

// template returns the fenced report of the format text, with the row under the ruler of each table that fill gives for the header.
func template(t *testing.T, fill func(header string) string) string {
	t.Helper()

	parts := strings.Split(gate.ReportFormat(), "```")
	require.Len(t, parts, 3, "the format holds one fenced report")

	lines := strings.Split(parts[1], "\n")

	var out []string

	for i, line := range lines {
		out = append(out, line)

		if strings.HasPrefix(line, "|---") {
			out = append(out, fill(lines[i-1]))
		}
	}

	return strings.Join(out, "\n")
}

func TestReportFormat_TheReportOfTheFormatPassesTheCheckWithOneNoneRowInEachTable(t *testing.T) {
	t.Parallel()

	noneRow := func(header string) string {
		return "| none: nothing to list |" + strings.Repeat(" - |", strings.Count(header, "|")-2)
	}

	assert.Empty(t, gate.ReportBeforeReview(template(t, noneRow), reportHead).Failures, "an agent that copies the format and fills it passes")
	assert.Len(t, gate.ReportBeforeReview(template(t, func(string) string { return "" }), reportHead).Failures, 4, "a table with no row fails in each section")

	short := func(header string) string { return "| x |" + strings.Repeat(" - |", strings.Count(header, "|")-3) }

	assert.Len(t, gate.ReportBeforeReview(template(t, short), reportHead).Failures, 4, "a row with one cell less than the header fails in each table")
}
