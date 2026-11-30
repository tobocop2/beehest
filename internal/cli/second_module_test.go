package cli_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/step"
)

const polishFile = `def main(item):
    polish(shade = "red")
`

// withPolish is the step modules of the binary and a second module whose builtin polish the flow module does not know.
func withPolish() []step.Module {
	return append(modules(), step.Module{Name: "extra", Builtins: []step.Builtin{{Name: "polish"}}})
}

func TestCheckWorkflow_AcceptsABuiltinOfASecondStepModuleThatTheBinaryPasses(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", polishFile)

	file := filepath.Join(dir, "workflow.star")

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "workflow", file}, cli.BuildInfo{Modules: withPolish(), Registry: registry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	assert.Equal(t, 0, code, stderr.String())
	assert.Empty(t, stderr.String())

	stderr.Reset()

	code = cli.Execute(context.Background(), []string{"check", "workflow", file}, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	assert.NotZero(t, code, "the same file is refused when the binary passes the flow module alone")
	assert.Contains(t, stderr.String(), "polish")
}

func TestRun_AcceptsABuiltinOfASecondStepModuleThatTheBinaryPasses(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	writeConfig(t, filepath.Dir(rig.file), "flow.star", polishFile)

	var stdout, stderr bytes.Buffer

	args := []string{"run", "12", "--workflow", rig.file, "--config", rig.dir}
	code := cli.Execute(t.Context(), args, cli.BuildInfo{Modules: withPolish(), Registry: registry(), Version: "v9", Flow: rig.factory()}, rig.env, &stdout, &stderr)

	require.Equal(t, 0, code, stderr.String())
	assert.Equal(t, 1, rig.engines, "the run starts the engine")

	stderr.Reset()

	code = cli.Execute(t.Context(), args, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "v9", Flow: rig.factory()}, rig.env, &stdout, &stderr)

	assert.NotZero(t, code, "the same file is refused when the binary passes the flow module alone")
	assert.Contains(t, stderr.String(), "polish")
	assert.Equal(t, 1, rig.engines, "the refused run starts no engine")
}

// withCallablePolish is the step modules of the binary and a second module whose builtin polish returns a value, so that a dry run can call it.
func withCallablePolish() []step.Module {
	polish := step.Builtin{Name: "polish", Call: func(step.Call, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
		return starlark.String("polished"), nil
	}}

	return append(modules(), step.Module{Name: "extra", Builtins: []step.Builtin{polish}})
}

func TestCheckWorkflowDryRun_RunsAFileThatCallsABuiltinOfASecondStepModuleThatTheBinaryPasses(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", polishFile)

	file := filepath.Join(dir, "workflow.star")
	args := []string{"check", "workflow", "--dry-run", "--item", "12", file}

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), args, cli.BuildInfo{Modules: withCallablePolish(), Registry: registry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	assert.Equal(t, 0, code, stdout.String()+stderr.String())

	stdout.Reset()
	stderr.Reset()

	code = cli.Execute(context.Background(), args, cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x"}, map[string]string{}, &stdout, &stderr)

	assert.NotZero(t, code, "the same file is refused when the binary passes the flow module alone")
	assert.Contains(t, stderr.String()+stdout.String(), "polish")
}
