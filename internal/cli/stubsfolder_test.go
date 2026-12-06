package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/stubgen"
)

// staleStub writes a stub that differs from the stubs of the binary into the stubs folder of the rig, and returns its path.
func staleStub(t *testing.T, rig *flowRig) string {
	t.Helper()

	path := filepath.Join(rig.dir, stubgen.FolderName, stubgen.BuiltinsFile)
	writeConfig(t, filepath.Dir(path), filepath.Base(path), "old\n")

	return path
}

// blockedStubsFolder puts a dangling link where the stubs folder belongs, so that no stub can be written, and returns the path of the folder.
func blockedStubsFolder(t *testing.T, rig *flowRig) string {
	t.Helper()

	folder := filepath.Join(rig.dir, stubgen.FolderName)
	require.NoError(t, os.Symlink(filepath.Join(rig.dir, "missing", "target"), folder))

	return folder
}

// binaryStub is the text of the builtins stub that the binary of the rig makes.
func binaryStub(t *testing.T) string {
	t.Helper()

	files, err := stubgen.Render(modules())
	require.NoError(t, err)

	return files[0].Text
}

func TestRun_ReplacesStaleStubsBeforeTheEngineStarts(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	stub := staleStub(t, rig)

	var atEngine string

	rig.onEngine = func(context.Context, flow.Options) error {
		atEngine = readText(t, stub)

		return nil
	}

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 finished\n", stdout)
	assert.Equal(t, binaryStub(t), atEngine, "the stub is replaced before the engine opens")
	assert.FileExists(t, filepath.Join(rig.dir, stubgen.FolderName, filepath.FromSlash(stubgen.JSONFile)))
	assert.NotContains(t, stderr, "not refreshed")
}

func TestRun_AStubsFolderThatCannotBeWrittenWarnsAndTheRunGoesOn(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	folder := blockedStubsFolder(t, rig)

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 finished\n", stdout)
	assert.Contains(t, stderr, "the editor stubs in "+folder+" are not refreshed")
	assert.Equal(t, 1, rig.engines, "the engine opens after the warning")
}

func TestRun_JoiningARunningEngineWritesNoStubs(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	rig.steering.running = true
	stub := staleStub(t, rig)

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 finished\n", stdout)
	assert.Zero(t, rig.engines, "a joined run builds no engine")
	assert.Equal(t, "old\n", readText(t, stub), "a joined run leaves the stub as it is")
	assert.NoFileExists(t, filepath.Join(rig.dir, stubgen.FolderName, filepath.FromSlash(stubgen.JSONFile)))
}

func TestRun_ACommandThatOnlyReadsWritesNoStubs(t *testing.T) {
	t.Parallel()

	rig := newRig(t)

	code, _, stderr := rig.execute(t.Context(), "status")

	require.Equal(t, 0, code, stderr)
	assert.NoDirExists(t, filepath.Join(rig.dir, stubgen.FolderName))
}
