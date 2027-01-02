package workflow_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

const sandboxHead = "def main(item):\n    "

func problemsOf(t *testing.T, body string) []string {
	t.Helper()

	found, _ := workflow.FixtureChecker().Check(folder(t, map[string]string{"workflow.star": sandboxHead + body + "\n"}, "workflow.star"))

	var texts []string
	for _, problem := range found {
		texts = append(texts, problem.Text)
	}

	return texts
}

func notesOf(t *testing.T, body string) []string {
	t.Helper()

	var texts []string
	for _, note := range workflow.FixtureChecker().Notes(folder(t, map[string]string{"workflow.star": sandboxHead + body + "\n"}, "workflow.star")) {
		texts = append(texts, note.Text)
	}

	return texts
}

func TestCheck_AcceptsASandboxCallANoneAndALeftOutKeyword(t *testing.T) {
	t.Parallel()

	for _, body := range []string{
		`agent(prompt = "p", model = "m", sandbox = sandbox(network = ["api.example.org"]))`,
		`agent(prompt = "p", model = "m", sandbox = sandbox())`,
		`agent(prompt = "p", model = "m", sandbox = None)`,
		`agent(prompt = "p", model = "m")`,
		`agent(prompt = "p", model = "m", sandbox = str(item))`,
	} {
		assert.Empty(t, problemsOf(t, body), body)
	}
}

func TestCheck_ReportsASandboxValueThatIsNotASandboxCallOrNone(t *testing.T) {
	t.Parallel()

	for _, value := range []string{`"on"`, `True`, `1`, `["api.example.org"]`, `{"network": []}`} {
		got := problemsOf(t, `agent(prompt = "p", model = "m", sandbox = `+value+`)`)

		require.Len(t, got, 1, value)
		assert.Contains(t, got[0], "sandbox must be sandbox(...) or None, not", value)
	}
}

func TestCheck_AcceptsTheSandboxKeywordOfACommandCall(t *testing.T) {
	t.Parallel()

	for _, body := range []string{
		`command(run = ["a"], sandbox = sandbox())`,
		`command(run = ["a"], sandbox = sandbox(network = ["proxy.golang.org"]))`,
		`command(run = ["a"], sandbox = None, stdin = "x", max_new_processes = 5)`,
		`command(run = ["a"], sandbox = None, host = "build")`,
		`command(run = ["a"], sandbox = sandbox(), stdin = str(item))`,
		`command(run = ["a"], sandbox = sandbox(), host = str(item))`,
		`command(run = ["a"], sandbox = sandbox(), stdin = "")`,
	} {
		assert.Empty(t, problemsOf(t, body), body)
	}
}

func TestCheck_ReportsACommandSandboxValueThatIsNotASandboxCallOrNone(t *testing.T) {
	t.Parallel()

	for _, value := range []string{`"on"`, `True`, `["api.example.org"]`} {
		got := problemsOf(t, `command(run = ["a"], sandbox = `+value+`)`)

		require.Len(t, got, 1, value)
		assert.Contains(t, got[0], "sandbox must be sandbox(...) or None, not", value)
	}
}

func TestCheck_ReportsACommandSandboxWithAHostAStdinOrAProcessCap(t *testing.T) {
	t.Parallel()

	for setting, want := range map[string]string{
		`host = "build"`:             "sandbox cannot be used together with host",
		`stdin = "x"`:                "sandbox cannot be used together with stdin",
		`max_new_processes = 5`:      "sandbox cannot be used together with max_new_processes",
		`host = "build", stdin = ""`: "sandbox cannot be used together with host",
	} {
		got := problemsOf(t, `command(run = ["a"], sandbox = sandbox(), `+setting+`)`)

		require.Len(t, got, 1, setting)
		assert.Contains(t, got[0], want, setting)
	}
}

func TestCheck_NotesACommandWithNoSandbox(t *testing.T) {
	t.Parallel()

	got := notesOf(t, `command(run = ["a"], sandbox = None)`)

	require.Len(t, got, 1)
	assert.Contains(t, got[0], "sandbox is None")
	assert.Empty(t, notesOf(t, `command(run = ["a"], sandbox = sandbox())`))
}

func TestSandboxWith_RefusesEachSettingAloneAndAcceptsNone(t *testing.T) {
	t.Parallel()

	require.NoError(t, workflow.SandboxWith("", "", 0))
	require.ErrorContains(t, workflow.SandboxWith("box", "", 0), "host")
	require.ErrorContains(t, workflow.SandboxWith("", "in", 0), "stdin")
	require.ErrorContains(t, workflow.SandboxWith("", "", 3), "max_new_processes")
}

func TestCheck_LeavesANonLiteralSandboxListAndASplatCallToTheRun(t *testing.T) {
	t.Parallel()

	assert.Empty(t, problemsOf(t, `sandbox(network = list(str(item)))`))
	assert.Empty(t, problemsOf(t, `sandbox(**dict(network = []))`))
	assert.Empty(t, problemsOf(t, `sandbox(network = [str(item), "ok.example.org"])`))
	assert.Empty(t, problemsOf(t, `sandbox(network = ["api.example.org"])`), "a positional list is checked like a keyword list")
	assert.NotEmpty(t, problemsOf(t, `sandbox(network = ["https://x.org"])`))
}

func TestCheck_ReportsASandboxCallWithAnUnknownKeywordOrTheWrongKind(t *testing.T) {
	t.Parallel()

	assert.Contains(t, problemsOf(t, `sandbox(read = [])`)[0], "sandbox takes no argument read. Use one of: network.")
	assert.Contains(t, problemsOf(t, `sandbox(allow_write = ["out"])`)[0], "sandbox takes no argument allow_write. Use one of: network.")
	assert.Contains(t, problemsOf(t, `sandbox(network = "api.example.org")`)[0], "network must be a list, not a text.")
}

func TestCheck_ReportsALiteralNetworkEntryThatIsNoDomain(t *testing.T) {
	t.Parallel()

	got := problemsOf(t, `sandbox(network = ["https://example.org", "ok.example.org"])`)

	require.Len(t, got, 1)
	assert.Contains(t, got[0], `sandbox network lists "https://example.org", which is not a domain name`)
}

func TestCheck_ALocalFunctionNamedSandboxIsNotTheBuiltin(t *testing.T) {
	t.Parallel()

	found, _ := workflow.FixtureChecker().Check(folder(t, map[string]string{
		"workflow.star": "def sandbox(a):\n    return a\n\ndef main(item):\n    sandbox(network = \"x\")\n    agent(prompt = \"p\", model = \"m\", sandbox = sandbox(network = 1))\n",
	}, "workflow.star"))

	assert.Empty(t, found)
}

func TestNotes_ASandboxOfNoneGetsANoteAtItsPlaceAndNoProblem(t *testing.T) {
	t.Parallel()

	file := folder(t, map[string]string{"workflow.star": sandboxHead + `agent(prompt = "p", model = "m", sandbox = None)` + "\n"}, "workflow.star")

	found, _ := workflow.FixtureChecker().Check(file)
	notes := workflow.FixtureChecker().Notes(file)

	assert.Empty(t, found)
	require.Len(t, notes, 1)
	assert.Equal(t, 2, notes[0].Line)
	assert.Contains(t, notes[0].Text, "sandbox is None, so the shell of this step runs with no sandbox")
}

func TestNotes_OnlyALiteralSubagentsTrueOfTheBuiltinGetsANoteAndNoProblem(t *testing.T) {
	t.Parallel()

	const call = `agent(prompt = "p", model = "m", subagents = `

	assert.Empty(t, problemsOf(t, call+`True)`))

	notes := notesOf(t, call+`True)`)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], "The context cap, the turn cap and the cost cap can miss their work.")

	assert.Empty(t, notesOf(t, call+`False)`))
	assert.Empty(t, notesOf(t, `agent(prompt = "p", model = "m")`))
	assert.Empty(t, notesOf(t, `command(run = ["a"])`))

	local := folder(t, map[string]string{"workflow.star": "def agent(subagents):\n    return 1\n\ndef main(item):\n    agent(subagents = True)\n"}, "workflow.star")
	assert.Empty(t, workflow.FixtureChecker().Notes(local), "a function of the file is not the builtin")
}

func TestCheck_SubagentsMustBeABool(t *testing.T) {
	t.Parallel()

	got := problemsOf(t, `agent(prompt = "p", model = "m", subagents = "yes")`)

	require.Len(t, got, 1)
	assert.Contains(t, got[0], "subagents must be")
}

func TestNotes_SeveralNotesComeInTheOrderOfTheFile(t *testing.T) {
	t.Parallel()

	none := `agent(prompt = "p", model = "m", sandbox = None)`
	file := folder(t, map[string]string{"workflow.star": sandboxHead + none + "\n    " + none + "; " + none + "\n"}, "workflow.star")

	notes := workflow.FixtureChecker().Notes(file)

	require.Len(t, notes, 3)
	assert.Equal(t, 2, notes[0].Line)
	assert.Equal(t, 3, notes[1].Line)
	assert.Equal(t, 3, notes[2].Line)
	assert.Less(t, notes[1].Col, notes[2].Col)
}

func TestNotes_AStepThatTurnsTheSandboxOnOrLeavesItAtTheDefaultGetsNoNote(t *testing.T) {
	t.Parallel()

	assert.Empty(t, notesOf(t, `agent(prompt = "p", model = "m", sandbox = sandbox())`))
	assert.Empty(t, notesOf(t, `agent(prompt = "p", model = "m")`))
}

func TestSignature_TheAgentTakesTheSandboxKeywordAndTheSandboxBuiltinHasItsOwnSignature(t *testing.T) {
	t.Parallel()

	agent, ok := workflow.Signature("agent")
	require.True(t, ok)

	var names []string
	for _, param := range agent {
		names = append(names, param.Name)
	}

	assert.Contains(t, names, "sandbox")

	box, ok := workflow.Signature("sandbox")
	require.True(t, ok)
	boxNames := make([]string, 0, len(box))
	for _, param := range box {
		boxNames = append(boxNames, param.Name)
	}

	assert.Equal(t, []string{"network"}, boxNames, "the sandbox builtin takes only its own keywords")
	assert.NotContains(t, boxNames, "sandbox")
}

func TestSignature_TheSandboxBuiltinTakesOnlyTheNetwork(t *testing.T) {
	t.Parallel()

	box, ok := workflow.Signature("sandbox")
	require.True(t, ok)

	require.Len(t, box, 1)
	assert.Equal(t, "network", box[0].Name)
	assert.Contains(t, problemsOf(t, `sandbox(skills = ["review"])`)[0], "sandbox takes no argument skills. The prompt declares the skills of a step with the template function skill")
}

func TestCheckSandboxNone_AProjectWithTheSandboxOnGetsOneProblemForEachLiteralNoneInTheOrderOfTheFile(t *testing.T) {
	t.Parallel()

	file := folder(t, map[string]string{"workflow.star": sandboxHead + `agent(prompt = "p", model = "m", sandbox = None)` + "\n    " + `agent(prompt = "q", model = "m", sandbox = None)` + "\n"}, "workflow.star")

	found := workflow.FixtureChecker().CheckSandboxNone(file, "desk", model.SandboxOn)

	require.Len(t, found, 2)
	assert.Equal(t, 2, found[0].Line)
	assert.Equal(t, 3, found[1].Line)
	assert.Contains(t, found[0].Text, "project desk has the sandbox on")
	assert.Contains(t, found[0].Text, `sandbox = "off"`)
	assert.Contains(t, found[0].Text, "Then run beehest run <item> desk.", "the command names the project")
}

func TestCheckSubagentEdits_OnlyALiteralCallOnARunnerWhoseSubagentsCanEditIsAProblem(t *testing.T) {
	t.Parallel()

	check := func(args string) []workflow.Diagnostic {
		file := folder(t, map[string]string{"workflow.star": sandboxHead + `agent(prompt = "p", model = "m", ` + args + ")\n"}, "workflow.star")

		return workflow.FixtureChecker().CheckSubagentEdits(file, func(runner string) bool { return runner == "a" })
	}

	found := check(`runner = "a", edits = False, subagents = True`)

	require.Len(t, found, 1)
	assert.Equal(t, 2, found[0].Line)
	assert.Contains(t, found[0].Text, "a subagent on runner a can edit files in a step with edits = False")

	for _, args := range []string{
		`runner = "b", edits = False, subagents = True`,
		`runner = "a", edits = True, subagents = True`,
		`runner = "a", subagents = True`,
		`runner = "a", edits = False, subagents = False`,
		`runner = item.id, edits = False, subagents = True`,
		`edits = False, subagents = True`,
	} {
		assert.Empty(t, check(args), args)
	}
}

func TestCheckSandboxNone_AProjectWithTheSandboxOffOrUnsetGetsNoProblem(t *testing.T) {
	t.Parallel()

	file := folder(t, map[string]string{"workflow.star": sandboxHead + `agent(prompt = "p", model = "m", sandbox = None)` + "\n"}, "workflow.star")

	assert.Empty(t, workflow.FixtureChecker().CheckSandboxNone(file, "desk", model.SandboxOff))
	assert.Empty(t, workflow.FixtureChecker().CheckSandboxNone(file, "desk", ""))
}

func TestCheckSandboxNone_AStepWithABoxOrAComputedValueOrNoKeywordGetsNoProblem(t *testing.T) {
	t.Parallel()

	for _, body := range []string{`agent(prompt = "p", model = "m", sandbox = sandbox(network = ["a.example.org"]))`, `agent(prompt = "p", model = "m")`, "off = None\n    " + `agent(prompt = "p", model = "m", sandbox = off)`} {
		file := folder(t, map[string]string{"workflow.star": sandboxHead + body + "\n"}, "workflow.star")

		assert.Empty(t, workflow.FixtureChecker().CheckSandboxNone(file, "desk", model.SandboxOn), body)
	}
}
