package gate

import (
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	// outputsMarker is the line that starts the closing block of a job: the last bytes of the output of each step, and after each one the marker line of the step.
	outputsMarker = "beehest-gate-outputs"

	// stepHeadGate and stepSecrets are the names of the two marker lines that the job of a candidate head writes for itself.
	stepHeadGate = model.StepHeadGate
	stepSecrets  = model.StepSecrets
)

// Checks is what the engine reads from the log of a candidate job that passed: the exit code of the secret scan.
type Checks struct {
	// Secrets is the exit code of the secret scan, or nil when the log has no single marker line for it.
	Secrets *int `json:"secrets_rc,omitempty"`
}

// marker is one marker line of a job log: the code that it gives, and the output of the step, which the job wrote just above the line.
type marker struct {
	code, output string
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

		if name, code, ok := markerLine(line); ok {
			found[name] = append(found[name], marker{code: code, output: strings.Trim(strings.Join(lines[start:i], "\n"), "\n")})
			start = i + 1
		}
	}

	return found
}

// markerLine reads the step name and the code of a marker line. False means that the line is not a marker line.
func markerLine(line string) (name, code string, ok bool) {
	rest, isMarker := strings.CutPrefix(line, stepMarker+" ")
	name, code, cut := strings.Cut(rest, " rc=")

	return name, strings.TrimSpace(code), isMarker && cut
}

// singleCode reads the exit code of a step that has exactly one marker line, and is nil otherwise. A code that does not read is 1.
func singleCode(markers []marker) *int {
	if len(markers) != 1 {
		return nil
	}

	code := atoiOr(markers[0].code, 1)

	return &code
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
	code, output := resultVarNames(n)
	limit := strconv.Itoa(OutputLimit(len(Specs(project))))

	return "{ { " + run + "; } > " + file + " 2>&1; " + code + "=$?; " + catTool(program) + " " + file + "; " + output + "=$(" + tailTool(program) + " -c " + limit + " " + file + `); [ "$` + code + `" = 0 ] || stepfail=1; }`
}

// resultVarNames are the names of the two job-shell variables that hold the result of step n: its exit code and the last bytes of its output.
func resultVarNames(n int) (code, output string) {
	number := strconv.Itoa(n + 1)

	return "bhrc" + number, "bhout" + number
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
		code, output := resultVarNames(n)

		words = append(words, "echo", `printf '%s\n' "$`+output+`"`, `echo "`+stepMarker+" "+spec.Name+" rc=$"+code+`"`)
	}

	return strings.Join(append(words, extra...), "; ")
}

// endWord is the last word of a job with no candidate: the compare of the gate program, the closing block, and the exit code of the job.
func endWord(project model.Project, check string) string {
	return "{ " + checkWord(check) + "; " + closingWord(project) + `; [ -z "$stepfail" ] && [ "$chk" -eq 0 ]; }`
}

// candidateEnd is the last word of the job of a candidate head. After the steps it runs the secret scan on the commits that the head adds to the base, then the
// compare of the gate program, then the closing block with the marker lines of the head gate and the scan. The job exits with the exit code of the steps.
// The scan result is read by the engine and fails no gate.
func candidateEnd(project model.Project, baseSHA, check string) string {
	mergeBase := gitWord(len(project.GateProgram) > 0, "merge-base HEAD "+model.ShellQuote(baseSHA))
	scan := `mb=$(` + mergeBase + ` 2>/dev/null); ( [ -n "$mb" ] && ` + limited(project, `gitleaks git --no-banner --log-opts="$mb..HEAD" .`) + ` ); secretrc=$?; echo`
	closing := closingWord(project, `echo "`+stepMarker+" "+stepHeadGate+` rc=$headrc"`, `echo "`+stepMarker+" "+stepSecrets+` rc=$secretrc"`)

	return `{ headrc=0; [ -z "$stepfail" ] || headrc=1; echo; ` + scan + "; " + checkWord(check) + "; " + closing + `; [ "$headrc" -eq 0 ] && [ "$chk" -eq 0 ]; }`
}
