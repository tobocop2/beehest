package gate

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tobocop2/beehest/internal/model"
)

type section string

const (
	sectionClaims   section = "Claims"
	sectionHunks    section = "Hunks"
	sectionInputs   section = "Inputs"
	sectionSiblings section = "Siblings"

	// sectionBeforeReview is a section of text, not a table. A report must hold it only when the caller asks for it.
	sectionBeforeReview section = "Before review"

	newline       = "\n"
	blanks        = " \t"
	minHeadLength = 7
	headShown     = 12
	headerRows    = 2
	pipeMark      = "\x01"
	headingPrefix = "## "
	verifiedCell  = 3
	redTestCell   = 2
	updatedCell   = 2
	cellSeparator = " | "
	backgroundSay = "no background commands left"

	// The words that the check reads. ReportFormat takes them from here too, so the text and the check cannot differ.
	todoMark       = "TODO"
	tbdMark        = "TBD"
	openMark       = "??"
	uncoveredWord  = "uncovered"
	notRunWord     = "not run"
	greenWord      = "green"
	updatedYes     = "yes"
	reasonedNo     = "no:"
	reasonedNone   = "none:"
	reasonTemplate = " <reason>"
)

var (
	placeholder    = regexp.MustCompile(`(^|[^A-Za-z])(` + todoMark + `|` + tbdMark + `)([^A-Za-z]|$)|` + regexp.QuoteMeta(openMark))
	noBackground   = regexp.MustCompile(`^[ \t]*no background commands left\.?[ \t]*$`)
	listBullet     = regexp.MustCompile(`^[ \t]*-[ \t]+`)
	noneRow        = regexp.MustCompile(`^` + reasonedNone + ` *[^ ]`)
	noRedTest      = regexp.MustCompile(`(` + uncoveredWord + `|` + notRunWord + `|(^|[^a-z_])` + greenWord + `([^a-z_]|$))`)
	siblingUpdated = regexp.MustCompile(`^(` + updatedYes + `|` + reasonedNo + ` *[^ ])`)
	tableLine      = regexp.MustCompile(`^[ \t]*\|`)
	trailingPipe   = regexp.MustCompile(`\|[ \t]*$`)
	backtickSpan   = regexp.MustCompile("`[^`]*`")
	quotedSpan     = regexp.MustCompile(`"[^"]*"`)
	endToEndTerm   = regexp.MustCompile(`(?i)\bend[\s-]+to[\s-]+end\b`)
	realServer     = regexp.MustCompile(`(?i)\breal server\b`)
	realModel      = regexp.MustCompile(`(?i)\breal model\b`)
	negatedReal    = regexp.MustCompile(`(?i)(\b(no|not|never|without|neither|nor)\b|n't)[^.;]*\breal (server|model)\b`)
)

func reportSections() []section {
	return []section{sectionClaims, sectionHunks, sectionInputs, sectionSiblings}
}

// columnNames returns the names of the columns of a report section in their order, none for a name that is not a table.
func columnNames(name section) []string {
	switch name {
	case sectionClaims:
		return []string{"Claim", "Where", "Evidence", "Verified at"}
	case sectionHunks:
		return []string{"Hunk", "Arm", "Red test line"}
	case sectionInputs:
		return []string{"Input class", "Base", "Head", "Test"}
	case sectionSiblings:
		return []string{"Site", "Same behavior", "Updated"}
	case sectionBeforeReview:
		return nil
	}

	return nil
}

// columnsOf returns the column count of a report section, zero for a name that is not a table.
func columnsOf(name section) int { return len(columnNames(name)) }

// tableRow writes cells as one row of a Markdown table.
func tableRow(cells []string) string {
	return "| " + strings.Join(cells, cellSeparator) + " |"
}

// ReportFormat is the text that tells an agent the format that ReportBeforeReview checks. Each prompt that asks for a lane report holds this text.
func ReportFormat() string {
	lines := []string{"**The check before the gate reads the report by this format.** Keep each heading, each column and their order:", "", "```"}

	for _, name := range reportSections() {
		columns := columnNames(name)
		lines = append(lines, headingPrefix+string(name), tableRow(columns), "|"+strings.Repeat("---|", len(columns)), "")
	}

	lines = append(lines, headingPrefix+string(sectionBeforeReview), "- <one line for each check>", "", backgroundSay, "```", "")

	return strings.Join(append(lines, formatRules()...), newline)
}

// formatRules are the rules of the format for the cells and the lines of a report, one line each.
func formatRules() []string {
	return []string{
		"- Each row has every column of its table. No cell is empty, and no cell holds `" + todoMark + "`, `" + tbdMark + "` or `" + openMark + "`.",
		"- A table with nothing to list has one row, and its first cell is `" + reasonedNone + reasonTemplate + "`. For example: `" + tableRow([]string{reasonedNone + reasonTemplate, "-", "-"}) + "`.",
		fmt.Sprintf("- `Verified at` holds your final head commit and no other word, with at least %d characters.", minHeadLength),
		"- `Red test line` holds the line that a failed test printed. The words `" + uncoveredWord + "`, `" + notRunWord + "` and `" + greenWord + "` are refused there, except inside backticks or quotes.",
		"- A hunk that no test can fail for, such as a text, has `" + reasonedNone + reasonTemplate + "` as its `Red test line`.",
		"- `Updated` holds `" + updatedYes + "` or `" + reasonedNo + reasonTemplate + "`.",
		"- Write a pipe inside a cell as `\\|`, inside backticks too.",
		"- The sentence `" + backgroundSay + "` stands on a line of its own.",
		"- Use the term `end to end` only with a line that names the real server and a line that names the real model.",
	}
}

// withColumns ends a finding about a table with the columns that the check wants. A finding about the text section stays as it is.
func withColumns(name section, finding string) string {
	if columnsOf(name) == 0 {
		return finding
	}

	return finding + ". The columns of ## " + string(name) + " are: " + tableRow(columnNames(name))
}

// ReportResult holds the failures of a lane report, one line each, and the row count of each section.
type ReportResult struct {
	Failures []string
	rows     map[section]int
}

// OK reports whether the report has no failure.
func (r ReportResult) OK() bool {
	return len(r.Failures) == 0
}

// Summary is the line printed for a report that passes.
func (r ReportResult) Summary(head string) string {
	counts := make([]string, 0, len(reportSections()))
	for _, name := range reportSections() {
		counts = append(counts, fmt.Sprintf("%s %d", strings.ToLower(string(name)), r.rows[name]))
	}

	return fmt.Sprintf("check-report: OK at %s (%s)", model.FirstRunes(head, headShown), strings.Join(counts, ", "))
}

// splitRow splits a Markdown table row into trimmed cells; a pipe written as `\|` stays in its cell.
func splitRow(line string) []string {
	row := strings.ReplaceAll(line, `\|`, pipeMark)
	row = trailingPipe.ReplaceAllString(tableLine.ReplaceAllString(row, ""), "")

	if row == "" {
		return nil
	}

	cells := strings.Split(row, "|")
	for i, cell := range cells {
		cells[i] = strings.ReplaceAll(strings.Trim(cell, blanks), pipeMark, "|")
	}

	return cells
}

func isNoBackgroundLine(line string) bool {
	plain := strings.NewReplacer("`", "", "*", "").Replace(strings.ToLower(line))

	return noBackground.MatchString(listBullet.ReplaceAllString(plain, ""))
}

// cellFailures returns the failures of one row that has the right number of columns.
func cellFailures(name section, cells []string, head, where string) []string {
	var failures []string

	for number, cell := range cells {
		switch {
		case cell == "":
			failures = append(failures, fmt.Sprintf("%s: empty cell in column %d", where, number+1))
		case placeholder.MatchString(cell):
			failures = append(failures, fmt.Sprintf("%s: placeholder in column %d: %s", where, number+1, cell))
		}
	}

	return append(failures, sectionFailures(name, cells, head, where)...)
}

// sectionFailures returns the failures that only one section can have.
func sectionFailures(name section, cells []string, head, where string) []string {
	switch name {
	case sectionClaims:
		return staleClaim(cells, head, where)
	case sectionHunks:
		red := strings.ToLower(quotedSpan.ReplaceAllString(backtickSpan.ReplaceAllString(cells[redTestCell], ""), ""))
		if noRedTest.MatchString(red) {
			return []string{fmt.Sprintf("%s: %s has no red test (%s)", where, cells[0], cells[redTestCell])}
		}
	case sectionSiblings:
		if cells[updatedCell] != "" && !siblingUpdated.MatchString(cells[updatedCell]) {
			return []string{fmt.Sprintf(`%s: Updated must be "%s" or "%s", got "%s"`, where, updatedYes, reasonedNo+reasonTemplate, cells[updatedCell])}
		}
	case sectionInputs, sectionBeforeReview:
	}

	return nil
}

func staleClaim(cells []string, head, where string) []string {
	if cells[verifiedCell] == "" {
		return nil
	}

	verified := strings.ReplaceAll(cells[verifiedCell], "`", "")
	if utf8.RuneCountInString(verified) >= minHeadLength && (strings.HasPrefix(head, verified) || strings.HasPrefix(verified, head)) {
		return nil
	}

	return []string{fmt.Sprintf(`%s: verified at %s, not at the head %s ("%s")`, where, cells[verifiedCell], model.FirstRunes(head, headShown), cells[0])}
}

// Report checks a lane report against the head commit. Every failure is one line.
func Report(text, head string) ReportResult {
	return check(text, head, reportSections())
}

// ReportBeforeReview checks a lane report as Report does, and also requires a `## Before review` section that holds at least one line of text.
func ReportBeforeReview(text, head string) ReportResult {
	return check(text, head, append(reportSections(), sectionBeforeReview))
}

func check(text, head string, required []section) ReportResult {
	result := ReportResult{rows: map[section]int{}}
	walk := reportWalk{seen: map[section]bool{}, nones: map[section]int{}, tableRows: map[section]int{}}
	backgroundOK := false

	for _, line := range strings.Split(text, newline) {
		backgroundOK = backgroundOK || isNoBackgroundLine(line)
		result.Failures = append(result.Failures, walk.read(&result, line, head)...)
	}

	result.Failures = append(result.Failures, endFailures(required, walk.seen, result.rows, walk.nones, walk.beforeText)...)
	result.Failures = append(result.Failures, endToEndFailures(text)...)
	if !backgroundOK {
		result.Failures = append(result.Failures, `no line says "`+backgroundSay+`" and nothing else. Stop every background command you started, by task id, then say so on a line of its own`)
	}

	return result
}

// reportWalk follows the walk over the lines of a report: the section it is in and what each section held.
type reportWalk struct {
	current          section
	seen             map[section]bool
	nones, tableRows map[section]int
	beforeText       bool
}

func (w *reportWalk) read(result *ReportResult, line, head string) []string {
	switch {
	case strings.HasPrefix(line, headingPrefix):
		w.enter(line)
	case w.current == sectionBeforeReview:
		w.beforeText = w.beforeText || strings.TrimSpace(line) != ""
	case w.current != "" && tableLine.MatchString(line):
		return w.readRow(result, line, head)
	}

	return nil
}

// enter starts the section that a heading line names.
func (w *reportWalk) enter(line string) {
	w.current = headingSection(line)
	w.seen[w.current] = w.seen[w.current] || w.current != ""
	w.tableRows[w.current] = 0
}

// readRow counts a table line of the current section and judges it when it is a row and not the header.
func (w *reportWalk) readRow(result *ReportResult, line, head string) []string {
	w.tableRows[w.current]++
	if w.tableRows[w.current] <= headerRows {
		return nil
	}

	result.rows[w.current]++

	failures := rowFailures(w.current, line, head, result.rows[w.current], w.nones)
	for i, failure := range failures {
		failures[i] = withColumns(w.current, failure)
	}

	return failures
}

func headingSection(line string) section {
	name := section(strings.Trim(line[len(headingPrefix):], blanks))
	if columnsOf(name) > 0 || name == sectionBeforeReview {
		return name
	}

	return ""
}

func rowFailures(name section, line, head string, number int, nones map[section]int) []string {
	cells := splitRow(line)
	where := fmt.Sprintf("%s row %d", name, number)

	switch {
	case len(cells) > 0 && noneRow.MatchString(cells[0]):
		nones[name]++

		return nil
	case len(cells) != columnsOf(name):
		return []string{fmt.Sprintf("%s: %d columns, expected %d", where, len(cells), columnsOf(name))}
	}

	return cellFailures(name, cells, head, where)
}

// endToEndFailures returns the failure of a report that uses the term "end to end" with no line that names the real server and no line that names the real model.
// The term may be split by spaces, hyphens or a line break. A line names the real server or the real model when it holds the words and no negation before them:
// "no real server was used" does not name one. The term means a run with a real server, a real model and a real tool call.
// A report that has only a fake server names the fake and does not use the term. The short form "e2e" is not read.
func endToEndFailures(text string) []string {
	if !endToEndTerm.MatchString(text) {
		return nil
	}

	named := func(words *regexp.Regexp) bool {
		for _, line := range strings.Split(text, newline) {
			if words.MatchString(line) && !negatedReal.MatchString(line) {
				return true
			}
		}

		return false
	}

	if named(realServer) && named(realModel) {
		return nil
	}

	return []string{`the report says "end to end" but has no line that names the real server and no line that names the real model, or the line has a negation. Add the lines that say what ran, or name what was fake and drop the term`}
}

func endFailures(required []section, seen map[section]bool, rows, nones map[section]int, beforeText bool) []string {
	var failures []string

	for _, name := range required {
		switch {
		case !seen[name]:
			failures = append(failures, withColumns(name, fmt.Sprintf("no ## %s section", name)))
		case name == sectionBeforeReview && beforeText:
			continue
		case name == sectionBeforeReview:
			failures = append(failures, fmt.Sprintf("## %s is empty. Quote the last line of each check there", name))
		case rows[name] == 0:
			failures = append(failures, withColumns(name, fmt.Sprintf(`## %s has no rows. A table with nothing to list has one "none: <reason>" row`, name)))
		case nones[name] > 0 && rows[name] > 1:
			failures = append(failures, withColumns(name, fmt.Sprintf(`## %s mixes a "none:" row with other rows`, name)))
		}
	}

	return failures
}
