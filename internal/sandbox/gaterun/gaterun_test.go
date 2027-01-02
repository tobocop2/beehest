package gaterun

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// recorder is an enforcer that keeps the plan and the command of its run, prints a line, and ends with the code and the error that the test sets.
type recorder struct {
	ran    bool
	plan   sandbox.Plan
	cmd    sandbox.Command
	code   int
	err    error
	block  bool
	during func(dir string)
	// prints is what the command prints first, or empty.
	prints string
	// gitConfig is the content of the git config file that the environment of the command names, read while the command runs.
	gitConfig string
}

func (*recorder) Name() string { return "rec" }
func (*recorder) Check() error { return nil }

func (r *recorder) Run(ctx context.Context, plan sandbox.Plan, _ int, cmd sandbox.Command) (int, error) {
	r.ran, r.plan, r.cmd = true, plan, cmd

	if text, err := os.ReadFile(lastOf(cmd.Env, "GIT_CONFIG_GLOBAL")); err == nil {
		r.gitConfig = string(text)
	}

	if r.block {
		<-ctx.Done()

		return 0, ctx.Err()
	}

	if r.during != nil {
		r.during(cmd.Dir)
	}

	if _, err := cmd.Stdout.Write([]byte(r.prints + "ran\n")); err != nil {
		return 0, err
	}

	return r.code, r.err
}

// lastOf returns the value of the last variable name in env, which is the one that a program gets, or "".
func lastOf(env []string, name string) string {
	for _, pair := range slices.Backward(env) {
		if value, found := strings.CutPrefix(pair, name+"="); found {
			return value
		}
	}

	return ""
}

// realName resolves the links of a path that exists and keeps any other path as written.
func realName(name string) string {
	if resolved, err := filepath.EvalSymlinks(name); err == nil {
		return resolved
	}

	return name
}

// insideName says whether path is parent or lies below it.
func insideName(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// testPolicy is a policy whose rules give a fixed answer each, so a test reads what the sandbox does with them.
func testPolicy() Policy {
	var policy Policy

	policy.Source = func(hold worktree.UnderLock, git worktree.ProjectGit) worktree.Source {
		return worktree.Source{Hold: hold, Git: git, Paths: worktree.PathReader{RealPath: realName, Inside: insideName}}
	}
	policy.RepositoryOf = func(map[string]config.Project) func(string) bool { return func(string) bool { return false } }
	policy.SharedGitDirs = func(gitexec.Repositories, string) []string { return []string{"/shared"} }
	policy.CredentialPaths = func(home, _ string, extra []string) []string {
		return append([]string{filepath.Join(home, ".ssh")}, extra...)
	}
	policy.WithSocket = func(deny []string, socket string) []string { return append(deny, socket) }
	policy.SocketOf = func([]string) string { return "/sock" }
	policy.ExpandAll = func(paths []string, _ string) []string { return paths }
	policy.ReadNote = func(map[string]config.Project, string, []string, string, []string) string { return "" }
	policy.WritablePaths = func(paths []string, _, _ string, _ []string) ([]string, string) { return paths, "" }
	policy.CommonOf = func(gitexec.Repository) []string { return []string{"/common"} }
	policy.ClosedPaths = func(context.Context, gitexec.Runner, string, string) ([]string, error) {
		return []string{"/closed"}, nil
	}
	policy.WithoutSocket = func(env []string) []string {
		return slices.DeleteFunc(slices.Clone(env), func(pair string) bool { return strings.HasPrefix(pair, "SSH_AUTH_SOCK=") })
	}
	policy.GitIdentity = func(context.Context, gitexec.Runner) agent.GitIdentity {
		return agent.GitIdentity{Name: "E", Email: "e@example.org"}
	}
	policy.StartCarry = func([]string, string, string) (Settle, error) {
		return func(out string, code int) (string, int) { return out + "settled\n", code }, nil
	}

	return policy
}

// projectOf is a project with the sandbox on that builds here.
func projectOf(source string) map[string]config.Project {
	return map[string]config.Project{"p": {Project: model.Project{Name: "p", Sandbox: model.SandboxOn, BuildHost: config.LocalHost, Source: source, TestReport: "reports/*.xml"}}}
}

// boxOver is a sandbox over the enforcer e, with a home folder of its own and the policy of testPolicy.
func boxOver(t *testing.T, e sandbox.Enforcer) Sandbox {
	t.Helper()

	home := t.TempDir()

	return Sandbox{
		Projects: projectOf(""), Enforcer: func(string) (sandbox.Enforcer, error) { return e, nil }, Home: func() (string, error) { return home, nil },
		Clones: worktree.CloneLock{Repos: t.TempDir()}, Git: gitexectest.Guard(), Policy: testPolicy(),
	}
}

// gitIn runs git in dir and fails the test when git fails.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()

	all := append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)
	out := gitexec.New(dir, 0).Run(t.Context(), all)
	require.Zero(t, out.ExitCode, "git %v: %s", args, out.Stderr)

	return out.Stdout
}

// repoWithCommit makes a git repository with one commit in a new folder and returns the folder, with its links resolved.
func repoWithCommit(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	gitIn(t, dir, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("one\n"), 0o600))
	gitIn(t, dir, "add", "tracked.txt")
	gitIn(t, dir, "commit", "-q", "-m", "one")

	return dir
}

func TestSandbox_AppliesIsTrueForASandboxedLocalProjectAndForAProgramGateAndFalseOtherwise(t *testing.T) {
	t.Parallel()

	on := Sandbox{Projects: map[string]config.Project{
		"local":  {Project: model.Project{Sandbox: model.SandboxOn, BuildHost: config.LocalHost}},
		"remote": {Project: model.Project{Sandbox: model.SandboxOn, BuildHost: "cluster"}},
		"off":    {Project: model.Project{Sandbox: model.SandboxOff, BuildHost: config.LocalHost}},
	}}

	assert.True(t, on.Applies("local", false))
	assert.False(t, on.Applies("remote", false), "the gate of a project on a host runs on the host")
	assert.True(t, on.Applies("remote", true), "a program gate runs here")
	assert.False(t, on.Applies("off", true))
	assert.False(t, on.Applies("none", true), "a project that the config does not hold has no sandbox")
}

func TestSandbox_AskedGivesACommandItsOwnNetworkListAndLeavesTheOriginalAlone(t *testing.T) {
	t.Parallel()

	base := Sandbox{Projects: map[string]config.Project{"p": {Project: model.Project{Name: "p", GateNetwork: []string{"proxy.golang.org"}, GateEnv: []string{"JAVA_HOME"}}}}}

	same := base.Asked("p", nil)
	assert.Equal(t, []string{"proxy.golang.org"}, same.Projects["p"].GateNetwork, "a gate keeps the list of the project")
	assert.Equal(t, []string{"JAVA_HOME"}, same.Projects["p"].GateEnv)

	asked := base.Asked("p", &model.Sandbox{Network: []string{"example.org"}})
	assert.Equal(t, []string{"example.org"}, asked.Projects["p"].GateNetwork)
	assert.Empty(t, asked.Projects["p"].GateEnv, "a command call names its own variables")
	assert.Equal(t, []string{"proxy.golang.org"}, base.Projects["p"].GateNetwork, "the project of the engine keeps its list")
}

func TestSandbox_RunPutsThePlanFirstAndKeepsAPlainFolderReadOnly(t *testing.T) {
	t.Parallel()

	rec := &recorder{code: 3}
	dir := t.TempDir()

	out, code := boxOver(t, rec).Run(t.Context(), "p", dir, []string{"make", "check"}, nil, 0)

	assert.Equal(t, 3, code)
	assert.True(t, strings.HasPrefix(out, "sandbox rec plan: {"), out)
	assert.Contains(t, out, "ran\n")
	assert.True(t, strings.HasSuffix(out, "settled\n"), "the carry of the reports settles the output")
	assert.Equal(t, []string{"make", "check"}, rec.cmd.Argv)
	assert.Equal(t, dir, rec.cmd.Dir)
	assert.Contains(t, rec.plan.Read, dir)
	assert.NotContains(t, rec.plan.Write, sandbox.RealPath(dir), "a folder with no .git is the real folder, so the gate does not write it")
	assert.Contains(t, rec.plan.Read, "/common", "the plan reads the common git folder of the copy")
}

func TestSandbox_RunOwnLetsTheCommandWriteTheFolderThatBeehestMadeForIt(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	dir := sandbox.RealPath(t.TempDir())

	_, code := boxOver(t, rec).RunOwn(t.Context(), "p", dir, []string{"true"}, nil, 0)

	require.Zero(t, code)
	assert.Contains(t, rec.plan.Write, dir)
}

// The folder that beehest makes for a command is no clone and no worktree, and the git of a project with a repository refuses every other folder.
func TestSandbox_RunOwnRunsForAProjectWithARepositoryAndProtectsTheClones(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	box := boxOver(t, rec)
	box.Policy.RepositoryOf = func(map[string]config.Project) func(string) bool { return func(string) bool { return true } }
	box.Policy.ClosedPaths = worktree.ClosedPaths

	var protected []string

	box.Policy.WritablePaths = func(_ []string, _, _ string, closed []string) ([]string, string) {
		protected = closed

		return nil, ""
	}

	dir := sandbox.RealPath(t.TempDir())

	out, code := box.RunOwn(t.Context(), "p", dir, []string{"true"}, nil, 0)

	require.Zero(t, code, out)
	assert.True(t, rec.ran)
	assert.Contains(t, rec.plan.Write, dir)
	assert.Contains(t, protected, box.Clones.Repos, "no gate_allow_write path may reach a clone")
}

func TestSandbox_RunGateAsksTheCarryForTheTestReportOfTheProjectAndRunAsksForNone(t *testing.T) {
	t.Parallel()

	var patterns []string

	box := boxOver(t, &recorder{})
	box.Policy.StartCarry = func(asked []string, _, _ string) (Settle, error) {
		patterns = append(patterns, strings.Join(asked, ","))

		return func(out string, code int) (string, int) { return out, code }, nil
	}

	_, _ = box.RunGate(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	_, _ = box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, []string{"reports/*.xml", ""}, patterns)
}

func TestSandbox_RunGateAsksTheCarryForTheReportOfEveryStepOfAGateList(t *testing.T) {
	t.Parallel()

	var asked []string

	box := boxOver(t, &recorder{})
	project := box.Projects["p"]
	project.TestReport = ""
	project.GateSteps = []model.GateSpec{
		{Name: "unit", Command: "make unit", Report: "reports/unit/*.xml"},
		{Name: "lint", Command: "make lint"},
		{Name: "e2e", Command: "make e2e", Report: "reports/e2e/*.xml"},
	}
	box.Projects["p"] = project
	box.Policy.StartCarry = func(patterns []string, _, _ string) (Settle, error) {
		asked = slices.Clone(patterns)

		return func(out string, code int) (string, int) { return out, code }, nil
	}

	_, _ = box.RunGate(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, []string{"reports/unit/*.xml", "reports/e2e/*.xml"}, asked)
}

func TestSandbox_RunJobLetsTheJobReadTheRepositoryItClonesAndTheLocalSourceAndGivesGitTheIdentityOfTheEngine(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	box := boxOver(t, rec)
	box.Projects = projectOf("/srv/source")

	var closedFor string

	box.Policy.ClosedPaths = func(_ context.Context, _ gitexec.Runner, dir, _ string) ([]string, error) {
		closedFor = dir

		return nil, nil
	}

	from, root := t.TempDir(), t.TempDir()

	_, code := box.RunJob(t.Context(), "p", from, root, []string{"sh", "-c", "true"}, nil, 0)

	require.Zero(t, code)
	assert.Equal(t, from, closedFor, "the plan closes the paths of the repository that the job reads")
	assert.Contains(t, rec.plan.Read, from)
	assert.Contains(t, rec.plan.Read, "/shared", "the shared git folders of the repository")
	assert.Contains(t, rec.plan.Read, "/srv/source")
	assert.Contains(t, rec.plan.Write, sandbox.RealPath(root), "the folder is made for the job, so the job may write it")
	assert.NotContains(t, rec.plan.Write, sandbox.RealPath(from))
	assert.Contains(t, rec.gitConfig, `name = "E"`)
}

func TestSandbox_RunJobDoesNotReadASourceThatIsNotAFolder(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	box := boxOver(t, rec)
	box.Projects = projectOf("https://example.invalid/r.git")

	_, code := box.RunJob(t.Context(), "p", t.TempDir(), t.TempDir(), []string{"true"}, nil, 0)

	require.Zero(t, code)
	assert.NotContains(t, rec.plan.Read, "https://example.invalid/r.git")
}

func TestSandbox_RunGivesACommandWithNoEnvironmentTheShortListAndItsOwnTemporaryFolder(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	box := boxOver(t, rec)
	box.Environ = []string{"LANG=C", "E=1", "SSH_AUTH_SOCK=/sock"}
	box.Developer = "/dev"

	_, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
	require.Zero(t, code)
	assert.Contains(t, rec.cmd.Env, "LANG=C")
	assert.NotContains(t, rec.cmd.Env, "E=1", "the project does not name the variable")
	assert.NotContains(t, rec.cmd.Env, "SSH_AUTH_SOCK=/sock")
	assert.Contains(t, rec.cmd.Env, "DEVELOPER_DIR=/dev")
	assert.Contains(t, rec.cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "a gate reads no config file of the owner or of the system")
	at := slices.IndexFunc(rec.cmd.Env, func(pair string) bool { return strings.HasPrefix(pair, "TMPDIR=") })
	require.GreaterOrEqual(t, at, 0, "the command gets a TMPDIR of its own")
	assert.Contains(t, rec.cmd.Env, "TMPPREFIX="+strings.TrimPrefix(rec.cmd.Env[at], "TMPDIR=")+"/zsh", "zsh keeps its files in that folder too")

	_, code = box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, []string{"ONLY=1"}, 0)
	require.Zero(t, code)
	assert.Contains(t, rec.cmd.Env, "ONLY=1")
	assert.NotContains(t, rec.cmd.Env, "LANG=C", "an environment in the request replaces the default")
}

func TestSandbox_AnEnforcerThatCannotBeChosenRunsNoCommand(t *testing.T) {
	t.Parallel()

	box := boxOver(t, nil)
	box.Enforcer = func(string) (sandbox.Enforcer, error) { return nil, errors.New("no enforcer here") }

	out, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Equal(t, "beehest sandbox: no enforcer here\n", out)
}

func TestSandbox_ATemporaryFolderThatCannotBeMadeRunsNoCommand(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "gone"))

	rec := &recorder{}

	out, code := boxOver(t, rec).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Contains(t, out, "beehest sandbox: make the temporary folder")
	assert.False(t, rec.ran)
}

func TestSandbox_ACopyThatCannotBeMadeRunsNoCommandAndNamesTheReason(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	box := boxOver(t, rec)
	box.Policy.Source = func(_ worktree.UnderLock, git worktree.ProjectGit) worktree.Source {
		busy := func(context.Context, func() error) error { return errors.New("the lock is busy") }

		return worktree.Source{Hold: busy, Git: git, Paths: worktree.PathReader{RealPath: realName, Inside: insideName}}
	}

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: nowhere\n"), 0o600))

	out, code := box.Run(t.Context(), "p", dir, []string{"true"}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Contains(t, out, "beehest sandbox: the lock is busy")
	assert.False(t, rec.ran)
}

func TestSandbox_APlanThatCannotBeMadeRunsNoCommandAndSaysTheGateDidNotRun(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		change func(box *Sandbox)
		want   string
	}{
		"no home folder": {
			func(box *Sandbox) { box.Home = func() (string, error) { return "", errors.New("no home") } },
			"cannot find the home folder, so the sandbox cannot deny it. The gate did not run.",
		},
		"a read path that the rules refuse": {
			func(box *Sandbox) {
				box.Policy.ReadNote = func(map[string]config.Project, string, []string, string, []string) string {
					return "sandbox_read holds ~/.ssh."
				}
			},
			"sandbox_read holds ~/.ssh.",
		},
		"a clone that git refuses": {
			func(box *Sandbox) {
				box.Policy.ClosedPaths = func(context.Context, gitexec.Runner, string, string) ([]string, error) {
					return nil, errors.New("the clone holds core.hookspath")
				}
			},
			"the clone holds core.hookspath The gate did not run.",
		},
		"a write path that the rules refuse": {
			func(box *Sandbox) {
				box.Policy.WritablePaths = func([]string, string, string, []string) ([]string, string) {
					return nil, "gate_allow_write overlaps the protected path. The step did not start."
				}
			},
			"gate_allow_write overlaps the protected path. The gate did not run.",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			box := boxOver(t, rec)
			tc.change(&box)

			out, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

			assert.Equal(t, model.SandboxFailed, code)
			assert.Contains(t, out, tc.want)
			assert.NotContains(t, out, "The step did not start.")
			assert.False(t, rec.ran, "no command runs under a plan that could not be made")
		})
	}
}

func TestSandbox_ATestReportThatCannotBeCarriedRunsNoCommand(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	box := boxOver(t, rec)
	box.Policy.StartCarry = func([]string, string, string) (Settle, error) {
		return nil, errors.New("test_report is not inside the work folder")
	}

	out, code := box.RunGate(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Contains(t, out, "test_report is not inside the work folder. The gate did not run.")
	assert.False(t, rec.ran)
}

func TestSandbox_ACommandThatOutlastsItsLimitEndsWithTheTimeoutCodeAndTheRecordedPlan(t *testing.T) {
	t.Parallel()

	out, code := boxOver(t, &recorder{block: true}).Run(t.Context(), "p", t.TempDir(), []string{"sleep", "99"}, nil, 50*time.Millisecond)

	assert.Equal(t, model.ExitTimedOut, code, "a command that the limit killed gives the timeout code, never the success code")
	assert.Contains(t, out, "sandbox rec plan: {", "the plan is recorded even when the command times out")
}

func TestSandbox_AnEnforcerThatCannotRunTheCommandGivesTheReasonAfterThePlan(t *testing.T) {
	t.Parallel()

	out, code := boxOver(t, &recorder{err: errors.New("the helper did not start")}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Contains(t, out, "sandbox rec plan: {")
	assert.Contains(t, out, "beehest sandbox: the helper did not start")
}

// markCopy writes a file into the copy of a gate and returns its path. The path of a copy is free again when the copy is gone, so a parallel test can have a copy at the
// same path: the file, which no other test writes, tells this copy from that one.
func markCopy(t *testing.T, dir string) string {
	t.Helper()

	mark := filepath.Join(dir, "mark-of-"+t.Name())
	assert.NoError(t, os.WriteFile(mark, nil, 0o600))

	return mark
}

func TestSandbox_ARepositoryRunsInADetachedCopyThatIsGoneAndForgottenWhenTheCommandEnds(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)

	var copied, named, listed, mark string

	rec := &recorder{during: func(dir string) {
		copied, named = sandbox.RealPath(dir), realName(dir)
		listed = gitIn(t, repo, "worktree", "list", "--porcelain")
		mark = markCopy(t, dir)
		assert.FileExists(t, filepath.Join(dir, "tracked.txt"), "the copy holds the tracked files of the head")
	}}

	out, code := boxOver(t, rec).Run(t.Context(), "p", repo, []string{"true"}, nil, 0)

	require.Zero(t, code, out)
	assert.NotEqual(t, repo, copied, "the command works in a copy, not in the real folder")
	assert.Contains(t, listed, named, "git knew the copy while the command ran")
	assert.Contains(t, rec.plan.Write, copied, "the copy is writable whole")
	assert.NotContains(t, rec.plan.Write, sandbox.RealPath(repo))
	assert.NotContains(t, out, "stays at")
	assert.NoFileExists(t, mark, "the copy is gone")
	assert.NotContains(t, gitIn(t, repo, "worktree", "list", "--porcelain"), named, "the record of the copy is forgotten")
}

func TestSandbox_CheckoutHoldsTheAskedCommitNotTheHeadAndTheDiscardRemovesItsFolder(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	asked := strings.TrimSpace(gitIn(t, repo, "rev-parse", "HEAD"))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("two\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "later.txt"), []byte("later\n"), 0o600))
	gitIn(t, repo, "add", "tracked.txt", "later.txt")
	gitIn(t, repo, "commit", "-q", "-m", "two")
	head := strings.TrimSpace(gitIn(t, repo, "rev-parse", "HEAD"))

	copied, discard, err := boxOver(t, &recorder{}).Checkout(t.Context(), "p", "item-1", repo, asked)
	require.NoError(t, err)
	t.Cleanup(discard)

	named := realName(copied)
	content, err := fs.ReadFile(os.DirFS(copied), "tracked.txt")
	require.NoError(t, err)

	assert.Equal(t, asked, strings.TrimSpace(gitIn(t, copied, "rev-parse", "HEAD")))
	assert.Equal(t, "one\n", string(content))
	assert.NoFileExists(t, filepath.Join(copied, "later.txt"), "a file of the head is not in the checkout")
	assert.Equal(t, head, strings.TrimSpace(gitIn(t, repo, "rev-parse", "HEAD")), "the item folder stays at its head")
	assert.Contains(t, gitIn(t, repo, "worktree", "list", "--porcelain"), named)

	mark := markCopy(t, copied)

	discard()

	assert.NoFileExists(t, mark, "the checkout is gone")
	assert.NotContains(t, gitIn(t, repo, "worktree", "list", "--porcelain"), named, "the record of the checkout is forgotten")
}

func TestSandbox_ASecondDiscardOfACheckoutKeepsTheGateThatHasItsFolderNow(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	repo := repoWithCommit(t)
	head := strings.TrimSpace(gitIn(t, repo, "rev-parse", "HEAD"))

	box := boxOver(t, &recorder{})
	box.Folders = &fstree.Folders{}

	checkout, discard, err := box.Checkout(t.Context(), "p", "item-1", repo, head)
	require.NoError(t, err)
	discard()

	var during, beside string

	second := box
	second.Enforcer = func(string) (sandbox.Enforcer, error) {
		return &recorder{during: func(dir string) { beside = dir }}, nil
	}

	box.Enforcer = func(string) (sandbox.Enforcer, error) {
		return &recorder{during: func(dir string) {
			during = dir

			discard()
			assert.FileExists(t, filepath.Join(dir, "tracked.txt"), "the gate still has its copy")
			assert.Contains(t, gitIn(t, repo, "worktree", "list", "--porcelain"), realName(dir), "git still knows the copy")

			out, code := second.Run(t.Context(), "p", repo, []string{"true"}, nil, 0)
			assert.Zero(t, code, out)
			assert.FileExists(t, filepath.Join(dir, "tracked.txt"), "the end of a gate beside it takes nothing away")
		}}, nil
	}

	out, code := box.Run(t.Context(), "p", repo, []string{"true"}, nil, 0)

	require.Zero(t, code, out)
	assert.Equal(t, checkout, during, "the gate has the folder that the checkout had")
	assert.NotEmpty(t, beside)
	assert.NotEqual(t, during, beside, "two live gates have a folder each")
}

func TestSandbox_CheckoutRefusesACommitThatTheCloneDoesNotHold(t *testing.T) {
	t.Parallel()

	repo := repoWithCommit(t)
	missing := strings.Repeat("1", 40)

	copied, _, err := boxOver(t, &recorder{}).Checkout(t.Context(), "p", "item-1", repo, missing)

	require.ErrorContains(t, err, "the clone of item item-1 does not hold the commit "+missing)
	assert.Empty(t, copied)
}

func TestSandbox_NoWritePathMayReachTheCredentialPathsTheClosedPathsOrTheSharedGitFolders(t *testing.T) {
	t.Parallel()

	var closed []string

	box := boxOver(t, &recorder{})
	box.Policy.WritablePaths = func(paths []string, _, _ string, protected []string) ([]string, string) {
		closed = protected

		return paths, ""
	}

	home, err := box.Home()
	require.NoError(t, err)

	_, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	require.Zero(t, code)
	assert.Equal(t, []string{filepath.Join(home, ".ssh"), "/sock", "/closed", "/shared"}, closed)
}

func TestPlanOf_AReadOnlyWorkFolderIsReadAndNotWritten(t *testing.T) {
	t.Parallel()

	writable := planOf(nil, "/w", "/t", nil, nil, false)
	assert.Contains(t, writable.Read, "/w")
	assert.Contains(t, writable.Write, "/w")

	readOnly := planOf(nil, "/w", "/t", nil, nil, true)
	assert.Contains(t, readOnly.Read, "/w")
	assert.NotContains(t, readOnly.Write, "/w")
	assert.Contains(t, readOnly.Write, "/t", "the temporary folder is written in both")
}

func TestPlanOf_ANetworkListOpensTheNetworkAndAnEmptyListClosesIt(t *testing.T) {
	t.Parallel()

	open := planOf([]string{"example.org"}, "/w", "/t", nil, nil, false)
	assert.True(t, open.Network)
	assert.Equal(t, []string{"example.org"}, open.Domains)
	assert.False(t, planOf(nil, "/w", "/t", nil, nil, false).Network)
}

func TestGitConfig_GitReadsBackTheIdentityAndAnEmptyValueIsLeftOut(t *testing.T) {
	t.Parallel()

	tests := map[string]agent.GitIdentity{
		"both":                          {Name: "E", Email: "e@example.org"},
		"quotes, backslashes and marks": {Name: `A "B" \ C # D; E`, Email: "a\tb\nc@example.org"},
		"email only":                    {Email: "a@example.org"},
		"none":                          {},
	}

	for name, identity := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			vars, err := gitVariables(dir, identity)
			require.NoError(t, err)

			path := filepath.Join(dir, "beehest-gitconfig")
			require.Equal(t, []string{"GIT_CONFIG_GLOBAL=" + path, "GIT_CONFIG_NOSYSTEM=1"}, vars)

			listed := gitIn(t, dir, "config", "--file", path, "--null", "--list")
			want := []string{"core.excludesfile\n/dev/null\x00core.attributesfile\n/dev/null\x00"}

			for _, pair := range [][2]string{{"user.name", identity.Name}, {"user.email", identity.Email}} {
				if pair[1] != "" {
					want = append(want, pair[0]+"\n"+pair[1]+"\x00")
				}
			}

			assert.Equal(t, strings.Join(want, ""), listed)
		})
	}
}

func TestSandbox_EveryRunNamesAGitConfigOfItsOwnInItsTemporaryFolder(t *testing.T) {
	t.Parallel()

	runs := map[string]func(*testing.T, Sandbox) (string, int){
		"a gate command": func(t *testing.T, box Sandbox) (string, int) {
			t.Helper()

			return box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
		},
		"a gate with a report": func(t *testing.T, box Sandbox) (string, int) {
			t.Helper()

			return box.RunGate(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
		},
		"a command call": func(t *testing.T, box Sandbox) (string, int) {
			t.Helper()

			return box.Asked("p", &model.Sandbox{}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
		},
		"a folder of its own": func(t *testing.T, box Sandbox) (string, int) {
			t.Helper()

			return box.RunOwn(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)
		},
		"a gate program job": func(t *testing.T, box Sandbox) (string, int) {
			t.Helper()

			return box.RunJob(t.Context(), "p", t.TempDir(), t.TempDir(), []string{"true"}, nil, 0)
		},
	}

	for name, run := range runs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			box := boxOver(t, rec)
			found := box.Projects["p"]
			found.GateEnv = []string{"GIT_CONFIG_GLOBAL"}
			box.Projects["p"] = found
			box.Environ = []string{"GIT_CONFIG_GLOBAL=/home/owner/.gitconfig"}

			out, code := run(t, box)

			require.Zero(t, code, out)
			assert.Equal(t, filepath.Join(lastOf(rec.cmd.Env, "TMPDIR"), "beehest-gitconfig"), lastOf(rec.cmd.Env, "GIT_CONFIG_GLOBAL"))
			assert.Equal(t, "1", lastOf(rec.cmd.Env, "GIT_CONFIG_NOSYSTEM"))
			assert.Contains(t, rec.gitConfig, `email = "e@example.org"`)
		})
	}
}

func TestSandbox_RunDoesNotStartACommandWhoseGitConfigCannotBeWritten(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	box := boxOver(t, rec)
	box.Projects = projectOf("")
	// The copy of a repository is in the temporary folder of the command, so a folder with the name of the config file blocks the write.
	box.Policy.StartCarry = func(_ []string, copied, _ string) (Settle, error) {
		return nil, os.Mkdir(filepath.Join(filepath.Dir(copied), "beehest-gitconfig"), 0o700)
	}

	out, code := box.Run(t.Context(), "p", repoWithCommit(t), []string{"true"}, nil, 0)

	assert.Equal(t, model.SandboxFailed, code)
	assert.Contains(t, out, "beehest sandbox: write the git config of the sandbox: ")
	assert.False(t, rec.ran)
}

// The clone config names a hooks folder after the copy of the gate is made. The plan of the gate cannot read the hooks folder, so it makes no plan that
// leaves the folder out, and the gate does not run.
func TestSandbox_APlanForARefusedCloneIsEmptyAndSaysTheGateDidNotRun(t *testing.T) {
	t.Parallel()

	box := boxOver(t, &recorder{})
	box.Policy.ClosedPaths = func(context.Context, gitexec.Runner, string, string) ([]string, error) {
		return nil, errors.New("the git config holds core.hookspath, which beehest does not allow")
	}
	repo := t.TempDir()
	git := worktree.GitOf(func(string) bool { return false }, "p", gitexec.NewRepositories(box.Clones.Repos, gitexectest.Guard()))

	plan, note := box.plan(t.Context(), box.Projects["p"], repo, gitexec.Repository{WorkTree: t.TempDir()}, t.TempDir(), git, false)

	assert.Equal(t, sandbox.Plan{}, plan, "no plan is made")
	assert.Contains(t, note, "holds core.hookspath, which beehest does not allow")
	assert.True(t, strings.HasSuffix(note, " The gate did not run."), note)
}

func (*recorder) Start(context.Context, sandbox.Plan, int, sandbox.Command) (*exec.Cmd, error) {
	return nil, errors.ErrUnsupported
}

func TestSandbox_AGateGetsTheVariablesThatItsProjectNamesAndTheFirstLineNamesThemWithNoValue(t *testing.T) {
	t.Parallel()

	for name, env := range map[string][]string{"no environment": nil, "the environment of a host job": {"LANG=C"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			box := boxOver(t, rec)
			box.Environ = []string{"LANG=C", "JAVA_HOME=/opt/a=b", "EMPTY=", "OTHER=value-of-other"}

			project := box.Projects["p"]
			project.GateEnv = []string{"JAVA_HOME", "EMPTY", "ABSENT", "LANG", "ABSENT"}
			box.Projects["p"] = project

			out, code := box.Run(t.Context(), "p", t.TempDir(), []string{"true"}, env, 0)
			require.Zero(t, code)
			assert.Contains(t, rec.cmd.Env, "JAVA_HOME=/opt/a=b")
			assert.Contains(t, rec.cmd.Env, "EMPTY=")
			assert.Len(t, slices.DeleteFunc(slices.Clone(rec.cmd.Env), func(pair string) bool { return pair != "LANG=C" }), 1)
			assert.NotContains(t, strings.Join(rec.cmd.Env, "\n"), "OTHER")

			line, _, _ := strings.Cut(out, "\n")
			assert.Contains(t, line, `variables: ["EMPTY" "GIT_CONFIG_GLOBAL" "GIT_CONFIG_NOSYSTEM" "JAVA_HOME" "LANG" "TMPDIR" "TMPPREFIX"], gate_env variables that beehest does not have: ["ABSENT"]`)
			assert.NotContains(t, out, "/opt/a=b")
			assert.NotContains(t, out, "OTHER")
			assert.Equal(t, []string{"JAVA_HOME", "EMPTY", "ABSENT", "LANG", "ABSENT"}, project.GateEnv, "the project keeps its list")
		})
	}
}

func TestSandbox_AGateThatFailsOrReachesItsLimitNamesItsVariablesAfterTheOutputAndACommandCallDoesNot(t *testing.T) {
	t.Parallel()

	const note = "The gate command got only these variables: "

	for name, tc := range map[string]struct {
		code    int
		err     error
		refusal string
		limit   time.Duration
		call    *model.Sandbox
		want    bool
	}{
		"a gate that fails with 1":     {code: 1, want: true},
		"a gate that fails with 3":     {code: 3, want: true},
		"a gate that passes":           {code: 0},
		"a command that did not start": {code: model.SandboxFailed, err: errors.New("no program")},
		"a command that was refused":   {code: model.SandboxFailed, refusal: "beehest sandbox: no\n"},
		"a command call that fails":    {code: 3, call: &model.Sandbox{}},
		"a gate at its limit":          {code: model.ExitTimedOut, limit: time.Millisecond, want: true},
		"a command call at its limit":  {code: model.ExitTimedOut, limit: time.Millisecond, call: &model.Sandbox{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{code: tc.code, err: tc.err, prints: tc.refusal, block: tc.limit > 0}
			box := boxOver(t, rec)
			box.Environ = []string{"LANG=secret-value"}

			out, code := box.Asked("p", tc.call).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, tc.limit)

			require.Equal(t, tc.code, code)
			assert.Equal(t, tc.want, strings.Contains(out, note), out)
			assert.Equal(t, tc.want, strings.Contains(out, "\n"+note+`["GIT_CONFIG_GLOBAL" "GIT_CONFIG_NOSYSTEM" "LANG" "TMPDIR" "TMPPREFIX"]. If it needs another variable of beehest, add the name to gate_env in the project file.`+"\n"), out)
			assert.NotContains(t, out, "secret-value")
		})
	}
}

func TestSandbox_ARunKeepsWhatItsCommandPrintedWithNoLineOfBeehest(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		enforcer *recorder
		want     string
	}{
		"a command that failed":          {enforcer: &recorder{code: 3}, want: "ran\n"},
		"a program that did not start":   {enforcer: &recorder{code: model.SandboxFailed, prints: refusalPrefix + "cannot open /home/owner/x\n"}},
		"an enforcer that did not start": {enforcer: &recorder{err: errors.New("no enforcer")}, want: "ran\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, kept := model.KeepPrinted(t.Context())

			out, code := boxOver(t, tc.enforcer).Run(ctx, "p", t.TempDir(), []string{"true"}, nil, 0)

			require.NotZero(t, code)
			assert.Contains(t, out, "sandbox rec plan: {", "control: the output holds the line of beehest")
			assert.Equal(t, tc.want, kept.Text())
		})
	}
}
