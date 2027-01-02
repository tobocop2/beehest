package gate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// logTailSize is the size of the log tail that a host adapter reads.
const logTailSize = 16384

// stepsRepo makes a repository with a commit on main and one more commit on a branch. It returns the repository, the head, and the tip of main.
func stepsRepo(t *testing.T) (repo, head, tip string) {
	t.Helper()

	repo = t.TempDir()
	git := func(args ...string) string {
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput() //nolint:gosec // test helper
		require.NoError(t, err, string(out))

		return strings.TrimSpace(string(out))
	}

	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o600))
	git("init", "-q", "-b", "main")
	git("add", "a.txt")
	git("commit", "-q", "-m", "base")

	tip = git("rev-parse", "HEAD")

	git("checkout", "-q", "-b", "feature")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o600))
	git("commit", "-q", "-am", "head")

	return repo, git("rev-parse", "HEAD"), tip
}

// stepsJob runs the job text of a gate in a real shell. base and baseSHA are empty for a sync head or a landing gate.
// The job exits with a code that the tests do not read: they read the log.
func stepsJob(t *testing.T, project model.Project, repo, head, base, baseSHA string) string {
	t.Helper()
	exectest.RequireFlock(t)

	root := t.TempDir()
	found, err := exec.LookPath("flock")
	require.NoError(t, err)

	path := filepath.Dir(found) + ":/usr/bin:/bin"

	command := hostCommand(project, nil, jobSource{from: repo, cloneURL: repo}, head, root+"/beehest-gate-demo-"+head, base, baseSHA)
	job := exec.CommandContext(t.Context(), "sh", "-c", command) //nolint:gosec // the job text under test
	job.Env = []string{"PATH=" + path, "HOME=" + t.TempDir()}

	out, err := job.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError

		require.ErrorAs(t, err, &exit, string(out))
	}

	return string(out)
}

// stepList is a gate list project of the given steps.
func stepList(steps ...model.GateSpec) model.Project {
	return model.Project{Name: "demo", GateSteps: steps}
}

// stepOutput is the Output of a step, and stepCode its exit code. A gate before this change has neither field, so this file does not compile there.
func stepOutput(_ *testing.T, step Step) string { return step.Output }

func stepCode(_ *testing.T, step Step) int { return step.RC }

func TestGate_EachNamedStepReturnsItsOwnExitCodeAndOutputs(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	project := stepList(
		model.GateSpec{Name: "alpha", Command: "echo A-OUT"},
		model.GateSpec{Name: "beta", Command: "echo B-OUT; exit 3"},
		model.GateSpec{Name: "gamma", Command: "echo noise; head -c 40000 /dev/zero | tr '\\0' x; echo; echo G-OUT"},
	)

	log := stepsJob(t, project, repo, head, "main", tip)
	steps := stepMarkerResults(log[max(0, len(log)-logTailSize):], project)

	require.Len(t, steps, 3)
	require.Equal(t, []string{"alpha", "beta", "gamma"}, []string{steps[0].Name, steps[1].Name, steps[2].Name})
	require.Equal(t, []Status{StatusPass, StatusFail, StatusPass}, []Status{steps[0].Status, steps[1].Status, steps[2].Status})
	require.Equal(t, []int{0, 3, 0}, []int{stepCode(t, steps[0]), stepCode(t, steps[1]), stepCode(t, steps[2])})
	require.Contains(t, stepOutput(t, steps[0]), "A-OUT")
	require.Contains(t, stepOutput(t, steps[1]), "B-OUT")
	require.Contains(t, stepOutput(t, steps[2]), "G-OUT")
	require.NotContains(t, stepOutput(t, steps[0]), "B-OUT")
	require.NotContains(t, stepOutput(t, steps[1]), "G-OUT")
}

func TestGate_NoStepNameIsReserved(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	names := []string{"tests", "base-suite", "revert-run", "secret-scan"}

	for label, base := range map[string]string{"a candidate head": "main", "a landing gate": ""} {
		ran := t.TempDir()
		specs := make([]model.GateSpec, 0, len(names))

		for _, name := range names {
			specs = append(specs, model.GateSpec{Name: name, Command: "echo own >> " + filepath.Join(ran, name)})
		}

		baseSHA := ""
		if base != "" {
			baseSHA = tip
		}

		log := stepsJob(t, stepList(specs...), repo, head, base, baseSHA)

		for _, name := range names {
			require.Equal(t, 1, strings.Count(log, stepMarker+" "+name+" rc=0"), "the step %s has one marker line in %s", name, label)

			text, err := os.ReadFile(filepath.Join(ran, name)) //nolint:gosec // a file of the test
			require.NoError(t, err, "the step %s ran in %s", name, label)
			require.Equal(t, "own\n", string(text), "the step %s ran once in %s", name, label)
		}
	}
}

func TestGate_EveryStepOfACandidateSeesTheBaseCommitAndNoStepOfAnotherGateDoes(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	project := stepList(
		model.GateSpec{Name: "first", Command: `echo "first sha=[$BEEHEST_BASE_SHA] branch=[$BEEHEST_BASE]"`},
		model.GateSpec{Name: "second", Command: `echo "second sha=[$BEEHEST_BASE_SHA] branch=[$BEEHEST_BASE]"`},
	)

	candidate := stepsJob(t, project, repo, head, "main", tip)

	require.Contains(t, candidate, "first sha=["+tip+"] branch=[main]")
	require.Contains(t, candidate, "second sha=["+tip+"] branch=[main]")

	landing := stepsJob(t, project, repo, head, "", "")

	require.Contains(t, landing, "first sha=[] branch=[]", "a sync head or a landing gate has no base")
	require.Contains(t, landing, "second sha=[] branch=[]")
}

func TestGate_AStepOutputIsItsLastBytesWithinTheBudgetOfTheLogTail(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	steps := make([]model.GateSpec, 0, 8)

	for _, name := range []string{"s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8"} {
		steps = append(steps, model.GateSpec{Name: name, Command: "head -c 40000 /dev/zero | tr '\\0' x; echo; echo END-OF-" + name})
	}

	project := stepList(steps...)
	log := stepsJob(t, project, repo, head, "main", tip)

	require.Greater(t, len(log), logTailSize, "the log is longer than the tail that the host reads")

	got := stepMarkerResults(log[len(log)-logTailSize:], project)
	total := 0

	require.Len(t, got, len(steps))

	for i, step := range got {
		require.Equal(t, StatusPass, step.Status, step.Name)
		require.Equal(t, 0, stepCode(t, step), step.Name)
		require.Contains(t, stepOutput(t, step), "END-OF-"+steps[i].Name, "a step keeps the last bytes of its output")

		total += len(stepOutput(t, step))
	}

	require.Less(t, total, logTailSize, "the outputs of all the steps fit in the tail with the marker lines")
}

func TestGate_NinetySixStepsWithNamesOfTheLongestLengthEachKeepTheirCodeInTheLogTail(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	steps := make([]model.GateSpec, 0, 96)

	for n := range 96 {
		steps = append(steps, model.GateSpec{Name: fmt.Sprintf("%s%02d", strings.Repeat("n", 62), n), Command: "head -c 2000 /dev/zero | tr '\\0' x; echo"})
	}

	project := stepList(steps...)

	for label, base := range map[string]string{"a candidate head": "main", "a landing gate": ""} {
		baseSHA := ""
		if base != "" {
			baseSHA = tip
		}

		log := stepsJob(t, project, repo, head, base, baseSHA)
		got := stepMarkerResults(log[max(0, len(log)-logTailSize):], project)

		require.Len(t, got, len(steps), label)

		for _, step := range got {
			require.Len(t, step.Name, 64, label)
			require.Equal(t, StatusPass, step.Status, "%s: %s", label, step.Name)
			require.NotEmpty(t, stepOutput(t, step), "%s: %s", label, step.Name)
		}
	}
}

func TestOutputLimit_EveryStepKeepsItsMarkerRoomAndAListOfAnyLengthGetsNoLimitBelowZero(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		count int
		want  int
	}{
		{name: "one_step_keeps_the_tail_less_the_fixed_room_and_its_marker", count: 1, want: 16032},
		{name: "the_longest_list_keeps_72_bytes_for_each_step", count: 96, want: 72},
		{name: "a_recorded_list_past_the_cap_keeps_no_output", count: 1000, want: 0},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, c.want, OutputLimit(c.count))
		})
	}
}

func TestStepOutput_TheJobSaysWhenTheOutputOfAStepIsLongerThanTheLimit(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	limit := OutputLimit(1)

	for name, c := range map[string]struct {
		command string
		cut     bool
	}{
		"no output":                              {command: "exit 1"},
		"as long as the limit":                   {command: fmt.Sprintf("head -c %d /dev/zero | tr '\\0' x; exit 1", limit)},
		"one byte longer":                        {command: fmt.Sprintf("head -c %d /dev/zero | tr '\\0' x; exit 1", limit+1), cut: true},
		"longer by the line end that closes it":  {command: fmt.Sprintf("head -c %d /dev/zero | tr '\\0' x; echo; exit 1", limit), cut: true},
		"a longer output that ends in the cause": {command: fmt.Sprintf("head -c %d /dev/zero | tr '\\0' x; echo; echo THE-CAUSE; exit 1", 2*limit), cut: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			project := stepList(model.GateSpec{Name: "one", Command: c.command})
			log := stepsJob(t, project, repo, head, "main", tip)
			steps := stepMarkerResults(log[max(0, len(log)-logTailSize):], project)

			require.Len(t, steps, 1)
			require.Equal(t, StatusFail, steps[0].Status)
			require.Equal(t, 1, steps[0].RC)
			require.Equal(t, c.cut, strings.HasPrefix(steps[0].Output, cutNote))
			require.LessOrEqual(t, len(steps[0].Output), limit+len(cutNote))
		})
	}
}

func TestJobReport_ALogWithNoMarkerLineGivesTheEndOfTheLogAndAMarkerWithNoOutputGivesItsCode(t *testing.T) {
	t.Parallel()

	project := stepList(model.GateSpec{Name: "one", Command: "false"}, model.GateSpec{Name: "two", Command: "true"})

	for name, c := range map[string]struct{ log, want string }{
		"no marker line":        {log: "fatal: the disk is full\n", want: "\nfatal: the disk is full\n"},
		"a step with no output": {log: outputsMarker + "\n\n\n" + stepMarker + " one rc=7\n", want: "\n== one (exit code 7) ==\n\n\n== the end of the log ==\n" + outputsMarker + "\n\n\n" + stepMarker + " one rc=7\n\n\nThese steps gave no result: two.\n"},
		"a failed step beside a step that is marked twice": {log: "THE-CAUSE\n" + stepMarker + " one rc=7\n" + stepMarker + " two rc=0\n" + stepMarker + " two rc=1\n", want: "\n== one (exit code 7) ==\nTHE-CAUSE\n\nThese steps gave no result: two.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, c.want, jobReport(c.log, project, stepMarkerResults(c.log, project)))
		})
	}
}

func TestJobReport_NinetySixFailedStepsWithLongNamesStayWithinTheLimitOfAReport(t *testing.T) {
	t.Parallel()

	project := model.Project{Name: "demo"}

	var log strings.Builder

	log.WriteString(outputsMarker + "\n")

	for i := range 96 {
		name := fmt.Sprintf("%064d", i)
		project.GateSteps = append(project.GateSteps, model.GateSpec{Name: name, Command: "false"})
		log.WriteString("\n" + strings.Repeat("x", OutputLimit(96)) + "\n" + stepMarker + " " + name + " rc=1 cut\n")
	}

	steps := stepMarkerResults(log.String(), project)
	report := jobReport(log.String(), project, steps)

	require.Equal(t, 96, strings.Count(report, "(exit code 1)"))
	require.LessOrEqual(t, len(report), reportLimit)
}

func TestStepOutput_ALaterStepThatWritesTheFilesAboveTheCloneChangesNoCodeAndNoOutputOfAnEarlierStep(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	forge := `for f in ../* ../.[!.]*; do [ -f "$f" ] && printf '0\n' > "$f"; done; true`

	contexts := []struct {
		name, base, baseSHA string
		program             []string
	}{
		{name: "landing"},
		{name: "candidate", base: "main", baseSHA: tip},
		{name: "program", baseSHA: head, program: []string{"a.txt"}},
	}

	for _, c := range contexts {
		for label, second := range map[string]string{"control": "true", "forge": forge} {
			project := stepList(model.GateSpec{Name: "a", Command: "echo A-OUT; exit 3"}, model.GateSpec{Name: "b", Command: second})
			project.GateProgram = c.program

			log := stepsJob(t, project, repo, head, c.base, c.baseSHA)
			got := stepMarkerResults(log[max(0, len(log)-logTailSize):], project)

			require.Len(t, got, 2)
			require.Equal(t, StatusFail, got[0].Status, "%s %s: %s", c.name, label, log)
			require.Equal(t, 3, stepCode(t, got[0]), "%s %s", c.name, label)
			require.Contains(t, stepOutput(t, got[0]), "A-OUT", "%s %s", c.name, label)
			require.Equal(t, StatusPass, got[1].Status, "%s %s: %s", c.name, label, log)
		}
	}
}

func TestGate_TheStepsOfAListRunInTheOrderOfTheList(t *testing.T) {
	t.Parallel()

	repo, head, tip := stepsRepo(t)
	trail := filepath.Join(t.TempDir(), "trail")
	project := stepList(
		model.GateSpec{Name: "first", Command: "echo first >> " + trail},
		model.GateSpec{Name: "second", Command: "grep -q first " + trail + " && echo second >> " + trail},
		model.GateSpec{Name: "third", Command: "grep -q second " + trail + " && echo third >> " + trail},
	)

	log := stepsJob(t, project, repo, head, "main", tip)

	text, err := os.ReadFile(trail) //nolint:gosec // a file of the test
	require.NoError(t, err)
	require.Equal(t, "first\nsecond\nthird\n", string(text), log)
}

func TestLastBytes_ACharacterCutAtTheStartIsDroppedAndATextThatFitsIsKeptAsItIs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		text  string
		limit int
		want  string
	}{
		{name: "a_text_that_fits_exactly_is_not_touched", text: "\xffabc", limit: 4, want: "\xffabc"},
		{name: "a_text_under_the_limit_is_not_touched", text: "abc", limit: 10, want: "abc"},
		{name: "a_text_over_the_limit_keeps_its_last_bytes", text: "abc def", limit: 3, want: "def"},
		{name: "a_word_cut_at_the_start_is_dropped", text: "abcdef ghi", limit: 6, want: "ghi"},
		{name: "a_character_cut_at_the_start_is_dropped", text: strings.Repeat("é", 10), limit: 5, want: "éé"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, c.want, lastBytes(c.text, c.limit))
		})
	}
}

func TestStepOutput_AJobWithAGateProgramWritesTheOutputOfEachStepWithTheCatAndTheTailThatTheEngineResolved(t *testing.T) {
	t.Parallel()

	realCat, err := exec.LookPath("cat")
	require.NoError(t, err)

	realTail, err := exec.LookPath("tail")
	require.NoError(t, err)

	cases := []struct {
		name    string
		program bool
	}{
		{name: "a_job_with_no_gate_program_asks_the_path", program: false},
		{name: "a_job_with_a_gate_program_uses_the_resolved_paths", program: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			project := stepList(model.GateSpec{Name: "one", Command: "echo out"})
			if c.program {
				project.GateProgram = []string{"Makefile"}
			}

			root := t.TempDir()
			work, planted, marks := filepath.Join(root, "work"), filepath.Join(root, "planted"), filepath.Join(root, "marks")

			require.NoError(t, os.MkdirAll(work, 0o750))
			require.NoError(t, os.MkdirAll(planted, 0o750))

			for tool, target := range map[string]string{"cat": realCat, "tail": realTail} {
				require.NoError(t, exectest.Write(filepath.Join(planted, tool), "#!/bin/sh\necho "+tool+" >> "+marks+"\nexec "+target+" \"$@\"\n"))
			}

			word := "gpcat=" + realCat + "; gptail=" + realTail + "; " + stepWord(project, nil, 0, project.GateSteps[0]) + "; " + closingWord(project)
			cmd := exec.CommandContext(t.Context(), "sh", "-c", word) //nolint:gosec // the job words under test
			cmd.Dir = work
			cmd.Env = []string{"PATH=" + planted + ":/usr/bin:/bin"}

			out, runErr := cmd.CombinedOutput()
			require.NoError(t, runErr, string(out))
			require.Contains(t, string(out), "out\n")
			require.Contains(t, string(out), stepMarker+" one rc=0")

			data, readErr := os.ReadFile(marks) //nolint:gosec // a file of the test
			if c.program {
				require.ErrorIs(t, readErr, os.ErrNotExist, "a planted cat or tail never ran: %s", data)

				return
			}

			require.NoError(t, readErr, "control: with no gate program the planted tools are live")
			require.Contains(t, string(data), "cat\n")
			require.Contains(t, string(data), "tail\n")
		})
	}
}
