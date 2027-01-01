package remediation_test

import (
	"flag"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPrompts_FillWithABadReviewSkill is the child of the test below: it does nothing unless the parent passed a skill name after "--".
func TestPrompts_FillWithABadReviewSkill(t *testing.T) {
	t.Parallel()

	args := flag.Args()
	if len(args) == 0 {
		t.Skip("helper for the test of the skill check of the fill")
	}

	bad := args[0]

	data := promptData(facts())

	vars, isVars := data["facts"].(map[string]any)["vars"].(map[string]any)
	require.True(t, isVars)

	vars["review_skill"] = bad

	fillPrompt(t, implement, data)
}

// TestPrompts_AFillThroughTheEngineRefusesASkillNameThatIsNoFolderName runs the fill of a prompt with a skill name that is a path. The fill of the
// engine refuses the name, so the helper fails with its message. A private copy of the fill that renders the plain name lets the helper pass.
func TestPrompts_AFillThroughTheEngineRefusesASkillNameThatIsNoFolderName(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"a/b", "..", "../x"} {
		t.Run(bad, func(t *testing.T) {
			t.Parallel()

			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPrompts_FillWithABadReviewSkill$", "-test.count=1", "--", bad) //nolint:gosec // the test starts its own binary

			out, err := cmd.CombinedOutput()

			require.Error(t, err, "the fill of prompts/implement.md accepts the skill name %s:\n%s", strconv.Quote(bad), out)
			assert.Contains(t, string(out), "is not the name of a skill", "the fill refuses the skill name %s with another message", strconv.Quote(bad))
		})
	}
}

// TestPrompts_NoTestFileOfTheExampleHoldsATemplateSetupOfItsOwn reads the imports of the test files: a test that parses a prompt itself reads another
// text than a run gets, so every fill goes through the helper of the engine.
func TestPrompts_NoTestFileOfTheExampleHoldsATemplateSetupOfItsOwn(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob(filepath.Join("..", "..", "exampletest", "remediation", "*_test.go"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		require.NoError(t, err, file)

		for _, spec := range parsed.Imports {
			assert.NotEqual(t, `"text/template"`, spec.Path.Value, "%s fills a prompt with a template of its own: use fillPrompt", file)
		}
	}
}
