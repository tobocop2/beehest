package cli_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

// goldenStubs is the checked-in copy of the stubs. Update it with `beehest workflow stubs --out internal/stubgen/testdata`.
const goldenStubs = "../stubgen/testdata"

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("the output is closed") }

func runStubs(t *testing.T, modules []step.Module, stdout *bytes.Buffer, args ...string) (int, string) {
	t.Helper()

	var stderr bytes.Buffer

	code := cli.Execute(context.Background(), append([]string{"workflow", "stubs"}, args...), cli.BuildInfo{Modules: modules, Registry: registry(), Version: "x"}, map[string]string{}, stdout, &stderr)

	return code, stderr.String()
}

func TestWorkflowStubs_WritesTheStubsOfTheBinaryAndTheyEqualTheGoldenCopy(t *testing.T) {
	t.Parallel()

	out := filepath.Join(t.TempDir(), "stubs")
	var stdout bytes.Buffer

	code, stderr := runStubs(t, modules(), &stdout, "--out", out)

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, filepath.Join(out, "beehest.py")+"\n"+filepath.Join(out, "json", "__init__.py")+"\n", stdout.String())

	for _, name := range []string{"beehest.py", filepath.Join("json", "__init__.py")} {
		want, err := os.ReadFile(filepath.Join(goldenStubs, name)) //nolint:gosec // a test reads a file below the golden folder
		require.NoError(t, err)
		got, err := os.ReadFile(filepath.Join(out, name)) //nolint:gosec // a test reads a file below its own temporary folder
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), "%s differs from the golden copy", name)
	}
}

func TestWorkflowStubs_TheGoldenCopyHoldsAResultClassWithTheRegistryFieldsOfEachBuiltinThatHasFields(t *testing.T) {
	t.Parallel()

	golden, err := os.ReadFile(filepath.Join(goldenStubs, "beehest.py"))
	require.NoError(t, err)

	checked := 0

	for _, module := range modules() {
		for _, builtin := range module.Builtins {
			if len(builtin.Results) == 0 {
				assert.Contains(t, string(golden), "def "+builtin.Name+"(", builtin.Name)

				continue
			}

			returned := regexp.MustCompile(`(?m)^def ` + regexp.QuoteMeta(builtin.Name) + `\(.*\) -> (\w+):$`).FindStringSubmatch(string(golden))
			require.NotNil(t, returned, "%s: the golden def has no return class", builtin.Name)

			var fields strings.Builder

			fields.WriteString("class " + returned[1] + ":\n    \"\"\"The fields of the result of " + builtin.Name + ".\"\"\"\n\n")

			lists := workflow.ListFields(builtin.Name)

			for _, field := range builtin.Results {
				typed := field
				if slices.Contains(lists, field) {
					typed += ": list"
				}

				fields.WriteString("    " + typed + " = None\n")
			}

			assert.Contains(t, string(golden), fields.String()+"\n\ndef "+builtin.Name+"(", "%s: the golden class differs from the registry", builtin.Name)

			checked++
		}
	}

	assert.Positive(t, checked)
}

func TestWorkflowStubs_RefusesACallWithNoOutFolder(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer

	code, stderr := runStubs(t, modules(), &stdout)

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "out")
	assert.Empty(t, stdout.String())
}

func TestWorkflowStubs_RefusesAnArgument(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer

	code, _ := runStubs(t, modules(), &stdout, "--out", t.TempDir(), "extra")

	assert.NotEqual(t, 0, code)
	assert.Empty(t, stdout.String())
}

func TestWorkflowStubs_FailsForTwoModulesThatNameOneBuiltin(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	clash := []step.Module{{Name: "one", Builtins: []step.Builtin{{Name: "x"}}}, {Name: "two", Builtins: []step.Builtin{{Name: "x"}}}}

	code, stderr := runStubs(t, clash, &stdout, "--out", t.TempDir())

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "the step modules are invalid")
}

func TestWorkflowStubs_FailsWhenTheOutFolderIsAFile(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	var stdout bytes.Buffer

	code, stderr := runStubs(t, modules(), &stdout, "--out", file)

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "make the folder of")
}

func TestWorkflowStubs_FailsWhenTheOutputCannotBeWritten(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"workflow", "stubs", "--out", t.TempDir()}, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x"}, map[string]string{}, failingWriter{}, &stderr)

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "the output is closed")
}
