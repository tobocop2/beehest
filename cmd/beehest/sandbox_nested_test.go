package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

// nestedTree makes the files and folders named, relative to a new folder, and returns the folder. A name that ends in / is a folder.
func nestedTree(t *testing.T, names ...string) string {
	t.Helper()

	root := t.TempDir()

	for _, name := range names {
		path := filepath.Join(root, name)
		if name[len(name)-1] == '/' {
			require.NoError(t, os.MkdirAll(path, 0o700))

			continue
		}

		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	}

	return root
}

func TestNestedHooks_ListsEachExistingHookPathBelowTheTopAtEveryDepth(t *testing.T) {
	t.Parallel()

	root := nestedTree(t,
		"deep/a/b/c/.husky/", "one/.githooks/", "one/.git/hooks/", "one/.git/objects/x/.husky/", "two/.claude/hooks/",
		"two/.claude/settings.json", "two/.claude/settings.local.json", "four/a/b/c/.claude/settings.json", "five/.husky",
	)

	got := nestedHooks(root)

	want := []string{"deep/a/b/c/.husky", "five/.husky", "four/a/b/c/.claude/settings.json", "one/.git/hooks", "one/.githooks", "two/.claude/hooks", "two/.claude/settings.json", "two/.claude/settings.local.json"}
	for i := range want {
		want[i] = filepath.Join(root, want[i])
	}

	assert.Equal(t, want, got, "each existing nested path once; nothing inside a .git folder")
}

func TestNestedHooks_LeavesTheTopLevelToTheClosedPathsAndTheOrdinaryFoldersOpen(t *testing.T) {
	t.Parallel()

	root := nestedTree(t,
		".husky/", ".githooks/", ".git/hooks/", ".git/objects/a/.husky/", ".claude/hooks/", ".claude/settings.json",
		"src/a.go", "sub/.claude/state/s.json", "sub/.git", "sub/.claude/settingsx.txt", "sub/nothing/",
	)

	assert.Empty(t, nestedHooks(root), "the top level, a .git file, other .claude files and ordinary folders are not listed")
}

func TestNestedHooks_AMissingWorkFolderListsNothing(t *testing.T) {
	t.Parallel()

	assert.Empty(t, nestedHooks(filepath.Join(t.TempDir(), "missing")))
}

func TestNestedHooks_AMissingWorkFolderNamedLikeAGitFolderListsNothing(t *testing.T) {
	t.Parallel()

	assert.Empty(t, nestedHooks(filepath.Join(t.TempDir(), ".git")), "the walk reports the missing root with no entry, and the name of the root must not be read as a folder")
}

func TestNestedHooks_AFolderThatCannotBeReadIsLeftOutAndTheRestIsListed(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("a folder with mode 0 stays readable for the root user")
	}

	root := nestedTree(t, "closed/a/.husky/", "open/.githooks/")
	require.NoError(t, os.Chmod(filepath.Join(root, "closed"), 0))
	t.Cleanup(func() { require.NoError(t, exectest.ChmodFolder(filepath.Join(root, "closed"), 0o700)) })

	assert.Equal(t, []string{filepath.Join(root, "open/.githooks")}, nestedHooks(root))
}

func TestNestedHooks_AClaudePathThatIsAFileHoldsNoSettingsAndTheRestIsListed(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "sub/.claude", "open/.githooks/")

	assert.Empty(t, settingsIn(filepath.Join(root, "sub/.claude")), "a path that is not a folder cannot be read, and holds no listed file")
	assert.Equal(t, []string{filepath.Join(root, "open/.githooks")}, nestedHooks(root))
}

func TestNestedHooks_AGlobCharacterInTheFolderNameChangesNothing(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "b[x/.claude/settings.json", "a[1]/.claude/settings.json", "a1/.claude/settings.json", "a1/.claude/other.json")

	want := []string{"a1/.claude/settings.json", "a[1]/.claude/settings.json", "b[x/.claude/settings.json"}
	for i := range want {
		want[i] = filepath.Join(root, want[i])
	}

	assert.Equal(t, want, nestedHooks(root), "each settings file is listed once under its own folder, whatever the folder name holds")
}

func TestNestedHooks_ADependencyFolderIsNotEntered(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "node_modules/pkg/.husky/", "node_modules/pkg/.claude/settings.json", "app/node_modules/x/.githooks/", "app/.husky/")

	assert.Equal(t, []string{filepath.Join(root, "app/.husky")}, nestedHooks(root))
}

func TestNestedHooks_TheHooksOfAGitDependencyAreListedAtEveryDepthOfTheDependencyFolder(t *testing.T) {
	t.Parallel()

	root := nestedTree(t,
		"node_modules/dep/.git/hooks/", "node_modules/@scope/pkg/.git/hooks/", "app/node_modules/dep/.git/hooks/", "app/.husky/",
		"node_modules/plain/src/a.go", "node_modules/gitfile/.git", "node_modules/deep/src/.git/hooks/", "node_modules/@scope/@inner/pkg/.git/hooks/",
		"node_modules/.bin/tool", "node_modules/nohooks/.git/objects/", "node_modules/@s/.git/hooks/",
	)

	want := []string{"app/.husky", "app/node_modules/dep/.git/hooks", "node_modules/@scope/pkg/.git/hooks", "node_modules/dep/.git/hooks"}
	for i := range want {
		want[i] = filepath.Join(root, want[i])
	}

	assert.Equal(t, want, nestedHooks(root), "the hooks folder of each package repository, at the top or below it; no package, scope of a scope or repository deeper in a package is read")
}

func TestNestedHooks_ADependencyFolderThatIsAFileOrIsNotThereListsNothing(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "node_modules", "other/node_modules", "zeta/.husky/")

	assert.Equal(t, []string{filepath.Join(root, "zeta/.husky")}, nestedHooks(root), "a dependency path that is a file holds nothing, and the folders after it are still walked")
	assert.Empty(t, packageHooks(filepath.Join(root, "missing"), true), "a dependency folder that is not there holds nothing")
}

func TestNestedHooks_ALinkThatLoopsThroughScopeFoldersEnds(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "node_modules/@a/pkg/.git/hooks/")
	require.NoError(t, os.Symlink(filepath.Join(root, "node_modules/@a"), filepath.Join(root, "node_modules/@a/@loop")))

	assert.Equal(t, []string{filepath.Join(root, "node_modules/@a/pkg/.git/hooks")}, nestedHooks(root))
}

func TestNestedHooks_ADanglingLinkNamedAsAHookIsListed(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "sub/")
	require.NoError(t, os.Symlink("missing-inside", filepath.Join(root, "sub/.husky")))

	assert.Equal(t, []string{filepath.Join(root, "sub/.husky")}, nestedHooks(root), "a link with no target is listed; bubblewrap starts the step and denies a write through it (measured on the build host)")
}

func TestSandboxPlan_TheNestedHookPathsThatExistAtLaunchAreDeniedForWriteAsExactPaths(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)

	require.NoError(t, os.MkdirAll(filepath.Join(r.work, "deep/a/.husky"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(r.work, "one/.githooks"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(r.work, "two/.claude/hooks"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(r.work, "two/.claude/settings.json"), []byte("{}"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(r.work, "node_modules/dep/.git/hooks"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(r.work, "src"), 0o700))

	req := request()
	req.Sandbox = &model.Sandbox{}

	_, err := r.f.agents.Run(t.Context(), req)
	require.NoError(t, err)

	plan := r.f.spec.Sandbox
	for _, name := range []string{"deep/a/.husky", "one/.githooks", "two/.claude/hooks", "two/.claude/settings.json", "node_modules/dep/.git/hooks"} {
		assert.Contains(t, plan.DenyWrite, filepath.Join(r.work, name), name)
	}

	assert.NotContains(t, plan.DenyWrite, filepath.Join(r.work, "src"), "control: an ordinary folder stays writable")
}
