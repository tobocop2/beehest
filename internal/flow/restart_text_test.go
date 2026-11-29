package flow

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
)

// restartSteps is the order that starts a stopped item again: a resume replays the recorded stop, so the resume comes first, then the cancel, then the run.
func restartSteps(item string) string {
	return "run beehest resume " + item + ", then beehest cancel " + item + ", then beehest run " + item
}

func assertNamesTheRestartSteps(t *testing.T, err error) {
	t.Helper()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "REFUSE")
	assert.Contains(t, err.Error(), restartSteps(testItem), "the text names resume, then cancel, then run")
	assert.Contains(t, err.Error(), "A plain beehest resume replays this stop", "the text says why a plain resume is not the instruction")
}

func TestRestartText_ACapStopOfALocalQueueOrResearchExampleNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	for _, guard := range capGuards {
		if guard.example == "swarm" {
			continue
		}

		t.Run(guard.step, func(t *testing.T) {
			t.Parallel()

			rig, _, file := guardRig(t, guard)

			_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

			assertNamesTheRestartSteps(t, err)
		})
	}
}

func TestRestartText_ACappedPlanOfTheRemediationExampleNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	rig, file := capRig(t, func(int) string { return "approve" }, func(r AgentRequest) bool { return r.Model == "opus" }, agent.OutcomeTurnCap)

	_, err := runPipeline(rig.h.engine(t), file)

	assertNamesTheRestartSteps(t, err)
}

func TestRestartText_ACappedImplementOfTheRemediationExampleNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	rig, file := capRig(t, func(int) string { return "approve" }, func(r AgentRequest) bool { return r.Model == "sonnet" && r.Resume == "" }, agent.OutcomeTurnCap)

	_, err := runPipeline(rig.h.engine(t), file)

	assertNamesTheRestartSteps(t, err)
}

func TestRestartText_ACappedReviewOfTheReviewLoopNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	rig, file := capRig(t, func(int) string { return "changes" }, nthCall(4), agent.OutcomeBudgetCap)

	_, err := runPipeline(rig.h.engine(t), file)

	assertNamesTheRestartSteps(t, err)
}

func TestRestartText_ACappedSettleOfTheRemediationExampleNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	settle := 2 + len(capModels(2)) + 1
	rig, file := capRig(t, func(int) string { return "changes" }, nthCall(settle+1), agent.OutcomeTurnCap) // the sweep is one more call than capModels lists
	rig.setRound("fix_rounds", oneFixRound)
	engine := rig.h.engine(t)
	done := pipelineInBackground(engine, file)

	waitOn(t, ownerAsks(t, rig.h))
	require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))
	outcome := receive(t, done)

	assertNamesTheRestartSteps(t, outcome.err)
}

// restartSentence is the sentence that ends a replayed stop text. ITEM stands for each item id.
const restartSentence = "A plain beehest resume replays this stop. To start the item again, run beehest resume ITEM, then beehest cancel ITEM, then beehest run ITEM."

// restartSites are the workflow files of the examples and of the library that the scan reads.
var restartSites = []string{"../../examples", "../workflow/lib"}

// stopText is the text that one fail() call of a workflow file builds.
type stopText struct {
	line int
	text string
	// waitTimeout is true when the call sits in the body of an `if <wait result>.timed_out` branch.
	waitTimeout bool
}

// renderText builds the string that an expression gives, from the syntax tree. A value that is not a string literal shows as ITEM, and a call of restart_steps shows as the shared sentence.
func renderText(expr syntax.Expr, helpers map[string]bool) string {
	switch node := expr.(type) {
	case *syntax.Literal:
		if text, ok := node.Value.(string); ok {
			return text
		}
	case *syntax.ParenExpr:
		return renderText(node.X, helpers)
	case *syntax.CallExpr:
		if name, ok := node.Fn.(*syntax.Ident); ok && helpers[name.Name] {
			return restartSentence
		}
	case *syntax.BinaryExpr:
		if node.Op == syntax.PLUS {
			return renderText(node.X, helpers) + renderText(node.Y, helpers)
		}

		if node.Op == syntax.PERCENT {
			return formatText(renderText(node.X, helpers), node.Y, helpers)
		}
	}

	return "ITEM"
}

// helperNames lists the names that a file calls the shared helper by: the name that a top-level def gives it, and each name that a top-level load binds to it. A load that binds the name restart_steps to another function leaves it unlisted.
func helperNames(parsed *syntax.File) map[string]bool {
	names := map[string]bool{}

	for _, stmt := range parsed.Stmts {
		switch node := stmt.(type) {
		case *syntax.DefStmt:
			if node.Name.Name == "restart_steps" {
				names[node.Name.Name] = true
			}
		case *syntax.LoadStmt:
			for i, from := range node.From {
				names[node.To[i].Name] = from.Name == "restart_steps"
			}
		}
	}

	return names
}

// formatText fills the verbs of a format string with the rendered operands of a `%` expression.
func formatText(format string, operands syntax.Expr, helpers map[string]bool) string {
	for {
		paren, ok := operands.(*syntax.ParenExpr)
		if !ok {
			break
		}

		operands = paren.X
	}

	list := []syntax.Expr{operands}
	if tuple, ok := operands.(*syntax.TupleExpr); ok {
		list = tuple.List
	}

	var out strings.Builder

	next := 0

	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 == len(format) {
			out.WriteByte(format[i])

			continue
		}

		i++

		if format[i] == '%' || next == len(list) {
			out.WriteByte('%')

			continue
		}

		out.WriteString(renderText(list[next], helpers))

		next++
	}

	return out.String()
}

// stopTextsOf lists the fail() calls of a workflow file whose text names a resume. It reads the syntax tree, so a comment never counts and a text that is split over lines counts whole.
func stopTextsOf(t *testing.T, name, source string) []stopText {
	t.Helper()

	parsed, err := model.StarlarkFileOptions().Parse(name, source, 0)
	require.NoError(t, err)

	var (
		found    []stopText
		stack    []syntax.Node
		received = receivedNames(parsed)
		helpers  = helperNames(parsed)
	)

	syntax.Walk(parsed, func(node syntax.Node) bool {
		if node == nil {
			stack = stack[:len(stack)-1]

			return true
		}

		stack = append(stack, node)

		call, isCall := node.(*syntax.CallExpr)
		if !isCall {
			return true
		}

		if fn, ok := call.Fn.(*syntax.Ident); !ok || fn.Name != "fail" || len(call.Args) == 0 {
			return true
		}

		text := renderText(call.Args[0], helpers)
		if strings.Contains(strings.ToLower(text), "beehest resume") {
			found = append(found, stopText{line: int(call.Lparen.Line), text: text, waitTimeout: inTimedOutBranch(stack, received)})
		}

		return true
	})

	return found
}

// inTimedOutBranch says whether the innermost node of the stack is in the body of an `if <wait result>.timed_out` branch. A resume does not replay that stop: the wait asks again (the test research-desk-recover shows it).
// A name that holds the result of recv is not a wait result: a resume replays the recorded timeout of a recv.
func inTimedOutBranch(stack []syntax.Node, received map[string]bool) bool {
	for _, node := range stack {
		branch, ok := node.(*syntax.IfStmt)
		if !ok {
			continue
		}

		dot, isDot := branch.Cond.(*syntax.DotExpr)
		if !isDot || dot.Name.Name != "timed_out" {
			continue
		}

		if holder, named := dot.X.(*syntax.Ident); named && received[holder.Name] {
			continue
		}

		return true
	}

	return false
}

// receivedNames lists the names that the file assigns from a call of recv.
func receivedNames(parsed *syntax.File) map[string]bool {
	names := map[string]bool{}

	syntax.Walk(parsed, func(node syntax.Node) bool {
		assign, isAssign := node.(*syntax.AssignStmt)
		if !isAssign || assign.Op != syntax.EQ {
			return true
		}

		call, isCall := assign.RHS.(*syntax.CallExpr)
		if !isCall {
			return true
		}

		if fn, isIdent := call.Fn.(*syntax.Ident); isIdent && fn.Name == "recv" {
			if target, named := assign.LHS.(*syntax.Ident); named {
				names[target.Name] = true
			}
		}

		return true
	})

	return names
}

func TestRestartText_ACallOfTheSharedHelperThroughALoadAliasGivesTheSharedSentence(t *testing.T) {
	t.Parallel()

	aliased := "load(\"../workflow/lib/review_fix.star\", steps = \"restart_steps\")\ndef main(item):\n    fail(\"REFUSE: x. %s\" % steps(item))\n"
	stops := stopTextsOf(t, "alias.star", aliased)
	require.Len(t, stops, 1)
	assert.Contains(t, stops[0].text, restartSentence, "a call through a load alias is a call of the shared helper")

	other := "load(\"../workflow/lib/review_fix.star\", steps = \"other_steps\")\ndef main(item):\n    fail(\"REFUSE: x. Run beehest resume. %s\" % steps(item))\n"
	stops = stopTextsOf(t, "other.star", other)
	require.Len(t, stops, 1)
	assert.NotContains(t, stops[0].text, restartSentence, "a load alias of another function is not the shared helper")
}

func TestRestartText_OnlyTheNameThatALoadBindsToTheSharedHelperIsTheHelper(t *testing.T) {
	t.Parallel()

	rebound := "load(\"@beehest//review_fix.star\", restart_steps = \"other_steps\")\ndef main(item):\n    fail(\"REFUSE: x. Run beehest resume. %s\" % restart_steps(item))\n"
	stops := stopTextsOf(t, "rebound.star", rebound)
	require.Len(t, stops, 1)
	assert.NotContains(t, stops[0].text, restartSentence, "a load that binds restart_steps to another function does not give the helper")

	unbound := "def main(item):\n    fail(\"REFUSE: x. Run beehest resume. %s\" % restart_steps(item))\n"
	stops = stopTextsOf(t, "unbound.star", unbound)
	require.Len(t, stops, 1)
	assert.NotContains(t, stops[0].text, restartSentence, "a name that nothing binds is not the helper")

	defined := "def restart_steps(item):\n    return \"x\"\ndef main(item):\n    fail(\"REFUSE: x. Run beehest resume. %s\" % restart_steps(item))\n"
	stops = stopTextsOf(t, "defined.star", defined)
	require.Len(t, stops, 1)
	assert.Contains(t, stops[0].text, restartSentence, "a file that defines restart_steps calls the helper by that name")
}

func TestRestartText_ALoadInsideAFunctionBindsNoHelperName(t *testing.T) {
	t.Parallel()

	nested := "def main(item):\n    load(\"@beehest//review_fix.star\", steps = \"restart_steps\")\n    fail(\"REFUSE: x. Run beehest resume. %s\" % steps(item))\n"

	parsed, err := model.StarlarkFileOptions().Parse("nested.star", nested, 0)
	require.NoError(t, err)
	assert.False(t, helperNames(parsed)["steps"], "only a top-level load binds a name")
}

func TestRestartText_AnAliasedCallIsReadInEachOperandOfAnExpression(t *testing.T) {
	t.Parallel()

	const load = "load(\"@beehest//review_fix.star\", steps = \"restart_steps\")\n"

	for _, tc := range []struct{ name, call string }{
		{"plus right operand", "\"REFUSE: x. Run beehest resume. \" + steps(item)"},
		{"plus left operand", "steps(item) + \" Run beehest resume.\""},
		{"parenthesis", "(steps(item))"},
		{"percent left side", "steps(item) % ()"},
		{"percent operand", "\"%s Run beehest resume.\" % steps(item)"},
	} {
		stops := stopTextsOf(t, "operand.star", load+"def main(item):\n    fail("+tc.call+")\n")
		require.Len(t, stops, 1, tc.name)
		assert.Contains(t, stops[0].text, restartSentence, tc.name)
	}
}

func TestRestartText_AStopTextInASourceFileIsReadFromTheSyntaxTreeNotFromItsLines(t *testing.T) {
	t.Parallel()

	comment := "# REFUSE texts say: run beehest resume %s, then run again.\ndef main(item):\n    pass\n"
	assert.Empty(t, stopTextsOf(t, "comment.star", comment), "a comment is not a stop text")

	split := "def main(item):\n    fail(\"REFUSE: the step stopped. \" +\n         \"Run beehest resume %s.\" % item.id)\n"
	stops := stopTextsOf(t, "split.star", split)
	require.Len(t, stops, 1, "a text that is split over two lines is one stop text")
	assert.Equal(t, "REFUSE: the step stopped. Run beehest resume ITEM.", stops[0].text)
	assert.NotContains(t, stops[0].text, restartSentence)

	whole := "def main(item):\n    fail((\"REFUSE: x. \" +\n         \"A plain beehest resume replays this stop. To start the item again, run beehest resume %s, \" +\n         \"then beehest cancel %s, then beehest run %s.\") % (item.id, item.id, item.id))\n"
	stops = stopTextsOf(t, "whole.star", whole)
	require.Len(t, stops, 1)
	assert.Contains(t, stops[0].text, restartSentence, "the sentence is found across the split")

	helper := "load(\"@beehest//review_fix.star\", \"restart_steps\")\ndef main(item):\n    fail(\"REFUSE: x. %s\" % restart_steps(item))\n"
	stops = stopTextsOf(t, "helper.star", helper)
	require.Len(t, stops, 1)
	assert.Contains(t, stops[0].text, restartSentence, "a call of the shared helper gives the sentence")
}

func TestRestartText_OnlyAStopRaisedOnTheTimedOutFieldOfAWaitResultIsLeftAlone(t *testing.T) {
	t.Parallel()

	waited := "def main(item):\n    ruling = wait(\"q\", name = \"n\", timeout = \"1s\")\n    if ruling.timed_out:\n        fail(\"REFUSE: no answer. Run beehest resume.\")\n    fail(\"REFUSE: other. Run beehest resume.\")\n"
	stops := stopTextsOf(t, "wait.star", waited)

	require.Len(t, stops, 2)
	assert.True(t, stops[0].waitTimeout, "the stop in the timed_out branch is the wait timeout")
	assert.False(t, stops[1].waitTimeout, "a stop outside the branch is not")

	received := "def main(item):\n    got = recv(\"t\", timeout = \"1s\")\n    if got.timed_out:\n        fail(\"REFUSE: late. Run beehest resume.\")\n"
	stops = stopTextsOf(t, "recv.star", received)

	require.Len(t, stops, 1)
	assert.False(t, stops[0].waitTimeout, "the timeout of a recv is replayed, so its stop holds the shared sentence")
}

func TestRestartText_TheLibraryHelperReturnsTheSharedSentence(t *testing.T) {
	t.Parallel()

	body, err := os.ReadFile("../workflow/lib/review_fix.star")
	require.NoError(t, err)

	parsed, err := model.StarlarkFileOptions().Parse("review_fix.star", body, 0)
	require.NoError(t, err)

	rendered := ""

	for _, stmt := range parsed.Stmts {
		def, ok := stmt.(*syntax.DefStmt)
		if !ok || def.Name.Name != "restart_steps" {
			continue
		}

		for _, inner := range def.Body {
			if returned, isReturn := inner.(*syntax.ReturnStmt); isReturn {
				rendered = renderText(returned.Result, helperNames(parsed))
			}
		}
	}

	assert.Equal(t, restartSentence, rendered)
}

func TestRestartText_EveryStopTextInTheExamplesAndTheLibraryThatNamesAResumeHoldsTheSharedSentence(t *testing.T) {
	t.Parallel()

	var timeouts []string

	scanned, stops := 0, 0

	for _, root := range restartSites {
		require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			require.NoError(t, err)

			if entry.IsDir() || !strings.HasSuffix(path, ".star") {
				return nil
			}

			body, readErr := os.ReadFile(path) //nolint:gosec // the test reads the example files of the repository
			require.NoError(t, readErr)

			scanned++

			for _, stop := range stopTextsOf(t, path, string(body)) {
				if stop.waitTimeout {
					timeouts = append(timeouts, path)

					continue
				}

				stops++

				assert.Contains(t, stop.text, restartSentence, "%s:%d: the stop text names resume, then cancel, then run", path, stop.line)
			}

			return nil
		}))
	}

	assert.Greater(t, scanned, 10, "the scan reads the workflow files")
	assert.Greater(t, stops, 8, "the scan finds the stop texts")
	assert.Equal(t, []string{"../../examples/ticket-pipeline/partition.star"}, timeouts, "one wait timeout stop is left alone, in the ticket pipeline")
}
