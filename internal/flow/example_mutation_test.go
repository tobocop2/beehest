package flow

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/step"
)

// exampleMutationCommand is the command that the example rig holds as vars.mutation_command.
var exampleMutationCommand = []string{"sh", "scripts/mutation-pr.sh"}

// factsWithMutation returns the facts of the run: the facts a test set, with the vars key mutation_command added when the test gave the harness a command.
// The added key never replaces a key of the vars that the test set.
// A project that the harness says has a repository (every project, unless a test sets repository) holds a source, as the config gives one.
func (h *harness) factsWithMutation() func(project string) model.Project {
	return func(project string) model.Project {
		out := model.Project{Name: project}
		if h.facts != nil {
			out = h.facts(project)
		}

		if !h.bare && out.Source == "" && out.Forge == "" && (h.repository == nil || h.repository(project)) {
			out.Source = "/repo"
		}

		if h.announces.Load() && len(out.Notify) == 0 {
			out.Notify = []string{rigNotifyProgram}
		}

		return h.withMutationVar(out)
	}
}

// withMutationVar adds the key mutation_command to the vars of the project when the harness holds a command and the vars hold no such key.
func (h *harness) withMutationVar(out model.Project) model.Project {
	if h.mutation == nil {
		return out
	}

	vars := map[string]any{}
	for key, value := range out.Vars {
		vars[key] = value
	}

	if _, set := vars[mutationKey]; !set {
		words := make([]any, 0, len(h.mutation))
		for _, word := range h.mutation {
			words = append(words, word)
		}

		vars[mutationKey] = words
	}

	out.Vars = vars

	return out
}

const mutationKey = "mutation_command"

// mutationRuns returns the requests of the example rig that ran in the slot class mutation.
func mutationRuns(rig *agentRig) []CommandRequest {
	rig.h.commands.mu.Lock()
	defer rig.h.commands.mu.Unlock()

	var runs []CommandRequest

	for _, request := range rig.h.commands.requests {
		if request.SlotClass == "mutation" {
			runs = append(runs, request)
		}
	}

	return runs
}

// fixPrompts returns the prompts of the fix agents of the example rig.
func fixPrompts(rig *agentRig) []string {
	var prompts []string

	for _, request := range rig.h.agents.requests {
		if strings.Contains(request.Prompt, "The findings to fix.") {
			prompts = append(prompts, request.Prompt)
		}
	}

	return prompts
}

// answerMutationClean is the reply of the rigs that run the example when a test sets none: a command in the slot class mutation prints a whole log of a clean run,
// as the command of the example does, and every other command exits with 0 and prints nothing. A test that needs another log replies with it.
func answerMutationClean(request CommandRequest) (CommandOutput, error) {
	if request.SlotClass == "mutation" {
		return CommandOutput{Stdout: wholeCleanLog}, nil
	}

	return CommandOutput{}, nil
}

// replyInOrder answers the mutation runs of the rig with the given outputs in order, and answers every other command with an empty success.
func replyInOrder(rig *agentRig, outputs ...CommandOutput) {
	next := 0

	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.SlotClass != "mutation" {
			return CommandOutput{}, nil
		}

		out := outputs[min(next, len(outputs)-1)]
		next++

		return out, nil
	}
}

func approveAfter(fixes int) func(int) string {
	return func(review int) string {
		if review <= fixes {
			return "changes"
		}

		return "approve"
	}
}

// gremlinsLog is the noise that a real mutation log holds before the finding lines: the line of a killed mutant as gremlins prints it, a time stamp, and lines of the shape of a location with no prefix.
const gremlinsLog = "Starting the tool\n      KILLED CONDITIONALS_NEGATION at internal/a/a.go:30:4\n12:30:45 text\na:b: c\nx.go:9: not prefixed\nthe tool quotes finding: zzz-midline\n"

func TestReviewFix_ALivedMutantOnAChangedLineIsAFinding(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	replyInOrder(rig,
		CommandOutput{RC: 1, Stdout: gremlinsLog + "finding: internal/a/a.go:12: a mutant lived: ARITHMETIC_BASE\nfinding: internal/b/b.go:7: a mutant lived: CONDITIONALS_NEGATION\nmutation-pr: 2 mutant(s) lived.\n"},
		CommandOutput{Stdout: wholeCleanLog},
	)

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved, "the review approves the fixed head")

	runs := mutationRuns(rig)
	require.Len(t, runs, 2, "the mutation run follows each green gate")
	assert.Equal(t, append(slices.Clone(exampleMutationCommand), "origin/integration"), runs[0].Run, "the command of the project, then the base the change is judged against")
	assert.NotEmpty(t, runs[0].Host, "a slot class needs a host")
	assert.Equal(t, []string{rig.head, rig.head}, []string{runs[0].At, runs[1].At}, "each run is at the commit that its gate tested")

	fixes := fixPrompts(rig)
	require.Len(t, fixes, 1, "the lived mutants send the lane back once")
	assert.Contains(t, fixes[0], "The mutation run failed. Each line is one finding:\n- internal/a/a.go:12: a mutant lived: ARITHMETIC_BASE\n- internal/b/b.go:7: a mutant lived: CONDITIONALS_NEGATION\n", "the two finding lines, in order, with the prefix cut and nothing else")
	assert.NotContains(t, fixes[0], "mutant(s) lived", "the summary line has no prefix")
	assert.NotContains(t, fixes[0], "Starting the tool", "the noise of the host log is no finding when finding lines exist")
	assert.NotContains(t, fixes[0], "KILLED", "a killed mutant that gremlins prints as KILLED TYPE at file:line:col is no finding")
	assert.NotContains(t, fixes[0], "12:30:45", "a line with a time stamp is no finding")
	assert.NotContains(t, fixes[0], "a:b: c", "a line of the shape a:b: c with no prefix is no finding")
	assert.NotContains(t, fixes[0], "x.go:9: not prefixed", "a line of the shape path:line: text with no prefix is no finding")
	assert.NotContains(t, fixes[0], "zzz-midline", "a line that holds the prefix in the middle is no finding: the prefix must start the line")
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "opus"}, rig.models(), "the plan, the implement step, its scoped review, a fix, the scoped review of the fix, then the one full review of the fixed head: no full review judges a head with a lived mutant")
}

func TestReviewFix_AMutationRunThatFailsSendsTheLaneBack(t *testing.T) {
	t.Parallel()

	for name, out := range map[string]CommandOutput{
		"it prints no line":      {RC: 2},
		"it prints a note":       {RC: 1, Stdout: "mutation-pr: no mutant was applied. Check that the diff touches covered Go code.\n"},
		"it prints blank lines":  {RC: 3, Stdout: "\n  \n"},
		"it prints one finding ": {RC: 1, Stdout: "finding: x.go:1: a mutant lived: INCREMENT_DECREMENT\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			replyInOrder(rig, out, CommandOutput{Stdout: wholeCleanLog})

			_, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			require.Len(t, mutationRuns(rig), 2)

			fixes := fixPrompts(rig)
			require.Len(t, fixes, 1, "a failed run is not a pass")

			if line, found := strings.CutPrefix(strings.TrimSpace(out.Stdout), "finding: "); found {
				assert.Contains(t, fixes[0], "- "+line, "the finding is the text after the prefix")
			} else {
				assert.Contains(t, fixes[0], fmt.Sprintf("The mutation command exited with code %d", out.RC), "a failed run with no finding line still names the failure")
				assert.Contains(t, fixes[0], line, "the finding holds what the run printed")
			}
		})
	}
}

func TestReviewFix_AFailedRunWithNoFindingLineGivesOneFindingWithTheLast20LinesOfItsOutput(t *testing.T) {
	t.Parallel()

	var log strings.Builder

	for line := 1; line <= 25; line++ {
		fmt.Fprintf(&log, "note %02d\n", line)
	}

	rig, file := exampleRig(t, func(int) string { return "approve" })
	replyInOrder(rig, CommandOutput{RC: 1, Stdout: log.String()}, CommandOutput{Stdout: wholeCleanLog})

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	fixes := fixPrompts(rig)
	require.Len(t, fixes, 1)
	assert.Contains(t, fixes[0], "This is one finding:\n- The mutation command exited with code 1 and printed no finding.", "the run failed once, so the fix gets one finding")
	assert.Contains(t, fixes[0], "The end of the log:\n  note 06\n", "the 20th line from the end is kept")
	assert.Contains(t, fixes[0], "\n  note 25\n", "the last line is kept")
	assert.NotContains(t, fixes[0], "- note", "a line of the log is no finding of its own")
	assert.NotContains(t, fixes[0], "note 05", "the lines before the last 20 are cut")
	assert.NotContains(t, fixes[0], "note 01", "the lines before the last 20 are cut")
}

func TestReviewFix_ARunWithNoMutationCommandInTheVarsIsRefusedBeforeAnyAgentStarts(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.h.mutation = nil

	_, err := runPipeline(rig.h.engine(t), file)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "vars.mutation_command")
	assert.Contains(t, err.Error(), "project file")
	assert.Empty(t, rig.h.agents.requests, "the refusal comes before the plan agent")
}

func TestReviewFix_AMutationCommandThatIsNotAListOfWordsIsRefused(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]any{"a string": "make mutation-pr", "an empty list": []any{}, "a list with a number": []any{"sh", 3}, "a list with an empty word": []any{"sh", ""}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			rig.h.mutation = nil
			rig.project.Vars[mutationKey] = value

			_, err := runPipeline(rig.h.engine(t), file)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "vars.mutation_command")
			assert.Empty(t, rig.h.agents.requests)
		})
	}
}

func TestReviewFix_ACleanMutationRunLetsTheReviewJudgeTheHead(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, approveAfter(0))
	replyInOrder(rig, CommandOutput{Stdout: "mutation-pr: applied=3 killed=3 lived=0 timed_out=0\nmutation-pr: end count=0 printed=0\n"})

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved, "the review approves the head")
	assert.Len(t, mutationRuns(rig), 1)
	assert.Empty(t, fixPrompts(rig))
	assert.Equal(t, []string{"opus", "sonnet", "opus", "opus"}, rig.models(), "the plan, the implement step, the scoped review and one full review")
}

// stringConstants returns each string that the file writes as a constant, with the plus of two constants folded, so a word that the file builds by concatenation shows whole.
// The value of the constant that the exempt name declares is left out.
func stringConstants(file *ast.File, exempt string) []string {
	var found []string

	ast.Inspect(file, func(node ast.Node) bool {
		if spec, ok := node.(*ast.ValueSpec); ok && len(spec.Names) == 1 && spec.Names[0].Name == exempt {
			return false
		}

		if expr, ok := node.(ast.Expr); ok {
			if text, folded := foldedString(expr); folded {
				found = append(found, text)
			}
		}

		return true
	})

	return found
}

// foldedString returns the text of a string literal, or of constants that are joined by plus, and whether the expression is one.
func foldedString(expr ast.Expr) (string, bool) {
	switch node := expr.(type) {
	case *ast.BasicLit:
		text, err := strconv.Unquote(node.Value)

		return text, node.Kind == token.STRING && err == nil
	case *ast.ParenExpr:
		return foldedString(node.X)
	case *ast.BinaryExpr:
		left, leftOK := foldedString(node.X)
		right, rightOK := foldedString(node.Y)

		return left + right, node.Op == token.ADD && leftOK && rightOK
	}

	return "", false
}

// mutationLogWordsIn returns the strings of the Go source that name the mutation log.
func mutationLogWordsIn(t *testing.T, path, source, exempt string) []string {
	t.Helper()

	file, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
	require.NoError(t, err)

	var named []string

	for _, text := range stringConstants(file, exempt) {
		if strings.Contains(text, "mutation-pr") {
			named = append(named, text)
		}
	}

	return named
}

// engineSources returns the paths of the Go files of the engine and of the commands that are not tests.
func engineSources(t *testing.T) []string {
	t.Helper()

	var paths []string

	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}

			if entry.IsDir() && entry.Name() == "testdata" {
				return filepath.SkipDir
			}

			if !entry.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				paths = append(paths, path)
			}

			return nil
		})
		require.NoError(t, err)
	}

	return paths
}

// mutationModuleFolder is the folder of the mutation module: the one place of the engine that names the mutation log.
const mutationModuleFolder = "../../internal/mutation/"

func TestEngine_NamesTheMutationLogOnlyInTheMutationModule(t *testing.T) {
	t.Parallel()

	paths := engineSources(t)
	assert.Greater(t, len(paths), 100, "the walk reads the Go files of the engine and of the commands")

	for _, path := range paths {
		if strings.HasPrefix(path, mutationModuleFolder) {
			continue
		}

		assert.Empty(t, mutationLogWordsIn(t, path, string(mustRead(t, path)), ""), "%s: only the mutation module names the mutation log: the workflow of the example decides the verdict, and the module reads the four numbers for the step line", path)
	}

	counts := "../../internal/mutation/counts.go"
	assert.NotEmpty(t, mutationLogWordsIn(t, counts, string(mustRead(t, counts)), ""), "control: the module that is left out of the scan names the log")
}

// compositionRoot is the one file outside the mutation module that names it: it builds the module list.
const compositionRoot = "../../cmd/beehest/flow.go"

// graphQLWrites is the file of the GitHub adapter whose GraphQL text needs the keyword mutation: that word names a write call of the forge there, and no mutation run.
const graphQLWrites = "../../internal/forge/github/writes.go"

func TestEngine_NamesNoMutationWordOutsideTheModuleAndTheCompositionRoot(t *testing.T) {
	t.Parallel()

	paths := engineSources(t)
	assert.Greater(t, len(paths), 100, "the walk reads the Go files of the engine and of the commands")

	for _, path := range paths {
		if strings.HasPrefix(path, mutationModuleFolder) || path == compositionRoot || path == graphQLWrites {
			continue
		}

		assert.NotContains(t, strings.ToLower(string(mustRead(t, path))), "mutation", "%s: the engine, its step line and its status print name no mutation concept: the module reads the counts", path)
	}

	assert.Contains(t, strings.ToLower(string(mustRead(t, compositionRoot))), "mutation", "control: the composition root that is left out of the scan names the module")
	assert.Contains(t, strings.ToLower(string(mustRead(t, "../../internal/mutation/module.go"))), "mutation", "control: the module that is left out of the scan names the word")
}

// classDeclarationsIn returns the places where the Go source names the type of a slot class or of its dry answer.
func classDeclarationsIn(t *testing.T, path, source string) []string {
	t.Helper()

	file, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
	require.NoError(t, err)

	var found []string

	ast.Inspect(file, func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok {
			if pkg, isName := selector.X.(*ast.Ident); isName && pkg.Name == "step" && (selector.Sel.Name == "CommandClass" || selector.Sel.Name == "DryAnswer") {
				found = append(found, pkg.Name+"."+selector.Sel.Name)
			}
		}

		return true
	})

	return found
}

func TestStepModule_TheFlowPackageDeclaresNoSlotClass(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	read := 0

	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}

		read++

		assert.Empty(t, classDeclarationsIn(t, name, string(mustRead(t, name))), "%s: the engine names no slot class; the module that owns the step declares its class", name)
	}

	assert.Greater(t, read, 50, "the scan reads the Go files of this package")
	assert.Equal(t, []string{"step.CommandClass", "step.DryAnswer"}, classDeclarationsIn(t, "x.go", `package x; var a = step.Module{Commands: []step.CommandClass{{Class: "c", Dry: step.DryAnswer{}}}}`), "control: the scan sees a declaration")
}

func TestStepModule_AnotherModuleCanOwnTheMutationClassInPlaceOfTheMutationModule(t *testing.T) {
	t.Parallel()

	counts := step.Module{Name: "counts", Commands: []step.CommandClass{{Class: mutation.Class}}}

	_, err := step.NewRegistry([]step.Module{StepModule(), counts})
	require.NoError(t, err, "the flow module owns no class, so a module that owns the mutation class does not clash with it")

	_, err = step.NewRegistry([]step.Module{StepModule(), mutation.StepModule(), counts})
	require.ErrorContains(t, err, `both own the command class "mutation"`, "the class has one owner")
}

func TestEngine_TheScanForTheMutationLogSeesWhatAReaderWouldWrite(t *testing.T) {
	t.Parallel()

	const exempt = "dryLog"

	for _, test := range []struct{ name, source string }{
		{"a plain literal", `package x; var a = "mutation-pr: end"`},
		{"a literal split by concatenation", `package x; var a = "mutation-" + "pr: end"`},
		{"a raw literal", "package x; var a = `mutation-pr: end`"},
		{"a literal inside a call", `package x; func f() bool { return has("mutation-pr: lived ") }`},
		{"a second literal beside the exempt constant", `package x; const dryLog = "mutation-pr: a"; var b = "mutation-pr: end"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.NotEmpty(t, mutationLogWordsIn(t, "x.go", test.source, exempt))
		})
	}

	assert.Empty(t, mutationLogWordsIn(t, "x.go", `package x; const dryLog = "mutation-pr: a" + "\n"`, exempt), "the exempt constant is the one place that may print the log")
	assert.Empty(t, mutationLogWordsIn(t, "x.go", `package x; var a = "mutation" + 1`, exempt), "control: a file with no word of the log gives nothing")
}

func TestBuiltins_NoneIsNamedMutation(t *testing.T) {
	t.Parallel()

	for _, name := range moduleRegistry(t).Names() {
		assert.NotContains(t, strings.ToLower(name), "mutation", "the engine owns no mutation concept: the workflow runs the project's command")
	}
}
