package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host/jobwait"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/store/local"
)

// notBanked is the refusal of the bank of a host.
const notBanked = "work on the host is not on a remote"

// shellHost is a build host behind a fake ssh. It runs every remote command line for real, in a login folder of its own and with no variable of the engine.
// Only systemd is a stand-in: systemd-run runs the job to its end, and systemctl prints the record of a job that ended.
type shellHost struct{ home, path string }

const (
	fakeSystemdRun = `#!/bin/sh
for word; do
  case $word in
  --unit=*) unit=${word#--unit=} ;;
  WorkingDirectory=*) dir=${word#WorkingDirectory=} ;;
  StandardOutput=append:*) log=${word#StandardOutput=append:} ;;
  esac
done
while [ "$1" != -- ]; do shift; done
shift
cd "$dir" || exit 1
"$@" >> "$log" 2>&1 < /dev/null
echo $? > "$HOME/unit-$unit"
`
	fakeSystemctl = `#!/bin/sh
for unit; do :; done
code=$(cat "$HOME/unit-$unit" 2>/dev/null)
case "$*" in
*--value*) [ -n "$code" ] && echo loaded || echo not-found ;;
*show*)
  case $code in
  '') printf 'LoadState=not-found\nActiveState=inactive\nSubState=dead\nResult=success\nExecMainCode=0\nExecMainStatus=0\n' ;;
  0) printf 'LoadState=loaded\nActiveState=active\nSubState=exited\nResult=success\nExecMainCode=1\nExecMainStatus=0\n' ;;
  *) printf 'LoadState=loaded\nActiveState=failed\nSubState=failed\nResult=exit-code\nExecMainCode=1\nExecMainStatus=%s\n' "$code" ;;
  esac ;;
*stop*) : > "$HOME/unit-$unit" ;;
esac
`
)

func newShellHost(t *testing.T) shellHost {
	t.Helper()

	flock, err := exec.LookPath("flock")
	if err != nil {
		t.Skip("a build host needs flock")
	}

	git, err := exec.LookPath("git")
	require.NoError(t, err)

	// A Mac has no flock in a system folder, and the slot loop of a job waits without end when the PATH of the host has none. The folder of flock is last, so
	// its other programs do not take the place of the ones before it.
	bin := t.TempDir()
	h := shellHost{home: realTemp(t), path: strings.Join([]string{bin, filepath.Dir(git), "/usr/bin", "/bin", filepath.Dir(flock)}, ":")}
	require.NoError(t, os.Mkdir(h.root(), 0o700))
	require.NoError(t, exectest.Write(filepath.Join(bin, "systemd-run"), fakeSystemdRun))
	require.NoError(t, exectest.Write(filepath.Join(bin, "systemctl"), fakeSystemctl))

	return h
}

// root is the work root of the host.
func (h shellHost) root() string { return filepath.Join(h.home, "work") }

// Run runs the remote words of an ssh command line, which follow the "--" and the target.
func (h shellHost) Run(ctx context.Context, args []string) model.CommandResult {
	words := args[slices.Index(args, "--")+2:]

	remote := exec.CommandContext(ctx, "sh", "-c", strings.Join(words, " ")) //nolint:gosec // the words are quoted by the link
	remote.Dir = h.home
	remote.Env = []string{"HOME=" + h.home, "PATH=" + h.path, "GIT_CONFIG_NOSYSTEM=1"}

	var stdout, stderr strings.Builder

	remote.Stdout, remote.Stderr = &stdout, &stderr
	_ = remote.Run() //nolint:errcheck // the exit code holds the result

	return model.CommandResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: remote.ProcessState.ExitCode()}
}

// realTemp is a temp folder by its real path.
func realTemp(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	return dir
}

// strayClone makes a repository below the work root whose commit is on no remote, and returns its folder.
func strayClone(t *testing.T, h shellHost) string {
	t.Helper()

	dir := filepath.Join(h.root(), "other-project")
	require.NoError(t, os.Mkdir(dir, 0o700))
	hostGit(t, dir, "init", "-q")
	hostGit(t, dir, "commit", "-q", "--allow-empty", "-m", "work of a person")

	return dir
}

// candidateScript commits a mutation script in the worktree of the item and pushes the commit to the repository of the project, as an implement step does.
// The mutation script prints the commit that it runs at and whether the base ref is there, and shows a variable that only the engine has.
const candidateScript = `set -e
mkdir -p scripts
cat > scripts/mutate.sh <<'EOF'
echo "at $(git rev-parse HEAD)"
git merge-base --is-ancestor "$1" HEAD && echo "base $1"
echo "token=${ENGINE_TOKEN:-none}"
EOF
git add scripts/mutate.sh
git -c user.name=t -c user.email=t@example.test commit -q -m candidate
git push -q "$1" HEAD:refs/heads/candidate
`

// shellRun is item 12 of a project whose build host is a shell host, with the engine of the run command.
type shellRun struct {
	source, file string // the repository of the project and the workflow of the item
	cfg          config.Config
	opts         flow.Options
	table        adapters
	deps         flow.Deps
	engine       *flow.Engine
}

// newShellRun makes the project, whose repository is a bare clone, and the workflow file with the body.
// The body can use CANDIDATE, the path of the script that makes the candidate, and SOURCE, the repository.
func newShellRun(t *testing.T, h shellHost, body string) shellRun {
	t.Helper()

	return newShellRunOn(t, h, body, config.Database{})
}

// newShellRunOn is newShellRun with the store in database. The zero Database keeps the store in the state folder. Each edit changes what the engine is built from.
func newShellRunOn(t *testing.T, h shellHost, body string, database config.Database, edits ...func(*flow.Dependencies)) shellRun {
	t.Helper()

	base := realTemp(t)
	seed, source := filepath.Join(base, "seed"), filepath.Join(base, "source.git")
	require.NoError(t, os.Mkdir(seed, 0o700))
	hostGit(t, seed, "init", "-q", "-b", "main")
	hostGit(t, seed, "commit", "-q", "--allow-empty", "-m", "base")
	hostGit(t, base, "clone", "-q", "--bare", seed, source)

	script := filepath.Join(base, "candidate.sh")
	require.NoError(t, os.WriteFile(script, []byte(candidateScript), 0o600))

	r := shellRun{source: source, file: filepath.Join(base, "workflow.star"), opts: flow.Options{Database: database}}
	text := fmt.Sprintf("CANDIDATE = %q\nSOURCE = %q\n\ndef main(item):\n    %s\n", script, source, strings.ReplaceAll(strings.TrimSpace(body), "\n", "\n    "))
	require.NoError(t, os.WriteFile(r.file, []byte(text), 0o600))

	r.launch(t, h, base, edits...)

	return r
}

// launch starts the engine of the run command over the build host h. Only the clock of the host and the pace of the queue are fast.
func (r *shellRun) launch(t *testing.T, h shellHost, base string, edits ...func(*flow.Dependencies)) {
	t.Helper()

	r.opts = flow.Options{StateDir: filepath.Join(base, "state"), Version: "v1", MaxConcurrent: 1, MaxReviewConcurrent: 1, Env: map[string]string{}, Database: r.opts.Database}
	require.NoError(t, os.Mkdir(r.opts.StateDir, 0o700))

	items, err := local.Open(t.Context(), r.opts.Database, r.opts.StateDir, "p", time.Now)
	require.NoError(t, err)
	require.NoError(t, items.Add(t.Context(), "12", "an item", "its body"))
	require.NoError(t, items.Close())

	block := sshAt()
	block.Slots = map[string]int{"mutation": 1}
	block.Block = model.NewBlock("test", []model.BlockEntry{model.TextEntry(ssh.BlockWorkRoot, h.root()), model.TextEntry(ssh.BlockControlPersist, "0")})

	r.cfg = config.Config{Projects: map[string]config.Project{"p": {Project: model.Project{
		Name: "p", Claims: local.Claims, Tracker: local.Tracker, Source: r.source, BaseBranch: "main",
		Gate: "test -f scripts/mutate.sh", BuildHost: "builder", Host: &block,
	}}}}

	r.table = engineAdapters(r.opts)
	quick := ssh.WithClock(jobwait.Clock{Poll: time.Millisecond, Now: time.Now, Sleep: proc.Sleep})
	r.table.hosts = hostEntries(r.table.forge, stateFolder(r.opts.StateDir), r.table.runLog, h, quick)

	r.deps = depsOn(r.cfg, r.opts, newLogins(r.cfg, r.opts), r.table)
	r.deps.Clock.Poll = swarmPoll

	for _, edit := range edits {
		edit(&r.deps)
	}

	r.engine, err = flow.NewEngine(t.Context(), withModules(r.opts), r.deps)
	require.NoError(t, err)
	require.NoError(t, r.engine.Launch())
	t.Cleanup(func() { require.NoError(t, r.engine.Shutdown(t.Context())) })
}

// attempt runs the item once and returns the error of the run.
func (r *shellRun) attempt(t *testing.T) error {
	t.Helper()

	_, err := r.deps.Trees.Ensure(t.Context(), "p", "12", "", "")
	require.NoError(t, err)

	_, err = r.engine.RunFile("12", "p", r.file, flow.RunSandbox(model.SandboxOff))

	return err
}

// cancel ends the stopped run of the item, as the cancel command does, so that the next attempt is a new run.
func (r *shellRun) cancel(t *testing.T) {
	t.Helper()

	client, err := flow.OpenClient(t.Context(), withModules(r.opts), releaseDeps(r.cfg, r.opts, r.table))
	require.NoError(t, err)
	require.NoError(t, client.Cancel("12"))
	require.NoError(t, client.Close())
}

func TestRemoteCommand_AfterAGreenGateTheMutationScriptOfTheRepositoryRunsAtTheHeadOfTheCandidateBesideAnUnrelatedClone(t *testing.T) {
	t.Setenv("ENGINE_TOKEN", "secret")

	h := newShellHost(t)
	stray := strayClone(t, h)
	before := hostGit(t, stray, "rev-parse", "HEAD")

	run := newShellRun(t, h, `
command(name = "implement", run = ["sh", CANDIDATE, SOURCE])
tested = gate()
if not tested.passed:
    fail(tested.report)
run = command(name = "mutation", run = ["sh", "scripts/mutate.sh", "origin/main"], host = "build", slots = "mutation", at = tested.head)
if run.rc != 0 or run.stdout != "at %s\nbase origin/main\ntoken=none\n" % tested.head:
    fail("rc=%d %s%s" % (run.rc, run.stdout, run.stderr))
command(name = "same", run = ["sh", "-c", "test \"$(git rev-parse HEAD)\" = " + tested.head])
`)

	require.NoError(t, run.attempt(t), "the clone of another project does not end the run")
	assert.NotEqual(t, hostGit(t, run.source, "rev-parse", "main"), hostGit(t, run.source, "rev-parse", "candidate"), "control: the candidate is not the base")
	assert.Equal(t, before, hostGit(t, stray, "rev-parse", "HEAD"), "the clone of another project stays")

	left, err := filepath.Glob(filepath.Join(h.root(), "beehest-gate-*"))
	require.NoError(t, err)
	assert.Empty(t, left, "each job deletes its clone")
}

func TestRemoteCommand_AJobWithNoCommitReadsTheWholeWorkRootAndTheErrorOfTheJobComesFirst(t *testing.T) {
	t.Parallel()

	h := newShellHost(t)
	stray := strayClone(t, h)
	run := newShellRun(t, h, `
command(name = "work", run = ["sh", "-c", "git init -q own && git -C own -c user.name=t -c user.email=t@example.test commit -q --allow-empty -m w; echo the job broke; exit 4"], host = "build", slots = "mutation")
`)

	err := run.attempt(t)

	require.ErrorContains(t, err, notBanked)
	require.ErrorContains(t, err, filepath.Join(h.root(), "own"))
	require.ErrorContains(t, err, stray, "the refusal names the path of each repository")

	job, refusal := strings.Index(err.Error(), "the job broke"), strings.Index(err.Error(), notBanked)
	assert.GreaterOrEqual(t, job, 0, err.Error())
	assert.Less(t, job, refusal, "the error of the job comes before the refusal")
}

// jobClone makes the folder of another job below the work root, with a clone whose commit is on no remote, and returns the clone. A job that runs holds the lock of its folder.
func jobClone(t *testing.T, h shellHost, runs bool) string {
	t.Helper()

	folder := filepath.Join(h.root(), "beehest-gate-other-abc")
	clone := filepath.Join(folder, "tree")
	require.NoError(t, os.MkdirAll(clone, 0o700))
	hostGit(t, clone, "init", "-q")
	hostGit(t, clone, "commit", "-q", "--allow-empty", "-m", "work of another job")
	require.NoError(t, os.WriteFile(filepath.Join(folder, model.JobMarker), nil, 0o600))

	if runs {
		lock, err := os.Open(folder) //nolint:gosec // a folder of the test
		require.NoError(t, err)
		require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
		t.Cleanup(func() { assert.NoError(t, lock.Close()) })
	}

	return clone
}

func TestRemoteCommand_AJobWithNoCommitIsRefusedForTheCloneOfAnotherJobOnlyWhenThatJobIsGone(t *testing.T) {
	t.Parallel()

	for name, runs := range map[string]bool{"the_other_job_runs": true, "the_other_job_was_killed": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newShellHost(t)
			clone := jobClone(t, h, runs)
			run := newShellRun(t, h, `
command(name = "work", run = ["sh", "-c", "echo ran >> jobs"], host = "build", slots = "mutation")
`)

			err := run.attempt(t)

			jobs, readErr := os.ReadFile(filepath.Join(h.root(), "jobs"))
			require.NoError(t, readErr)
			assert.Equal(t, "ran\n", string(jobs), "control: the job ran")

			if runs {
				require.NoError(t, err, "the other job answers for its clone")
			} else {
				require.ErrorContains(t, err, notBanked, "no job answers for the clone of a job that is gone")
				assert.ErrorContains(t, err, clone)
			}
		})
	}
}

func TestRemoteCommand_ANewAttemptIsRefusedAgainForTheWorkOfTheAttemptBefore(t *testing.T) {
	t.Parallel()

	h := newShellHost(t)
	run := newShellRun(t, h, `
command(name = "work", run = ["sh", "-c", "test -d own || { git init -q own && git -C own -c user.name=t -c user.email=t@example.test commit -q --allow-empty -m w; }; echo ran >> jobs"], host = "build", slots = "mutation")
`)

	require.ErrorContains(t, run.attempt(t), notBanked)
	run.cancel(t)

	second := run.attempt(t)

	jobs, err := os.ReadFile(filepath.Join(h.root(), "jobs"))
	require.NoError(t, err)
	assert.Equal(t, "ran\nran\n", string(jobs), "control: the job ran in both attempts")
	require.ErrorContains(t, second, notBanked)
	assert.ErrorContains(t, second, filepath.Join(h.root(), "own"))
}

func TestRemoteCommand_AJobWithNoCommitIsRefusedForWorkThatAnEarlierJobLeftOutsideItsClone(t *testing.T) {
	t.Parallel()

	h := newShellHost(t)
	run := newShellRun(t, h, `
command(name = "implement", run = ["sh", CANDIDATE, SOURCE])
tested = gate()
side = command(name = "side", run = ["sh", "-c", "git init -q $HOME/work/side && git -C $HOME/work/side -c user.name=t -c user.email=t@example.test commit -q --allow-empty -m w"], host = "build", slots = "mutation", at = tested.head)
if side.rc != 0:
    fail(side.stdout)
command(name = "later", run = ["true"], host = "build", slots = "mutation")
`)

	err := run.attempt(t)

	require.ErrorContains(t, err, notBanked)
	require.ErrorContains(t, err, `command "later"`, "the third job is refused")
	assert.ErrorContains(t, err, filepath.Join(h.root(), "side"))
}
