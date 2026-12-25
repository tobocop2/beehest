package worktree_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// readsRig is a repository in a work folder, a home folder, and a global git config that GIT_CONFIG_GLOBAL names.
type readsRig struct {
	work   string
	home   string
	global string
}

func newReadsRig(t *testing.T) readsRig {
	t.Helper()

	root := t.TempDir()
	r := readsRig{work: filepath.Join(root, "work"), home: filepath.Join(root, "home"), global: filepath.Join(root, "gitconfig")}

	require.NoError(t, os.MkdirAll(r.work, 0o700))
	git(t, r.work, "init", "-q", "-b", "main")
	t.Setenv("GIT_CONFIG_GLOBAL", r.global)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	return r
}

// set writes a setting of the global git config.
func (r readsRig) set(t *testing.T, key, value string) {
	t.Helper()

	git(t, r.work, "config", "--file", r.global, key, value)
}

func TestGitIdentity_ReadsTheNameAndTheEmailThatGitHoldsAndTrimsThem(t *testing.T) { //nolint:paralleltest // t.Setenv names the global git config
	r := newReadsRig(t)

	assert.Equal(t, agent.GitIdentity{}, worktree.GitIdentity(t.Context(), gitexec.New(r.work, 0)), "git holds none")

	r.set(t, "user.name", "Ada Lovelace")
	assert.Equal(t, agent.GitIdentity{Name: "Ada Lovelace"}, worktree.GitIdentity(t.Context(), gitexec.New(r.work, 0)), "the email stays empty when git holds none")

	r.set(t, "user.email", "ada@example.test")
	assert.Equal(t, agent.GitIdentity{Name: "Ada Lovelace", Email: "ada@example.test"}, worktree.GitIdentity(t.Context(), gitexec.New(r.work, 0)))
}

func TestGitIdentity_AConfigThatGitCannotReadIsAnErrorAndNotAnUnsetValue(t *testing.T) {
	r := newReadsRig(t)
	broken := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(broken, []byte("[user\n"), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", broken)

	identity := worktree.GitIdentity(t.Context(), gitexec.New(r.work, 0))

	require.ErrorContains(t, identity.Err, "cannot read user.name of the clone: git config ended with code")
	assert.Empty(t, identity.Name)
}

func TestHooksPath_ReadsTheFolderThatCoreHooksPathNames(t *testing.T) { //nolint:paralleltest // t.Setenv names the global git config
	r := newReadsRig(t)

	hooks := func() string {
		path, err := worktree.HooksPath(t.Context(), gitexec.New(r.work, 0), r.work, r.home)
		require.NoError(t, err)

		return path
	}

	assert.Empty(t, hooks(), "not set")

	r.set(t, "core.hooksPath", "")
	assert.Empty(t, hooks(), "set empty")

	r.set(t, "core.hooksPath", "tools/hooks")
	assert.Equal(t, filepath.Join(r.work, "tools", "hooks"), hooks())

	r.set(t, "core.hooksPath", "~/shared-hooks")
	assert.Equal(t, filepath.Join(r.home, "shared-hooks"), hooks())

	r.set(t, "core.hooksPath", "/opt/hooks")
	assert.Equal(t, "/opt/hooks", hooks())

	r.set(t, model.GitHooksKey, model.GitHooksValue)
	assert.Empty(t, hooks(), "the empty place holds no hook, so it is no folder to close")
}

func TestHooksPath_RefusesAFolderWhoseGitConfigCannotBeRead(t *testing.T) {
	t.Parallel()

	_, err := worktree.HooksPath(t.Context(), gitexec.NewRepositories(t.TempDir(), gitexectest.Guard()).Runner(filepath.Join(t.TempDir(), "unknown"), 0), "/work", "/home")

	require.Error(t, err, "a folder that no clone knows has no readable config, so no plan can deny its hooks")
}

func TestClosedPaths_ListsTheClosedNamesOfTheWorkFolderAndAddsTheHooksFolderOnlyWhenOneIsSet(t *testing.T) { //nolint:paralleltest // t.Setenv names the global git config
	r := newReadsRig(t)

	var names []string
	for _, name := range model.ClosedNames() {
		names = append(names, filepath.Join(r.work, name))
	}

	closed, err := worktree.ClosedPaths(t.Context(), gitexec.New(r.work, 0), r.work, r.home)
	require.NoError(t, err)
	assert.Equal(t, names, closed, "no hooks folder is set")

	r.set(t, "core.hooksPath", "ci/hooks")

	closed, err = worktree.ClosedPaths(t.Context(), gitexec.New(r.work, 0), r.work, r.home)
	require.NoError(t, err)
	assert.Equal(t, append(names, filepath.Join(r.work, "ci", "hooks")), closed)
}

func TestClosedPaths_FailsWhenTheHooksFolderCannotBeRead(t *testing.T) {
	t.Parallel()

	_, err := worktree.ClosedPaths(t.Context(), gitexec.NewRepositories(t.TempDir(), gitexectest.Guard()).Runner(filepath.Join(t.TempDir(), "unknown"), 0), "/work", "/home")

	require.Error(t, err)
}
