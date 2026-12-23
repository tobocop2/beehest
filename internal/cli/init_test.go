package cli_test

import (
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/stubgen"
)

const (
	initWorkflow = "workflow.star"
	initProject  = "projects/work.star"
)

var initPrompts = []string{"prompts/plan.md", "prompts/implement.md", "prompts/review.md", "prompts/fix.md"}

// git runs git in dir and fails the test when git fails.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // the test runs git with its own arguments
	cmd.Dir = dir

	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

// commit makes an empty commit, so that HEAD can be detached and a worktree can be added.
func commit(t *testing.T, dir string) {
	t.Helper()

	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "first")
}

// initRepo makes a git repository in a folder named work, on the branch, and makes it the current folder.
func initRepo(t *testing.T, branch string, initArgs ...string) string {
	t.Helper()

	repo := filepath.Join(t.TempDir(), "work")
	require.NoError(t, os.MkdirAll(repo, 0o700))
	git(t, repo, append(append([]string{"init", "-q"}, initArgs...), "-b", branch)...)
	t.Chdir(repo)

	return repo
}

// runInit runs init with claude on PATH and "make check" as the named gate, unless the call gives a PATH or a gate.
func runInit(t *testing.T, env map[string]string, args ...string) (int, string, string) {
	t.Helper()

	if !slices.Contains(args, "--gate") {
		args = append(slices.Clone(args), "--gate", "make check")
	}

	env = maps.Clone(env)
	if env["PATH"] == "" {
		env["PATH"] = agentPath(t, "claude")
	}

	return runInitRaw(t, env, args...)
}

func runInitRaw(t *testing.T, env map[string]string, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), append([]string{"init"}, args...), cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "x", Agents: testAgents()}, env, &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

// filesBelow lists the files below dir, as paths relative to dir, without the git folder.
func filesBelow(t *testing.T, dir string) []string {
	t.Helper()

	var found []string

	require.NoError(t, filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, relErr := filepath.Rel(dir, path)
		if entry.IsDir() && rel == ".git" {
			return filepath.SkipDir
		}

		if !entry.IsDir() {
			found = append(found, rel)
		}

		return relErr
	}))
	sort.Strings(found)

	return found
}

func readText(t *testing.T, path string) string {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // a test reads a file below its own temporary folder
	require.NoError(t, err)

	return string(text)
}

func TestInit_WritesTheProjectFileIntoBeehestConfigAndNowhereElse(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	confDir := filepath.Join(t.TempDir(), "conf")
	repo := initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{"BEEHEST_CONFIG": confDir})

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, configFiles(), filesBelow(t, confDir))
	assert.Empty(t, filesBelow(t, home), "init writes nothing below the home folder")

	wantRepo := append([]string{initWorkflow}, initPrompts...)
	sort.Strings(wantRepo)
	assert.Equal(t, wantRepo, filesBelow(t, repo))
}

func TestInit_TheProjectFileIsAcceptedByCheckConfig(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	writeConfig(t, confDir, "runners.star", validRunners)
	initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)
	require.Equal(t, 0, code, stderr)

	code, stdout, stderr := runCheckConfig(t, map[string]string{}, "--config", confDir)

	require.Equal(t, 0, code, stdout+stderr)
}

func TestInit_WritesTheWorkflowAndPromptsIntoTheRepository(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	template, err := filepath.Abs("initfiles")
	require.NoError(t, err)

	repo := initRepo(t, "main")

	code, stdout, stderr := runInit(t, map[string]string{}, "--config", t.TempDir())

	require.Equal(t, 0, code, stderr)

	for _, file := range append([]string{initWorkflow}, initPrompts...) {
		assert.Equal(t, readText(t, filepath.Join(template, file)), readText(t, filepath.Join(repo, file)), file)
		assert.Contains(t, stdout, file)
	}

	assert.Contains(t, stdout, `The gate is "make check"`, "the output names the gate")
}

func TestInit_TheFilesAndFoldersAreOnlyForTheUser(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := filepath.Join(t.TempDir(), "conf")
	repo := initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)
	require.Equal(t, 0, code, stderr)

	for path, want := range map[string]os.FileMode{
		confDir:                                  0o700,
		filepath.Join(confDir, "projects"):       0o700,
		filepath.Join(confDir, initProject):      0o600,
		filepath.Join(repo, "prompts"):           0o700,
		filepath.Join(repo, initWorkflow):        0o600,
		filepath.Join(repo, "prompts", "fix.md"): 0o600,
	} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, want, info.Mode().Perm(), path)
	}
}

func TestInit_RunFindsTheWrittenWorkflowWithNoFlag(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	rig := newRig(t)
	rig.useFile = false
	rig.dir = t.TempDir()
	writeConfig(t, rig.dir, "runners.star", validRunners)
	initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{}, "--config", rig.dir)
	require.Equal(t, 0, code, stderr)

	code, stdout, stderr := rig.execute(t.Context(), "run", "12")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "item 12 finished\n", stdout)
	assert.Equal(t, []string{"12@work workflow.star"}, rig.runner.files)
}

func TestInit_RefusesWhenAnyTargetExistsAndWritesNothing(t *testing.T) { //nolint:paralleltest // the subtests change the folder of the process
	targets := append([]string{initProject, initWorkflow}, initPrompts...)

	for _, target := range targets { //nolint:paralleltest // the subtests change the folder of the process
		t.Run(target, func(t *testing.T) {
			confDir := t.TempDir()
			repo := initRepo(t, "main")
			path := filepath.Join(repo, target)

			if target == initProject {
				path = filepath.Join(confDir, target)
			}

			writeConfig(t, filepath.Dir(path), filepath.Base(path), "mine\n")
			before := append(filesBelow(t, confDir), filesBelow(t, repo)...)

			code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

			require.NotEqual(t, 0, code)
			assert.Contains(t, stderr, path)
			assert.Contains(t, stderr, "no file was written")
			assert.Equal(t, before, append(filesBelow(t, confDir), filesBelow(t, repo)...))
			assert.Equal(t, "mine\n", readText(t, path))
		})
	}
}

func TestInit_ALinkAtATargetIsAFileAlsoWhenItDanglesAndNothingIsWritten(t *testing.T) { //nolint:paralleltest // the subtests change the folder of the process
	for name, target := range map[string]string{"the_workflow": initWorkflow, "the_project_file": initProject} { //nolint:paralleltest // the subtests change the folder of the process
		t.Run(name, func(t *testing.T) {
			confDir := t.TempDir()
			repo := initRepo(t, "main")
			outside := filepath.Join(t.TempDir(), "outside")

			path := filepath.Join(repo, target)
			if target == initProject {
				path = filepath.Join(confDir, target)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			}

			require.NoError(t, os.Symlink(outside, path))

			code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

			require.NotEqual(t, 0, code)
			assert.Contains(t, stderr, "no file was written")
			assert.NoFileExists(t, outside)
			assert.NoDirExists(t, filepath.Join(repo, "prompts"))

			if target == initWorkflow {
				assert.NoDirExists(t, filepath.Join(confDir, "projects"), "the config folder got no file")
			}
		})
	}
}

func TestInit_NamesEveryExistingTarget(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := initRepo(t, "main")
	writeConfig(t, repo, initWorkflow, "a\n")
	writeConfig(t, repo, initPrompts[0], "b\n")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, filepath.Join(repo, initWorkflow))
	assert.Contains(t, stderr, filepath.Join(repo, initPrompts[0]))
}

func TestInit_RefusesAFolderThatIsNotARepository(t *testing.T) {
	confDir := t.TempDir()
	dir := t.TempDir()
	t.Chdir(dir)

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "run beehest init in the top folder of a git repository")
	assert.Empty(t, filesBelow(t, confDir))
	assert.Empty(t, filesBelow(t, dir))
}

func TestInit_AWorktreeCountsAsARepositoryAndGivesItsBranch(t *testing.T) {
	confDir := t.TempDir()
	mainRepo := initRepo(t, "main")
	commit(t, mainRepo)

	worktree := filepath.Join(t.TempDir(), "work")
	git(t, mainRepo, "worktree", "add", "-q", "-b", "side", worktree)
	t.Chdir(worktree)

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, readText(t, filepath.Join(confDir, initProject)), `base_branch = "side"`)
}

func TestInit_AnEmptyDotGitFolderIsNotARepository(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "work")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o700))
	t.Chdir(repo)

	code, _, stderr := runInit(t, map[string]string{}, "--config", t.TempDir())

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "top folder of a git repository")
}

func TestInit_AFolderInsideARepositoryIsRefusedAlsoWithAnEmptyDotGitFolder(t *testing.T) {
	confDir := t.TempDir()
	outer := initRepo(t, "main")
	inner := filepath.Join(outer, "inner")
	require.NoError(t, os.MkdirAll(filepath.Join(inner, ".git"), 0o700))
	t.Chdir(inner)

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "top folder of a git repository")
	assert.Empty(t, filesBelow(t, confDir))
	assert.Empty(t, filesBelow(t, inner))
}

// assertRefusedAndNothingWritten asserts that init refused the folder as no top folder of a repository and wrote no file of its own.
func assertRefusedAndNothingWritten(t *testing.T, code int, stderr, confDir, dir string) {
	t.Helper()

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "top folder of a git repository")
	assert.Empty(t, filesBelow(t, confDir))
	assert.NoFileExists(t, filepath.Join(dir, initWorkflow))
	assert.NoDirExists(t, filepath.Join(dir, "prompts"))
}

func TestInit_ABareRepositoryIsRefusedAndNothingIsWritten(t *testing.T) {
	confDir := t.TempDir()
	bare := filepath.Join(t.TempDir(), "work.git")
	git(t, t.TempDir(), "init", "-q", "--bare", bare)
	t.Chdir(bare)

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	assertRefusedAndNothingWritten(t, code, stderr, confDir, bare)
}

func TestInit_TheInsideOfADotGitFolderIsRefusedAndNothingIsWritten(t *testing.T) {
	confDir := t.TempDir()
	gitDir := filepath.Join(initRepo(t, "main"), ".git")
	t.Chdir(gitDir)

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir, "--name", "work")

	assertRefusedAndNothingWritten(t, code, stderr, confDir, gitDir)
}

func TestInit_WithNoGitOnPathSaysThatGitWasNotFound(t *testing.T) {
	confDir := t.TempDir()
	initRepo(t, "main")
	t.Setenv("PATH", t.TempDir())

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "git was not found")
	assert.Empty(t, filesBelow(t, confDir))
}

func TestInit_AHeadThatPointsToARemoteBranchIsRefusedAndNamesTheFlag(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := initRepo(t, "main")
	git(t, repo, "symbolic-ref", "HEAD", "refs/remotes/o/x")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "--base-branch")
	assert.Empty(t, filesBelow(t, confDir))
}

// skipWithoutReftable skips the test when the git on PATH cannot make a reftable repository. The ref storage is a feature of git 2.45 and later.
// The code that the test covers, git symbolic-ref, is the same on every git, and the other tests of the base branch cover it on an older git.
func skipWithoutReftable(t *testing.T) {
	t.Helper()

	probe := exec.CommandContext(t.Context(), "git", "init", "-q", "--ref-format=reftable", t.TempDir()) //nolint:gosec // the test runs git with its own arguments

	if out, err := probe.CombinedOutput(); err != nil {
		version, _ := exec.CommandContext(t.Context(), "git", "--version").Output() //nolint:errcheck // the version is only for the message

		t.Skipf("this git cannot make a reftable repository (%s): %s", strings.TrimSpace(string(version)), strings.TrimSpace(string(out)))
	}
}

func TestInit_AReftableRepositoryGivesItsBranch(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	skipWithoutReftable(t)

	confDir := t.TempDir()
	initRepo(t, "trunk", "--ref-format=reftable")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, readText(t, filepath.Join(confDir, initProject)), `base_branch = "trunk"`)
}

func TestInit_ConfigFlagWinsOverTheVariable(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	flagDir := filepath.Join(t.TempDir(), "flag")
	variableDir := filepath.Join(t.TempDir(), "variable")
	initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{"BEEHEST_CONFIG": variableDir}, "--config", flagDir)

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, configFiles(), filesBelow(t, flagDir))
	assert.NoDirExists(t, variableDir)
}

func TestInit_FlagsReachTheProjectFile(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir, "--name", "other", "--base-branch", "trunk", "--gate", "just test", "--test-report", "out/*.xml")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "project(\n    source = \""+repo+"\",\n    base_branch = \"trunk\",\n    sandbox = \"on\",\n    gate = \"just test\",\n    test_report = \"out/*.xml\",\n)\n",
		readText(t, filepath.Join(confDir, "projects", "other.star")))
}

func TestInit_RefusesAnEmptyGateOrTestReportWithTheWordsOfCheckConfig(t *testing.T) { //nolint:paralleltest // the subtests change the folder of the process
	for name, args := range map[string][]string{ //nolint:paralleltest // the subtests change the folder of the process
		"an_empty_gate":        {"--gate", ""},
		"a_blank_gate":         {"--gate", "  "},
		"an_empty_test_report": {"--test-report", ""},
	} {
		t.Run(name, func(t *testing.T) {
			confDir := t.TempDir()
			initRepo(t, "main")

			code, _, stderr := runInit(t, map[string]string{}, append([]string{"--config", confDir}, args...)...)

			require.NotEqual(t, 0, code)
			assert.Contains(t, stderr, "`"+strings.ReplaceAll(strings.TrimPrefix(args[0], "--"), "-", "_")+"` must be a non-empty string. Set it")
			assert.Empty(t, filesBelow(t, confDir))
		})
	}
}

func TestInit_RefusesAnUnusableName(t *testing.T) { //nolint:paralleltest // the subtests change the folder of the process
	for name, value := range map[string]string{ //nolint:paralleltest // the subtests change the folder of the process
		"a_path_out_of_the_folder": "../escape",
		"a_folder_inside":          "a/b",
		"a_leading_dot":            ".hidden",
		"a_space":                  "my repo",
	} {
		t.Run(name, func(t *testing.T) {
			confDir := t.TempDir()
			initRepo(t, "main")

			code, _, stderr := runInit(t, map[string]string{}, "--config", confDir, "--name", value)

			require.NotEqual(t, 0, code)
			assert.Contains(t, stderr, "--name")
			assert.Empty(t, filesBelow(t, confDir))
		})
	}
}

func TestInit_RefusesAFolderNameThatIsNotAProjectName(t *testing.T) {
	confDir := t.TempDir()
	repo := filepath.Join(t.TempDir(), "my repo")
	require.NoError(t, os.MkdirAll(repo, 0o700))
	git(t, repo, "init", "-q", "-b", "main")
	t.Chdir(repo)

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "--name")
	assert.Empty(t, filesBelow(t, confDir))
}

func TestInit_RefusesADetachedHead(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := initRepo(t, "main")
	commit(t, repo)
	git(t, repo, "checkout", "-q", "--detach")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "--base-branch")
	assert.Empty(t, filesBelow(t, confDir))
}

func TestInit_ADetachedHeadIsAcceptedWhenTheBranchIsNamed(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := initRepo(t, "main")
	commit(t, repo)
	git(t, repo, "checkout", "-q", "--detach")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir, "--base-branch", "main")

	require.Equal(t, 0, code, stderr)
}

func TestInit_BaseBranchDefaultsToTheCurrentBranch(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	initRepo(t, "master")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, readText(t, filepath.Join(confDir, initProject)), `base_branch = "master"`)
}

func TestInit_ReportsAWriteFailureAndTheFilesAlreadyWritten(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := initRepo(t, "main")
	writeConfig(t, repo, "prompts", "a file where the prompts folder belongs\n")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "already written")
	assert.Contains(t, stderr, filepath.Join(confDir, initProject))
}

func TestInit_ReportsAConfigFolderThatCannotBeMade(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{}, "--config", blocker)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "make the folder")
	assert.NotContains(t, stderr, "already written")
}

func TestInit_AFileNameThatTheSystemRefusesIsReportedAfterNothingWasWritten(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir, "--name", strings.Repeat("n", 300))

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "create ")
	assert.NotContains(t, stderr, "already written")
}

func TestInit_WithNoHomeFolderAndNoConfigIsRefused(t *testing.T) {
	t.Setenv("HOME", "")
	initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{})

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "HOME")
}

// failAfter is a writer that accepts the first n writes and then fails.
type failAfter struct{ n int }

func (w *failAfter) Write(p []byte) (int, error) {
	if w.n == 0 {
		return 0, errFake
	}

	w.n--

	return len(p), nil
}

func TestInit_AFailedWriteToTheOutputIsReported(t *testing.T) { //nolint:paralleltest // the subtests change the folder of the process
	for writes := range 1 { //nolint:paralleltest // the subtests change the folder of the process
		t.Run(strconv.Itoa(writes)+"_writes_succeed", func(t *testing.T) {
			initRepo(t, "main")

			var stderr bytes.Buffer

			code := cli.Execute(context.Background(), []string{"init", "--config", t.TempDir(), "--gate", "make check"}, cli.BuildInfo{Registry: registry(), Version: "x", Agents: testAgents()}, map[string]string{"PATH": agentPath(t, "claude")}, &failAfter{n: writes}, &stderr)

			require.NotEqual(t, 0, code)
			assert.Contains(t, stderr.String(), errFake.Error())
		})
	}
}

func TestInit_TakesNoArgument(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	initRepo(t, "main")

	code, _, _ := runInit(t, map[string]string{}, "--config", t.TempDir(), "extra")

	require.NotEqual(t, 0, code)
}

func TestInit_HelpExitsZero(t *testing.T) {
	t.Parallel()

	code, stdout, _ := runInit(t, map[string]string{}, "--help")

	require.Equal(t, 0, code)
	assert.Contains(t, stdout, "--base-branch")
}

// stubFiles lists the stub files below the config folder, as paths relative to it.
func stubFiles() []string {
	return []string{filepath.Join(stubgen.FolderName, stubgen.BuiltinsFile), filepath.Join(stubgen.FolderName, filepath.FromSlash(stubgen.JSONFile))}
}

// configFiles lists the files that init writes into a new config folder: the project file, runners.star and the stubs.
func configFiles() []string {
	files := append([]string{initProject, "runners.star"}, stubFiles()...)
	sort.Strings(files)

	return files
}

func TestInit_WritesTheStubsIntoTheStubsFolderOfTheConfigFolder(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := filepath.Join(t.TempDir(), "conf")
	initRepo(t, "main")

	code, stdout, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, configFiles(), filesBelow(t, confDir))
	assert.Equal(t, 1, strings.Count(stdout, "Wrote:"), "one list names every file that init wrote")

	for _, stub := range stubFiles() {
		assert.Contains(t, stdout, filepath.Join(confDir, stub))
	}
}

// goldenFolder is the absolute path of the golden stubs. A test resolves it before initRepo changes the folder of the process.
func goldenFolder(t *testing.T) string {
	t.Helper()

	folder, err := filepath.Abs(goldenStubs)
	require.NoError(t, err)

	return folder
}

func TestInit_TheStubsEqualTheGoldenCopy(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	golden := goldenFolder(t)
	confDir := t.TempDir()
	initRepo(t, "main")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)
	require.Equal(t, 0, code, stderr)

	for _, name := range []string{stubgen.BuiltinsFile, filepath.FromSlash(stubgen.JSONFile)} {
		assert.Equal(t, readText(t, filepath.Join(golden, name)), readText(t, filepath.Join(confDir, stubgen.FolderName, name)), name)
	}
}

func TestInit_AStubsFolderOfAnEarlierInitDoesNotRefuseAndIsRefreshed(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	golden := goldenFolder(t)
	confDir := t.TempDir()
	repo := initRepo(t, "main")
	stub := filepath.Join(confDir, stubgen.FolderName, stubgen.BuiltinsFile)
	writeConfig(t, filepath.Dir(stub), filepath.Base(stub), "old\n")

	code, stdout, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, readText(t, filepath.Join(golden, stubgen.BuiltinsFile)), readText(t, stub), "the stale stub is replaced")
	assert.Contains(t, stdout, stub)
	assert.FileExists(t, filepath.Join(confDir, initProject))
	assert.FileExists(t, filepath.Join(repo, initWorkflow))
}

func TestInit_ARefusedInitWritesNoStubs(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := initRepo(t, "main")
	writeConfig(t, repo, initWorkflow, "mine\n")

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "no file was written")
	assert.NoDirExists(t, filepath.Join(confDir, stubgen.FolderName))
	assert.Empty(t, filesBelow(t, confDir))
}

func TestInit_ReportsAStubsFolderThatCannotBeWritten(t *testing.T) { //nolint:paralleltest // the test changes the folder of the process
	confDir := t.TempDir()
	repo := initRepo(t, "main")
	require.NoError(t, os.Symlink(filepath.Join(confDir, "missing", "target"), filepath.Join(confDir, stubgen.FolderName)))

	code, _, stderr := runInit(t, map[string]string{}, "--config", confDir)

	require.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "make the folder")
	assert.Contains(t, stderr, "already written")
	assert.Contains(t, stderr, filepath.Join(confDir, initProject))
	assert.Contains(t, stderr, filepath.Join(repo, initWorkflow))
}
