package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfinePlan_TheModuleCacheIsReadableWhenThePlanNamesOneAndClosedWhenItDoesNot(t *testing.T) {
	t.Parallel()

	cache := filepath.Join(t.TempDir(), "gomodcache")
	spec := Spec{Sandbox: &SandboxPlan{Work: "/work"}, ConfigFolder: "/login"}

	assert.NotContains(t, confinePlan(spec, "/bin/cli", "/run").Read, cache, "a plan with no module cache opens none")

	spec.Sandbox.ModuleCache = cache

	assert.Contains(t, confinePlan(spec, "/bin/cli", "/run").Read, cache, "a plan with a module cache lets the CLI read it")
	assert.NotContains(t, confinePlan(spec, "/bin/cli", "/run").Write, cache, "the module cache stays read only")
}

func TestProgramFolders_AProgramThatDoesNotResolveStillGivesItsOwnFolderOnce(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"/no/such/folder"}, programFolders("/no/such/folder/cli"))
}

func TestProgramFolders_ALinkGivesTheFolderOfTheLinkAndTheFolderOfItsTarget(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	target, link := filepath.Join(root, "real", "cli"), filepath.Join(root, "bin", "cli")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o700))
	require.NoError(t, os.WriteFile(target, nil, 0o600))
	require.NoError(t, os.Symlink(target, link))

	assert.Equal(t, []string{filepath.Dir(link), filepath.Dir(target)}, programFolders(link))
}

func TestCopyLogin_CopiesEachFileWithItsFolderAndReportsTheFirstFileThatFails(t *testing.T) {
	t.Parallel()

	shared := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(shared, "opencode"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(shared, "opencode", "auth.json"), []byte("key"), 0o600))

	login := filepath.Join(t.TempDir(), "login")
	require.NoError(t, copyLogin(login, shared, []string{"opencode/auth.json"}))

	raw, err := os.ReadFile(filepath.Join(login, "opencode", "auth.json")) //nolint:gosec // a file of the test folder
	require.NoError(t, err)
	assert.Equal(t, "key", string(raw))

	info, err := os.Stat(filepath.Join(login, "opencode", "auth.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	require.ErrorContains(t, copyLogin(login, shared, []string{"opencode/missing.json"}), "copy opencode/missing.json")

	blocked := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(blocked, "opencode", "auth.json"), 0o700))
	require.ErrorContains(t, copyLogin(blocked, shared, []string{"opencode/auth.json"}), "copy opencode/auth.json", "a target that is a folder")

	parentIsFile := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(parentIsFile, "opencode"), nil, 0o600))
	require.ErrorContains(t, copyLogin(parentIsFile, shared, []string{"opencode/auth.json"}), "copy opencode/auth.json", "a parent that is a file")
}
