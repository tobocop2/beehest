package gate

import (
	"path/filepath"
	"slices"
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
			read.output = markerOutput(lines[start:i], read.cut)
			found[name] = append(found[name], read)
			start = i + 1
		}
	}

	return found
}

// markerOutput returns the output of a marker from the lines of its block, without the empty line that the job writes before it. The job cut a long output
// at a count of bytes, so the first word of a cut one goes, unless the read of the log took it already and said that.
func markerOutput(lines []string, cut bool) string {
	if len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}

	output := strings.Join(lines, "\n")
	if cut {
		rest, noted := strings.CutPrefix(output, cutNote)
		if !noted {
			rest = model.AfterToken(output)
		}

		output = rest
	}

	return strings.Trim(output, "\n")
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

	return "{ " + held + "{ " + run + "; } > " + file + " 2>&1; " + code + "=$?; " + catTool(program) + " " + file + "; " + output + "=$(" + tool + " -c " + strconv.Itoa(limit) + " " + file + "); " +
		cutProbe(cut, tool, file, limit) + counted + `; [ "$` + code + `" = 0 ] || stepfail=1; }`
}

// countWords are the words of the test counts of step n: the one before the step reads whether a file already matches the glob, and the one after it counts the
// reports that the step wrote. There is no count where this cannot be sure of the number that countTests gives for the same files.
func countWords(glob string, n int) (before, after string) {
	if glob == "" || filepath.IsAbs(glob) || strings.Contains(glob, `\`) || strings.HasPrefix(glob, "[") || strings.Contains(glob, "/[") {
		return "", ""
	}

	number := strconv.Itoa(n + 1)
	held, counts := "bhheld"+number, "bhtests"+number
	files := "./" + globWord(glob)
	read := "cat " + files + " 2>/dev/null"
	sure := []string{`[ "$((` + held + `))" -eq 0 ]`}

	if hidden := hiddenWords(glob); hidden != "" {
		sure = append(sure, `[ -z "$(for f in `+hidden+`; do [ ! -f "$f" ] || echo x; done)" ]`)
	}

	sure = append(sure, read+" | iconv -f UTF-8 -t UTF-8 >/dev/null 2>&1", `[ "$(`+read+` | tr -d '\000' | wc -c)" -eq "$(`+read+` | wc -c)" ]`)

	before = held + "=$(ls -d " + files + " 2>/dev/null | wc -l); "
	after = "; " + counts + "=; if " + strings.Join(sure, " && ") + "; then " + counts + `=$(LC_ALL=C awk "$` + countProgramVar + `" ` + files + " 2>/dev/null) || " + counts + "=; fi"

	return before, after
}

// hiddenWords are the glob words of the files with a leading dot that the glob of this machine matches and the glob of a shell does not.
func hiddenWords(glob string) string {
	parts := strings.Split(glob, "/")
	words := make([]string, 0, len(parts))

	for i, part := range parts {
		if strings.HasPrefix(part, "*") || strings.HasPrefix(part, "?") {
			hidden := slices.Clone(parts)
			hidden[i] = "." + strings.TrimPrefix(part, "?")
			words = append(words, "./"+globWord(strings.Join(hidden, "/")))
		}
	}

	return strings.Join(words, " ")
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

	if hasReport(project) {
		words = append(words, countProgramVar+"="+model.ShellQuote(countProgram()))
	}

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
