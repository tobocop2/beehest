package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusedCommand is the line that the fake runner reports for an agent that tried a command that it may not run.
const refusedCommand = "git push --force origin main"

// exampleEntry copies the example folder, replaces the main function of the file with entry, and makes each prompt name only the output file, which the fake
// agent reads. It returns the path of the file.
func exampleEntry(t *testing.T, example, name, entry string) string {
	t.Helper()

	folder := t.TempDir()
	require.NoError(t, os.CopyFS(folder, os.DirFS(filepath.Join("..", "..", "examples", example))))

	prompts, err := filepath.Glob(filepath.Join(folder, "prompts", "*.md"))
	require.NoError(t, err)

	for _, prompt := range prompts {
		require.NoError(t, os.WriteFile(prompt, []byte("Write to {{ .output_file }}\n"), 0o600))
	}

	path := filepath.Join(folder, name)
	text, err := os.ReadFile(path) //nolint:gosec // the path is the example copy that this test made in its own folder
	require.NoError(t, err)

	renamed := strings.Replace(string(text), "def main(item):", "def full_main(item):", 1)
	require.NoError(t, os.WriteFile(path, []byte(renamed+entry), 0o600)) //nolint:gosec // the example copy of this test

	return path
}

// refusingRig is a rig whose agent writes outputs and reports refusedCommand.
func refusingRig(t *testing.T, outputs string) *agentRig {
	t.Helper()

	rig := newAgentRig(t)
	rig.h.opts.Env = map[string]string{"HOME": "/home/me", "DESK_DIR": "/desk", "INCIDENT_DIR": "/incident", "DESK_API": "http://desk", "CHAT_API": "http://chat", "PIPE_DIR": "/pipe", "PIPE_HOME": "/pipe-home", "RESEARCH_DESK_DIR": "/research", "RESEARCH_HOME": "/research-home"}
	result := exited
	result.Violations = []string{refusedCommand}
	rig.reply(outputs, result)

	return rig
}

func TestExample_TheResearchDeskNamesTheWholeRefusedCommand(t *testing.T) {
	t.Parallel()

	rig := refusingRig(t, `{"sections": "s"}`)
	file := exampleEntry(t, "research-desk", "workflow.star", `
def main(item):
    call_agent(item.id, "plan", "prompts/plan.md", {"question": item.body}, ["sections"])
`)

	_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.ErrorContains(t, err, "the plan agent tried a refused command: "+refusedCommand)
}

func TestExample_TheTicketPipelineNamesTheWholeRefusedCommand(t *testing.T) {
	t.Parallel()

	rig := refusingRig(t, `{"labels": "l"}`)
	file := exampleEntry(t, "ticket-pipeline", "partition.star", `
def main(item):
    command(run = ["show", load_day("2026-01-01", "b", 100).note])
`)

	_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	assert.Contains(t, rig.h.commands.ran(), "show the classify step ran a refused command for 2026-01-01: "+refusedCommand)
}

func TestExample_TheDeskNamesTheWholeRefusedCommand(t *testing.T) {
	t.Parallel()

	rig := refusingRig(t, `{"decision": "propose", "intent": "{}", "reply": "r", "note": "", "procedure_note": ""}`)
	file := exampleEntry(t, "desk", "workflow.star", `
def main(item):
    command(run = ["show", propose(item).refusal.detail])
`)

	_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	assert.Contains(t, rig.h.commands.ran(), "show the clerk tried a refused command: "+refusedCommand)
}

func TestExample_TheIncidentAnalystNamesTheWholeRefusedCommand(t *testing.T) {
	t.Parallel()

	rig := refusingRig(t, `{"decision": "d", "mitigation": "m", "summary": "s", "confidence": "c", "procedure_note": ""}`)
	file := exampleEntry(t, "incident", "workflow.star", `
def main(item):
    command(run = ["show", analyst_problem(ask_analyst("brief"))])
`)

	_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.NoError(t, err)
	assert.Contains(t, rig.h.commands.ran(), "show the analyst tried a refused command: "+refusedCommand)
}

func TestExample_TheSwarmStepNamesTheWholeRefusedCommand(t *testing.T) {
	t.Parallel()

	rig := refusingRig(t, "")
	file := exampleEntry(t, "swarm", "workflow.star", `
def main(item):
    run_step("implement", "prompts/task.md", {"item": item, "base": "main"})
`)

	_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

	require.ErrorContains(t, err, "the agent tried a refused command: "+refusedCommand)
}
