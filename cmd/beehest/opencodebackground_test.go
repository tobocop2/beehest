package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// verdictText is the answer that the scripted model writes into the output file, and earlyText an answer that it replaces later.
const (
	verdictText = `{"verdict":"approve"}`
	earlyText   = `{"verdict":"early"}`
)

// shortQuiet stands in for the 5 minutes that a step stays open after its answer.
const shortQuiet = 10 * time.Second

// quickRunner is a runner with shortQuiet. Its other timers keep their time.
func quickRunner() agent.Runner {
	return agent.Runner{AfterFunc: func(limit time.Duration, fire func()) agent.Timer {
		if limit == 5*time.Minute {
			limit = shortQuiet
		}

		return time.AfterFunc(limit, fire)
	}}
}

// timedShell is a call of the shell tool with a time limit in milliseconds. OpenCode 2.x moves a command that passes it to the background, and 1.x stops the command.
func (o openCode) timedShell(command string, limit int) modelStep {
	step := o.shell(command)
	step.args["timeout"] = limit

	return step
}

// startSubagent is a call of the subagent tool of 2.x. The subagent works in the background and wakes the agent when it is done.
func startSubagent() modelStep {
	return modelStep{tool: "subagent", args: map[string]any{"agent": "general", "description": "look for a bug", "prompt": subagentPrompt, "background": true}}
}

// runWithAnswer runs a step that declares the output verdict. script returns the steps of the model from the shell call that writes the answer, and subagent
// holds the steps of a subagent that the script starts.
func runWithAnswer(t *testing.T, box *model.Sandbox, script func(write string) []modelStep, subagent ...modelStep) (opencodeRun, string) {
	t.Helper()

	program, err := exec.LookPath("opencode")
	require.NoError(t, err)

	state, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	output := filepath.Join(state, "outputs", "7.review", "output.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(output), 0o700))

	rig := openCodeRig(t, program)
	rig.f.agents.run = quickRunner().Run
	scripted := newScriptedModel(t, script("printf '%s' '"+verdictText+"' > "+output))
	scripted.subagent = subagent

	req := openCodeRequest(box)
	req.Outputs, req.OutputFile, req.Timeout = []string{"verdict"}, output, 2*time.Minute
	req.Subagents = len(subagent) > 0

	return runOpenCodeRequest(t, rig, scripted, providerConfig(t, scripted.url(), openRules()), req), output
}

// boxes are the two forms of a step: with no sandbox, and under the enforcer of the machine.
func boxes() map[string]*model.Sandbox {
	return map[string]*model.Sandbox{"no sandbox": nil, "sandbox": {Network: []string{"127.0.0.1"}}}
}

// requireAnswer fails unless the run ended well and its output file holds the verdict.
func requireAnswer(t *testing.T, got opencodeRun, output string) {
	t.Helper()

	require.Equal(t, agent.OutcomeExited, got.result.Outcome, got.describe())
	require.Zero(t, got.result.ExitCode, got.describe())
	assert.Equal(t, "done", got.result.Text, got.describe())

	raw, err := os.ReadFile(output) //nolint:gosec // a file of the test
	require.NoError(t, err)
	assert.JSONEq(t, verdictText, string(raw))
}

// A review that leaves a command at work ends with its answer, and the command does not outlive the step.
func TestRealOpenCode_AStepWithItsAnswerEndsWhileItsCommandIsStillAtWork(t *testing.T) {
	t.Parallel()
	oc := requireOpenCode(t)

	for name, box := range boxes() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, output := runWithAnswer(t, box, func(write string) []modelStep {
				return []modelStep{oc.timedShell("echo $$ > pid; exec sleep 600", 2000), oc.shell(write), {say: "done"}}
			})

			requireAnswer(t, got, output)
			assert.Equal(t, oc.two, strings.Contains(got.result.Note, "the agent gave its answer"), "only 2.x waits for the command\n"+got.describe())

			raw, err := os.ReadFile(filepath.Join(got.work, "pid"))
			require.NoError(t, err, got.describe())

			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			require.NoError(t, err)
			require.Eventually(t, func() bool { return syscall.Kill(pid, 0) != nil }, 10*time.Second, 20*time.Millisecond, "the command ends with the step")
		})
	}
}

// Work that is over before the command goes to the background does not keep the step open, whatever tool the agent called for it.
func TestRealOpenCode_WorkThatIsOverDoesNotKeepAStepOpen(t *testing.T) {
	t.Parallel()
	oc := requireOpenCode(t)

	if !oc.two {
		t.Skip("1.x has no work in the background")
	}

	execute := modelStep{tool: "execute", args: map[string]any{"code": "return 1 + 1"}}

	for name, row := range map[string]struct {
		before   []modelStep
		subagent []modelStep
	}{
		"a script":                    {before: []modelStep{execute}},
		"a tool that does not exist":  {before: []modelStep{{tool: "no_such_tool", args: map[string]any{}}}},
		"a subagent that was refused": {before: []modelStep{startSubagent()}},
		"a subagent that is done": {
			before:   []modelStep{startSubagent(), {say: "I wait."}},
			subagent: []modelStep{oc.shell("sleep 3; echo looked"), {say: "the subagent found a bug"}},
		},
	} {
		for where, box := range boxes() {
			t.Run(name+", "+where, func(t *testing.T) {
				t.Parallel()

				got, output := runWithAnswer(t, box, func(write string) []modelStep {
					return append(slices.Clone(row.before), oc.timedShell("exec sleep 600", 2000), oc.shell(write), modelStep{say: "done"})
				}, row.subagent...)

				requireAnswer(t, got, output)
				assert.Contains(t, got.result.Note, "the agent gave its answer", got.describe())

				if len(row.subagent) > 0 {
					assert.Contains(t, got.requests, "the subagent found a bug", got.describe())
				}
			})
		}
	}
}

// An agent that ends its turn to wait for its command is woken by OpenCode, and beehest does not end the step before the answer.
func TestRealOpenCode_AStepThatWaitsForItsCommandWorksOnUntilItsAnswer(t *testing.T) {
	t.Parallel()
	oc := requireOpenCode(t)

	for name, box := range boxes() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, output := runWithAnswer(t, box, func(write string) []modelStep {
				if !oc.two {
					return []modelStep{oc.shell("sleep 5; echo finished"), oc.shell(write), {say: "done"}}
				}

				return []modelStep{oc.timedShell("sleep 5; echo finished", 1000), {say: "I wait for the command."}, oc.shell(write), {say: "done"}}
			})

			requireAnswer(t, got, output)
			assert.Contains(t, got.requests, "finished", got.describe())
		})
	}
}

// A step with a first answer whose agent then waits. The session goes on, and the later answer counts.
func TestRealOpenCode_AStepWithAnEarlyAnswerKeepsTheLaterOne(t *testing.T) {
	t.Parallel()
	oc := requireOpenCode(t)

	if !oc.two {
		t.Skip("1.x has no work in the background")
	}

	early := func(write string) modelStep { return oc.shell(strings.Replace(write, verdictText, earlyText, 1)) }
	wait := modelStep{say: "I wait."}
	slow := func(step modelStep) modelStep {
		step.quiet = shortQuiet + 5*time.Second

		return step
	}

	for name, row := range map[string]struct {
		script   func(write string) []modelStep
		subagent []modelStep
	}{
		"its command ends in the quiet time": {script: func(write string) []modelStep {
			return []modelStep{oc.timedShell("sleep 4", 1000), early(write), wait, oc.shell(write), {say: "done"}}
		}},
		// OpenCode prints nothing while the model works, so the start of the model call is the last line for longer than the quiet time.
		"its model is quiet for longer than that": {script: func(write string) []modelStep {
			return []modelStep{oc.timedShell("sleep 4", 1000), early(write), wait, slow(oc.shell(write)), {say: "done"}}
		}},
		// OpenCode names its open work again only when the number of its jobs changes, so its last line names the command that ended.
		"a subagent takes the place of a command that ended": {script: func(write string) []modelStep {
			return []modelStep{oc.timedShell("sleep 3", 1000), wait, early(write), startSubagent(), wait, oc.shell(write), {say: "done"}}
		}, subagent: []modelStep{oc.shell("sleep 15; echo looked"), {say: "the subagent found a bug"}}},
		"a subagent whose model is quiet for longer than that": {script: func(write string) []modelStep {
			return []modelStep{oc.timedShell("sleep 3", 1000), wait, early(write), startSubagent(), wait, oc.shell(write), {say: "done"}}
		}, subagent: []modelStep{slow(modelStep{say: "the subagent found a bug"})}},
		// No session works while the subagent waits for its command, and only the job list of OpenCode names that command.
		"a subagent waits for its own command": {script: func(write string) []modelStep {
			return []modelStep{oc.timedShell("sleep 3", 1000), wait, early(write), startSubagent(), wait, wait, oc.shell(write), {say: "done"}}
		}, subagent: []modelStep{oc.timedShell("sleep 25; echo looked", 1000), wait, {say: "the subagent found a bug"}}},
	} {
		for where, box := range boxes() {
			t.Run(name+", "+where, func(t *testing.T) {
				t.Parallel()

				got, output := runWithAnswer(t, box, row.script, row.subagent...)

				requireAnswer(t, got, output)
				assert.Empty(t, got.result.Note, got.describe())

				if len(row.subagent) > 0 {
					assert.Contains(t, got.requests, "the subagent found a bug", got.describe())
				}
			})
		}
	}
}
