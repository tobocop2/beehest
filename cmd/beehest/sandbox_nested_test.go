package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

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
	require.NoError(t, os.MkdirAll(filepath.Join(r.work, "node_modules/.pnpm/a@1.0.0/node_modules/a/.git/hooks"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(r.work, "node_modules/dep/node_modules/n/.git/hooks"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(r.work, "src"), 0o700))

	req := request()
	req.Sandbox = &model.Sandbox{}

	_, err := r.f.agents.Run(t.Context(), req)
	require.NoError(t, err)

	plan := r.f.spec.Sandbox
	for _, name := range []string{"deep/a/.husky", "one/.githooks", "two/.claude/hooks", "two/.claude/settings.json", "node_modules/dep/.git/hooks", "node_modules/.pnpm/a@1.0.0/node_modules/a/.git/hooks", "node_modules/dep/node_modules/n/.git/hooks"} {
		assert.Contains(t, plan.DenyWrite, filepath.Join(r.work, name), name)
	}

	assert.NotContains(t, plan.DenyWrite, filepath.Join(r.work, "src"), "control: an ordinary folder stays writable")
}

// rooted returns each relative path under the root, in the order given.
func rooted(root string, names ...string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = filepath.Join(root, name)
	}

	return out
}

func TestNestedHooks_ThePackagesNestedInPackagesAreListedAtEveryDepthScopedOrNot(t *testing.T) {
	t.Parallel()

	root := nestedTree(t,
		"node_modules/a/node_modules/b/.git/hooks/", "node_modules/a/node_modules/b/node_modules/c/node_modules/d/.git/hooks/",
		"node_modules/a/node_modules/@s/p/.git/hooks/", "node_modules/@t/q/node_modules/@u/r/.git/hooks/",
		"node_modules/a/node_modules/plain/src/.git/hooks/", "node_modules/a/node_modules/nohooks/.git/objects/",
		"src/node_modules/p/node_modules/q/.git/hooks/",
	)

	want := rooted(root,
		"node_modules/@t/q/node_modules/@u/r/.git/hooks", "node_modules/a/node_modules/@s/p/.git/hooks", "node_modules/a/node_modules/b/.git/hooks",
		"node_modules/a/node_modules/b/node_modules/c/node_modules/d/.git/hooks", "src/node_modules/p/node_modules/q/.git/hooks",
	)

	assert.Equal(t, want, nestedHooks(root), "a package of a dependency folder inside a package is listed; a repository deeper in a package folder is not")
}

func TestNestedHooks_ThePackagesOfThePnpmStoreAreListedIncludingScopedIdsAndPackagesNestedInStorePackages(t *testing.T) {
	t.Parallel()

	root := nestedTree(t,
		"node_modules/.pnpm/a@1.0.0/node_modules/a/.git/hooks/", "node_modules/.pnpm/@s+p@2.0.0/node_modules/@s/p/.git/hooks/",
		"node_modules/.pnpm/a@1.0.0/node_modules/a/node_modules/n/.git/hooks/", "node_modules/.pnpm/lock.yaml",
		"node_modules/.pnpm/node_modules/hoisted/.git/hooks/", "node_modules/.pnpm/b@1.0.0/node_modules/b/src/",
	)

	want := rooted(root,
		"node_modules/.pnpm/@s+p@2.0.0/node_modules/@s/p/.git/hooks", "node_modules/.pnpm/a@1.0.0/node_modules/a/.git/hooks",
		"node_modules/.pnpm/a@1.0.0/node_modules/a/node_modules/n/.git/hooks",
	)

	assert.Equal(t, want, nestedHooks(root), "each store package is listed; a file of the store and the hoist folder are not read")
}

func TestNestedHooks_ALinkBelowTheTopIsNotEnteredAndALinkAtTheTopIsListed(t *testing.T) {
	t.Parallel()

	outside := nestedTree(t, "x/.git/hooks/", "y/.git/hooks/")
	root := nestedTree(t, "node_modules/a/node_modules/", "node_modules/.pnpm/a@1.0.0/node_modules/store/.git/hooks/", "node_modules/@s/", "node_modules/a/node_modules/@t/")
	require.NoError(t, os.Symlink(filepath.Join(outside, "x"), filepath.Join(root, "node_modules/@s/scoped")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "x"), filepath.Join(root, "node_modules/a/node_modules/@t/skipped")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "x"), filepath.Join(root, "node_modules/a/node_modules/linked")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "y"), filepath.Join(root, "node_modules/toplink")))
	require.NoError(t, os.Symlink(filepath.Join(root, "node_modules/.pnpm/a@1.0.0/node_modules/store"), filepath.Join(root, "node_modules/store")))

	want := rooted(root, "node_modules/.pnpm/a@1.0.0/node_modules/store/.git/hooks", "node_modules/@s/scoped/.git/hooks", "node_modules/store/.git/hooks", "node_modules/toplink/.git/hooks")

	assert.Equal(t, want, nestedHooks(root), "the link below the top of a package is left out; the links at the top and the real store folder are listed")
}

func TestNestedHooks_AStoreFolderThatIsALinkIsNotReadAsAStore(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "node_modules/")
	outside := nestedTree(t, "a@1.0.0/node_modules/a/.git/hooks/")
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "node_modules/.pnpm")))

	assert.Empty(t, nestedHooks(root), "a store that is a link is read as one package, and its own repository has no hooks folder")
}

func TestNestedHooks_ALinkLoopInAStorePackageAndAScopeLinkAtTheTopEnd(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "node_modules/.pnpm/a@1.0.0/node_modules/a/.git/hooks/", "node_modules/@loop/")
	require.NoError(t, os.Symlink(root, filepath.Join(root, "node_modules/.pnpm/a@1.0.0/node_modules/self")))
	require.NoError(t, os.Symlink(filepath.Join(root, "node_modules"), filepath.Join(root, "node_modules/.pnpm/a@1.0.0/node_modules/up")))
	require.NoError(t, os.Remove(filepath.Join(root, "node_modules/@loop")))
	require.NoError(t, os.Symlink(root, filepath.Join(root, "node_modules/@loop")))

	assert.Equal(t, rooted(root, "node_modules/.pnpm/a@1.0.0/node_modules/a/.git/hooks"), nestedHooks(root))
}

func TestNestedHooks_AStoreFolderThatCannotBeReadListsNothing(t *testing.T) {
	t.Parallel()

	assert.Empty(t, storeHooks(filepath.Join(t.TempDir(), "missing")), "a store folder that is not there holds no package")
}

// listedWithin returns the nested hooks of the root, and fails the test when the walk does not end within the bound.
func listedWithin(t *testing.T, root string) []string {
	t.Helper()

	done := make(chan []string, 1)

	go func() { done <- nestedHooks(root) }()

	select {
	case got := <-done:
		return got
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the walk does not end: links of the store or of a package lead back to the work folder")

		return nil
	}
}

func TestNestedHooks_StoreLinksToTheWorkFolderDoNotMakeTheWalkBranchWithoutEnd(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "node_modules/.pnpm/real@1.0.0/node_modules/real/.git/hooks/")
	for _, name := range []string{"one", "two", "three"} {
		require.NoError(t, os.Symlink(root, filepath.Join(root, "node_modules/.pnpm", name)))
	}

	assert.Equal(t, rooted(root, "node_modules/.pnpm/real@1.0.0/node_modules/real/.git/hooks"), listedWithin(t, root), "a store link is not entered; the real store package is listed once")
}

func TestNestedHooks_DependencyFolderLinksOfPackagesToTheirOwnDependencyFolderDoNotMakeTheWalkBranchWithoutEnd(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "node_modules/one/", "node_modules/two/", "node_modules/three/", "node_modules/.pnpm/id@1.0.0/node_modules/p/", "node_modules/.pnpm/id@1.0.0/node_modules/p/.git/hooks/")
	for _, name := range []string{"node_modules/one", "node_modules/two", "node_modules/three", "node_modules/.pnpm/id@1.0.0/node_modules/p"} {
		require.NoError(t, os.Symlink(filepath.Join(root, "node_modules"), filepath.Join(root, name, "node_modules")))
	}

	assert.Equal(t, rooted(root, "node_modules/.pnpm/id@1.0.0/node_modules/p/.git/hooks"), listedWithin(t, root), "a dependency folder that is a link is not entered; the real package is listed once")
}

func TestNestedHooks_AStoreFolderInsideAScopeFolderIsNotReadAsAStore(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "node_modules/@s/.pnpm/a@1.0.0/node_modules/a/.git/hooks/")

	assert.Empty(t, nestedHooks(root), "the store folder is only at the top of a dependency folder; below a scope folder it is one package with no hooks folder")
}

func TestNestedHooks_ATopLevelScopeFolderThatIsALinkIsReadThroughTheLink(t *testing.T) {
	t.Parallel()

	outside := nestedTree(t, "pkg/.git/hooks/")
	root := nestedTree(t, "node_modules/")
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "node_modules/@s")))

	assert.Equal(t, rooted(root, "node_modules/@s/pkg/.git/hooks"), nestedHooks(root), "the package of a scope folder that is a link at the top is listed under the link path, which the sandbox denies with its target")
}

func TestNestedHooks_ATopLevelDependencyFolderThatIsALinkIsReadThroughTheLink(t *testing.T) {
	t.Parallel()

	outside := nestedTree(t, "pkg/.git/hooks/")
	root := nestedTree(t, "src/")
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "node_modules")))

	assert.Equal(t, rooted(root, "node_modules/pkg/.git/hooks"), nestedHooks(root), "the package of a dependency folder that is a link at the top is listed under the link path")
}

// hookSites returns the five paths of a folder that the walk lists, relative to the folder.
func hookSites() []string {
	return []string{".husky", ".githooks", ".git/hooks", ".claude/hooks", ".claude/settings.json"}
}

// linkAt makes a link at the site below the folder, and the folder of the link when it is not there.
func linkAt(t *testing.T, folder, site, target string) string {
	t.Helper()

	path := filepath.Join(folder, site)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.Symlink(target, path))

	return path
}

func TestNestedHooks_ALinkThatLoopsIsListed(t *testing.T) {
	t.Parallel()

	for _, site := range hookSites() {
		t.Run("self "+site, func(t *testing.T) {
			t.Parallel()

			root := nestedTree(t, "sub/")
			path := linkAt(t, filepath.Join(root, "sub"), site, filepath.Base(site))

			assert.Equal(t, []string{path}, nestedHooks(root), "a link to itself is listed, so the launch check finds it")
		})

		t.Run("pair "+site, func(t *testing.T) {
			t.Parallel()

			root := nestedTree(t, "sub/")
			path := linkAt(t, filepath.Join(root, "sub"), site, ".b")
			require.NoError(t, os.Symlink(filepath.Base(path), filepath.Join(filepath.Dir(path), ".b")))

			assert.Equal(t, []string{path}, nestedHooks(root), "two links that point at each other are listed")
		})
	}
}

func TestNestedHooks_AClaudeFolderThatLoopsListsItsHooksPath(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "sub/")
	require.NoError(t, os.Symlink(".claude", filepath.Join(root, "sub/.claude")))

	assert.Equal(t, rooted(root, "sub/.claude/hooks"), nestedHooks(root), "a path below a link that loops is listed, so the launch check finds the link")
}

func TestNestedHooks_ALoopInADependencyHooksFolderIsListed(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "node_modules/pkg/.git/", "node_modules/good/.git/hooks/")
	require.NoError(t, os.Symlink("hooks", filepath.Join(root, "node_modules/pkg/.git/hooks")))

	assert.Equal(t, rooted(root, "node_modules/good/.git/hooks", "node_modules/pkg/.git/hooks"), nestedHooks(root), "the loop of one package and the hooks folder of the other package are listed")
}

func TestNestedHooks_ALinkThatDoesNotLoopStaysListedAtEverySite(t *testing.T) {
	t.Parallel()

	shapes := map[string]string{
		"dangling with missing parents":  "missing/deep/er",
		"link to a file":                 "file",
		"link through a file":            "file/x",
		"link into a folder of mode 000": "locked/x",
	}

	for name, target := range shapes {
		for _, site := range hookSites() {
			t.Run(name+" "+site, func(t *testing.T) {
				t.Parallel()

				root := nestedTree(t, "sub/file", "sub/locked/")
				sub := filepath.Join(root, "sub")

				if target == "locked/x" {
					if os.Geteuid() == 0 {
						t.Skip("the root user reads a folder of mode 000, so the link would not fail with EACCES")
					}

					require.NoError(t, os.Chmod(filepath.Join(sub, "locked"), 0)) // an empty folder is removed with the temporary tree whatever its mode
				}

				path := linkAt(t, sub, site, filepath.Join(sub, target))

				assert.Equal(t, []string{path}, nestedHooks(root), "a link of any kind is listed")
			})
		}
	}
}

func TestNestedHooks_ALoopLinkThatIsNotAHookPathChangesNothing(t *testing.T) {
	t.Parallel()

	root := nestedTree(t, "sub/.husky/")
	require.NoError(t, os.Symlink("loop", filepath.Join(root, "sub/loop")))
	require.NoError(t, os.Symlink("../sub", filepath.Join(root, "sub/up")))

	assert.Equal(t, rooted(root, "sub/.husky"), nestedHooks(root), "the walk lists the hook folder and does not enter or list the loop links")
}
