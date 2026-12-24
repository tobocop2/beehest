package gate

import (
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	// outputsMarker is the line that starts the closing block of a job: the last bytes of the output of each step, and after each one the marker line of the step.
	outputsMarker = "beehest-gate-outputs"

	// stepHeadGate is the name of the marker line that the job of a candidate head writes for itself.
	stepHeadGate = model.StepHeadGate

	// cutWord ends the marker line of a step whose output is longer than OutputLimit.
	cutWord = " cut"
)

// marker is one marker line of a job log: the code that it gives, and the output of the step, which the job wrote just above the line.
// cut is true when the job says that the start of the output did not fit.
type marker struct {
	code, output string
	cut          bool
	tests        *TestCount
}

// readMarkers lists the marker lines of the log for each step name, in log order. The output of a marker is the text between the line of the closing block
// or the marker before it, and the marker. A log that has no line of the closing block (it was cut) starts the output of the first marker at its start.
func readMarkers(log string) map[string][]marker {
	found := map[string][]marker{}
	lines := strings.Split(log, "\n")
	start := 0

	for i, line := range lines {
		if line == outputsMarker {
			start = i + 1

			continue
		}

		if name, read, ok := markerLine(line); ok {
			read.output = strings.Trim(strings.Join(lines[start:i], "\n"), "\n")
			found[name] = append(found[name], read)
			start = i + 1
		}
	}

	return found
}

// markerLine reads the step name, the code and the test counts of a marker line, and whether the line ends with cutWord. A false ok means that the line is
// not a marker line.
func markerLine(line string) (name string, read marker, ok bool) {
	rest, isMarker := strings.CutPrefix(line, stepMarker+" ")
	name, code, hasCode := strings.Cut(rest, " rc=")
	code, read.cut = strings.CutSuffix(strings.TrimSpace(code), cutWord)
	read.code, read.tests = countsOf(code)

	return name, read, isMarker && hasCode
}

// countsOf splits the test counts from the code of a marker line. Text that holds no whole pair of counts stays in the code, which then reads as a failure.
func countsOf(text string) (code string, tests *TestCount) {
	code, counts, found := strings.Cut(text, testsWord)
	total, skipped, _ := strings.Cut(counts, skippedWord)
	all, allErr := strconv.Atoi(total)
	left, leftErr := strconv.Atoi(skipped)

	if !found || allErr != nil || leftErr != nil {
		return text, nil
	}

	return code, testCount(all, left)
}

// baseWord is the word that gives each step of a candidate head the base: the commit that the engine read and the name of the base branch.
func baseWord(base, baseSHA string) string {
	return "export BEEHEST_BASE_SHA=" + model.ShellQuote(baseSHA) + " BEEHEST_BASE=" + model.ShellQuote(base)
}

// catTool and tailTool are the programs that write the output of a step. A job with a gate program calls the paths that the job resolved before any head command
// (see programFirst), so head code cannot put another program first on the PATH.
func catTool(program bool) string {
	if program {
		return `"$gpcat"`
	}

	return "cat"
}

func tailTool(program bool) string {
	if program {
		return `"$gptail"`
	}

	return "tail"
}

// stepWord is the word that runs one step. The output goes to a file, and the job writes the file to the log when the step ends, so a background child that keeps the
// output open never holds the job. Before the next step starts, the job shell keeps the exit code and the last bytes of the output in its own variables
// (see resultVarNames), which no step can set, and the closing block writes them.
// A failed step sets stepfail and never stops a later step.
// A step with a report is checked before and after its command (see reportChecks), and the check is part of its code.
func stepWord(project model.Project, pins []Pin, n int, spec model.GateSpec) string {
	program := len(project.GateProgram) > 0
	before, after := reportChecks(spec.Report, program)
	command := limited(project, stepLimited(spec, "sh -c "+model.ShellQuote(probed(pins, spec.Command))))
	run := strings.Join(append(append(before, command), after...), " && ")
	file := "../step." + strconv.Itoa(n+1) + ".out"
	held, counted := countWords(spec.Report, n)
	code, output, cut := resultVarNames(n)
	limit := hostLimit(project)
	tool := tailTool(program)

	return held + "{ { " + run + "; } > " + file + " 2>&1; " + code + "=$?; " + catTool(program) + " " + file + "; " + output + "=$(" + tool + " -c " + strconv.Itoa(limit) + " " + file + "); " +
		cutProbe(cut, tool, file, limit) + counted + `; [ "$` + code + `" = 0 ] || stepfail=1; }`
}

// countWords are the words that count the test cases of the reports of step n: the one before the step reads whether the files of the glob already hold a case,
// and the one after it keeps the counts for the marker line. A step with no report has neither. Files that held a case before the step, which an earlier step
// wrote, give no count, as the count would hold the tests of that step too.
func countWords(glob string, n int) (before, after string) {
	if glob == "" {
		return "", ""
	}

	number := strconv.Itoa(n + 1)
	held, total, skipped, counts := "bhheld"+number, "bhall"+number, "bhskip"+number, "bhtests"+number
	read := "cat " + globWord(glob) + " 2>/dev/null"
	count := func(element string) string {
		return "$(" + read + " | grep -oE '<" + element + "([[:space:]/>]|$)' | wc -l)"
	}

	before = held + "=" + "$(" + read + " | grep -c '<testcase'); "
	after = "; " + counts + `=; [ "$` + held + `" != 0 ] || { ` + total + "=" + count("testcase") + "; " + skipped + "=" + count("skipped") + "; " +
		`[ "$((` + total + `))" -eq 0 ] || ` + counts + `="` + testsWord + "$((" + total + "))" + skippedWord + "$((" + skipped + `))"; }`

	return before, after
}

// cutProbe is the word that sets the variable cut to cutWord when the file is longer than limit bytes. It reads the file from the byte after the limit and keeps one byte of it.
// The dot keeps a line end from the shell, which strips each one at the end of a command substitution.
func cutProbe(cut, tool, file string, limit int) string {
	return cut + `=; [ "$(` + tool + " -c +" + strconv.Itoa(limit+1) + " " + file + " | " + tool + ` -c 1; echo .)" = . ] || ` + cut + `="` + cutWord + `"`
}

// resultVarNames are the names of the three job-shell variables that hold the result of step n: its exit code, the last bytes of its output, and cutWord when the output is longer.
func resultVarNames(n int) (code, output, cut string) {
	number := strconv.Itoa(n + 1)

	return "bhrc" + number, "bhout" + number, "bhcut" + number
}

// stepWords are the words that run each step of the gate, in order.
func stepWords(project model.Project, pins []Pin) []string {
	specs := Specs(project)
	words := make([]string, 0, len(specs))

	for n, spec := range specs {
		words = append(words, stepWord(project, pins, n, spec))
	}

	return words
}

// checkWord is the word that runs the final compare of the gate program, whatever the steps gave, so a head that changed the gate program and also failed a step
// still gets the reason of the change in its log. It keeps the exit code in chk. A job with no compare gives 0.
func checkWord(check string) string {
	if check == "" {
		return "chk=0"
	}

	return check + "; chk=$?"
}

// closingWord is the word that ends the output of the job: after the outputs marker, the last bytes of the output of each step with its marker line, and then the
// extra marker lines. It reads only the variables of the job shell (see resultVarNames), and it runs last, so every marker line is in the last bytes of the log
// whatever the steps printed.
func closingWord(project model.Project, extra ...string) string {
	words := []string{"echo", "echo " + outputsMarker}

	for n, spec := range Specs(project) {
		code, output, cut := resultVarNames(n)

		counts := ""
		if spec.Report != "" {
			counts = "$bhtests" + strconv.Itoa(n+1)
		}

		words = append(words, "echo", `printf '%s\n' "$`+output+`"`, `echo "`+stepMarker+" "+spec.Name+" rc=$"+code+counts+"$"+cut+`"`)
	}

	return strings.Join(append(words, extra...), "; ")
}

// endWord is the last word of a job with no candidate: the compare of the gate program, the closing block, and the exit code of the job.
func endWord(project model.Project, check string) string {
	return "{ " + checkWord(check) + "; " + closingWord(project) + `; [ -z "$stepfail" ] && [ "$chk" -eq 0 ]; }`
}

// candidateEnd is the last word of the job of a candidate head. After the steps it runs the compare of the gate program, then the closing block with the marker line
// of the head gate. The job exits with the exit code of the steps.
func candidateEnd(project model.Project, check string) string {
	closing := closingWord(project, `echo "`+stepMarker+" "+stepHeadGate+` rc=$headrc"`)

	return `{ headrc=0; [ -z "$stepfail" ] || headrc=1; echo; ` + checkWord(check) + "; " + closing + `; [ "$headrc" -eq 0 ] && [ "$chk" -eq 0 ]; }`
}
