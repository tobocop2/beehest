package host_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// warnings is the log of a look, and the option that fills it.
func warnings() (*bytes.Buffer, host.ScanOption) {
	log := &bytes.Buffer{}

	return log, host.WithLostWarnings(tool("sh"), slog.New(slog.NewTextHandler(log, nil)))
}

// killedJob is a root with the folder of a killed job. It returns the root, the folder, its clone and the commit of the clone.
func killedJob(t *testing.T) (root, folder, clone, tip string) {
	t.Helper()

	root, _ = workRoot(t)
	folder, clone = jobFolderIn(t, root, "beehest-gate-dead-1")

	return root, folder, clone, git(t, clone, "rev-parse", "HEAD")
}

// atLists runs each hook once, before the list of repositories that its number names: 2 is the second list.
func atLists(hooks map[int]func()) before {
	lists := 0

	return before{Runner: tool("find"), hook: func([]string) {
		lists++
		if hook := hooks[lists]; hook != nil {
			hook()
		}
	}}
}

// atSecondList runs the hook once, before the second list of repositories.
func atSecondList(hook func()) before { return atLists(map[int]func(){2: hook}) }

// remoteOf gives the clone a remote with a host part, which the git of every folder reaches, and returns the bare repository behind it.
func remoteOf(t *testing.T, clone, url string) string {
	t.Helper()

	remote := filepath.Join(t.TempDir(), "remote.git")
	git(t, t.TempDir(), "init", "--bare", remote)

	config := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(config, []byte("[url \""+remote+"\"]\n\tinsteadOf = "+url+"\n"), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	git(t, clone, "remote", "add", "origin", url)

	return remote
}

func TestBankAfterJob_WarnsOfACommitThatGoesAwayBetweenTwoLooks(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, folder, clone, tip := killedJob(t)
	log, warn := warnings()
	deletes := atSecondList(func() { require.NoError(t, os.RemoveAll(folder)) })

	require.NoError(t, host.BankAfterJob(t.Context(), tool("git"), deletes, tool("sh"), root, "", warn))

	assert.Equal(t, 1, strings.Count(log.String(), "level=WARN"), log.String())
	assert.Contains(t, log.String(), "repository="+clone+" commit="+tip)
}

func TestBankFolder_WarnsOfACommitThatGoesAwayBetweenTwoLooks(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	_, folder, clone, tip := killedJob(t)
	log, warn := warnings()
	deletes := atSecondList(func() { require.NoError(t, os.RemoveAll(folder)) })

	// The list of the second look runs in a folder that is gone, so a third look answers.
	err := host.BankFolder(t.Context(), tool("git"), deletes, tool("test"), folder, "", warn)

	require.ErrorContains(t, err, folder, "control: the folder is gone at the end")
	require.NotErrorIs(t, err, host.ErrUnbanked)
	assert.Contains(t, log.String(), "repository="+clone+" commit="+tip)
}

func TestBankAfterJob_WarnsOfAGoneCommitAlsoWhenItRefusesForAnother(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, folder, _, tip := killedJob(t)
	_, stays := jobFolderIn(t, root, "person")
	require.NoError(t, os.Remove(filepath.Join(root, "person", model.JobMarker)))
	commit(t, stays, "only here")

	log, warn := warnings()
	deletes := atSecondList(func() { require.NoError(t, os.RemoveAll(folder)) })

	err := host.BankAfterJob(t.Context(), tool("git"), deletes, tool("sh"), root, "", warn)

	require.ErrorContains(t, err, stays)
	assert.Equal(t, 1, strings.Count(log.String(), "level=WARN"), "the commit that stays gets no warning: %s", log.String())
	assert.Contains(t, log.String(), "commit="+tip)
}

func TestBankAfterJob_WarnsOnceOfACommitThatTwoLooksNamed(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, folder, _, tip := killedJob(t)
	log, warn := warnings()
	between := atLists(map[int]func(){
		2: func() {
			_, other := jobFolderIn(t, root, "person")
			require.NoError(t, os.Remove(filepath.Join(root, "person", model.JobMarker)))
			commit(t, other, "only here")
		},
		3: func() { require.NoError(t, os.RemoveAll(folder)) },
	})

	require.ErrorIs(t, host.BankAfterJob(t.Context(), tool("git"), between, tool("sh"), root, "", warn), host.ErrUnbanked)
	assert.Equal(t, 1, strings.Count(log.String(), "commit="+tip), log.String())
}

// deadlines is sh on the host, and keeps the deadline of each call that asks a remote for a commit.
type deadlines struct {
	proc.Runner
	of *[]time.Time
}

func (d deadlines) Run(ctx context.Context, args []string) model.CommandResult {
	if strings.Contains(strings.Join(args, " "), " fetch ") {
		deadline, _ := ctx.Deadline()
		*d.of = append(*d.of, deadline)
	}

	return d.Runner.Run(ctx, args)
}

func TestBankAfterJob_AsksTheRemotesOfOneRepositoryInsideOneBudget(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, folder, clone, _ := killedJob(t)
	remoteOf(t, clone, originURL+".other")
	git(t, clone, "checkout", "-b", "second")
	commit(t, clone, "on a second branch")

	var asked []time.Time

	log := &bytes.Buffer{}
	warn := host.WithLostWarnings(deadlines{Runner: tool("sh"), of: &asked}, slog.New(slog.NewTextHandler(log, nil)))
	deletes := atSecondList(func() { require.NoError(t, os.RemoveAll(folder)) })

	require.NoError(t, host.BankAfterJob(t.Context(), tool("git"), deletes, tool("sh"), root, "", warn))

	assert.Equal(t, 2, strings.Count(log.String(), "level=WARN"), log.String())
	require.Len(t, asked, 2, "control: each commit is asked for")
	assert.Equal(t, asked[0], asked[1])
}

func TestBankAfterJob_WarnsOfNoCommitThatARemoteGivesBack(t *testing.T) { //nolint:paralleltest // sets the git environment
	for name, push := range map[string]func(t *testing.T, clone string){ //nolint:paralleltest // each subtest sets the git environment
		"the_tip_of_a_branch": func(t *testing.T, clone string) {
			t.Helper()
			git(t, clone, "push", "origin", "HEAD:refs/heads/done")
		},
		"below_the_tip_of_a_branch": func(t *testing.T, clone string) {
			t.Helper()
			commit(t, clone, "on top")
			git(t, clone, "push", "origin", "HEAD:refs/heads/done")
		},
	} {
		for folderStays, gone := range map[string]bool{"_and_the_folder_stays": false, "_and_the_folder_goes": true} {
			t.Run(name+folderStays, func(t *testing.T) {
				isolate(t)

				root, folder, clone, _ := killedJob(t)
				remoteOf(t, clone, originURL+".other")

				log, warn := warnings()
				between := atSecondList(func() {
					push(t, clone)

					if gone {
						require.NoError(t, os.RemoveAll(folder))
					}
				})

				require.NoError(t, host.BankAfterJob(t.Context(), tool("git"), between, tool("sh"), root, "", warn))
				assert.Empty(t, log.String())
			})
		}
	}
}

func TestBankAfterJob_WarnsOfNoCommitThatItPushedToThePrivateRemote(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, folder, clone, tip := killedJob(t)
	private := remoteOf(t, clone, privateURL)
	git(t, clone, "remote", "remove", "origin")

	// The folder goes away after the push, before the look reads the repository again.
	pushed := false
	after := before{Runner: tool("git"), hook: func(args []string) {
		if pushed && slices.Contains(args, filepath.Join(folder, "tree")) {
			require.NoError(t, os.RemoveAll(folder))

			pushed = false
		}

		pushed = pushed || slices.Contains(args, "push")
	}}
	log, warn := warnings()

	require.NoError(t, host.BankAfterJob(t.Context(), after, tool("find"), tool("sh"), root, privateURL, warn))

	assert.NoDirExists(t, folder, "control")
	assert.Equal(t, []string{bankedRef(tip)}, refsOf(t, private), "control: the look pushed")
	assert.Empty(t, log.String())
}

func TestBankAfterJob_ACanceledLookWritesNoWarning(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, folder, _, _ := killedJob(t)
	ctx, cancel := context.WithCancel(t.Context())
	log, warn := warnings()
	ends := atSecondList(func() {
		require.NoError(t, os.RemoveAll(folder))
		cancel()
	})

	require.Error(t, host.BankAfterJob(ctx, tool("git"), ends, tool("sh"), root, "", warn))
	assert.Empty(t, log.String(), "the look cannot ask a remote, so it does not say that the commit is lost")
}

// dropped answers as ssh does for a machine that is gone, once *down is set.
type dropped struct {
	proc.Runner
	down *bool
}

func (d dropped) Run(ctx context.Context, args []string) model.CommandResult {
	if *d.down {
		return model.CommandResult{ExitCode: 255, Stderr: "ssh: connect to host build: Connection timed out"}
	}

	return d.Runner.Run(ctx, args)
}

func TestBankAfterJob_WritesNoWarningForAMachineThatGoesAwayAfterTheFirstList(t *testing.T) { //nolint:paralleltest // sets the git environment
	for name, look := range map[string]func(ctx context.Context, git, find, probe proc.Runner, root, folder string, warn host.ScanOption) error{ //nolint:paralleltest // each subtest sets the git environment
		"the_work_root": func(ctx context.Context, git, find, probe proc.Runner, root, _ string, warn host.ScanOption) error {
			return host.BankAfterJob(ctx, git, find, probe, root, "", warn)
		},
		"the_folder_of_a_job": func(ctx context.Context, git, find, _ proc.Runner, _, folder string, warn host.ScanOption) error {
			return host.BankFolder(ctx, git, find, tool("test"), folder, "", warn)
		},
	} {
		t.Run(name, func(t *testing.T) {
			isolate(t)

			root, folder, clone, tip := killedJob(t)
			down := false
			find := dropped{Runner: atLists(map[int]func(){2: func() { down = true }}), down: &down}
			shell := dropped{Runner: tool("sh"), down: &down}
			log := &bytes.Buffer{}
			warn := host.WithLostWarnings(shell, slog.New(slog.NewTextHandler(log, nil)))

			require.Error(t, look(t.Context(), dropped{Runner: tool("git"), down: &down}, find, shell, root, folder, warn))

			assert.True(t, down, "control: the link dropped during the look")
			assert.Equal(t, tip, git(t, clone, "rev-parse", "HEAD"), "control: the commit is there")
			assert.Empty(t, log.String())
		})
	}
}

// hungRemote is sh on a host whose remote never answers a fetch.
type hungRemote struct{ proc.Runner }

func (h hungRemote) Run(ctx context.Context, args []string) model.CommandResult {
	if strings.Contains(strings.Join(args, " "), " fetch ") {
		<-ctx.Done()

		return model.CommandResult{ExitCode: model.ExitTimedOut, TimedOut: true}
	}

	return h.Runner.Run(ctx, args)
}

// prune drops main from the clone, so that the repository holds its commits no more.
func prune(t *testing.T, clone string) {
	t.Helper()
	git(t, clone, "branch", "-D", "main")
	git(t, clone, "reflog", "expire", "--expire=now", "--all")
	git(t, clone, "gc", "-q", "--prune=now")
}

func TestBankAfterJob_AHungRemoteHidesNoAnswerOfTheRepository(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _, clone, first := killedJob(t)
	git(t, clone, "branch", "older")
	commit(t, clone, "second")
	second := git(t, clone, "rev-parse", "HEAD")
	git(t, clone, "checkout", "-q", "--orphan", "zzz")
	commit(t, clone, "stays")
	stays := git(t, clone, "rev-parse", "HEAD")
	remoteOf(t, clone, originURL+".other")

	gone := atSecondList(func() {
		git(t, clone, "branch", "-D", "older")
		prune(t, clone)
	})
	log := &bytes.Buffer{}
	warn := host.WithLostWarnings(hungRemote{tool("sh")}, slog.New(slog.NewTextHandler(log, nil)))

	err := host.BankAfterJob(t.Context(), tool("git"), gone, tool("sh"), root, "", warn, host.WithRepoBudget(3*time.Second))

	require.ErrorIs(t, err, host.ErrUnbanked, "control: one commit stays")
	assert.Equal(t, 2, strings.Count(log.String(), "could not be asked"), log.String())
	assert.Contains(t, log.String(), "commit="+first)
	assert.Contains(t, log.String(), "commit="+second)
	assert.NotContains(t, log.String(), stays)
}

func TestBankAfterJob_SaysWhetherEachRemoteAnswered(t *testing.T) { //nolint:paralleltest // sets the git environment
	for name, test := range map[string]struct { //nolint:paralleltest // each subtest sets the git environment
		answers bool
		says    string
	}{
		"the_remote_answers_that_it_has_no_such_commit": {answers: true, says: "no remote of its repository gives it back"},
		"the_remote_does_not_answer":                    {answers: false, says: "could not be asked"},
	} {
		t.Run(name, func(t *testing.T) {
			isolate(t)

			root, folder, clone, _ := killedJob(t)
			remote := remoteOf(t, clone, originURL+".other")
			log, warn := warnings()
			between := atSecondList(func() {
				require.NoError(t, os.RemoveAll(folder))

				if !test.answers {
					require.NoError(t, os.RemoveAll(remote))
				}
			})

			require.NoError(t, host.BankAfterJob(t.Context(), tool("git"), between, tool("sh"), root, "", warn))

			assert.Equal(t, 1, strings.Count(log.String(), "level=WARN"), log.String())
			assert.Contains(t, log.String(), test.says)
		})
	}
}

func TestBankAfterJob_WritesNoWarningForARepositoryThatCannotBeRead(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _, clone, _ := killedJob(t)
	git(t, root, "init")
	log, warn := warnings()
	// The folder of the clone stays. git cannot read a repository with no HEAD, and the repository around the work root does not answer for it.
	breaks := atSecondList(func() { require.NoError(t, os.Remove(filepath.Join(clone, ".git", "HEAD"))) })

	require.NoError(t, host.BankAfterJob(t.Context(), tool("git"), breaks, tool("sh"), root, "", warn))
	assert.Empty(t, log.String())
}

func TestBankAfterJob_AsksARemoteForASha256Commit(t *testing.T) {
	isolate(t)

	root, _ := workRoot(t)
	folder := filepath.Join(root, "beehest-gate-dead-256")
	clone := filepath.Join(folder, "tree")
	require.NoError(t, os.MkdirAll(clone, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(folder, model.JobMarker), nil, 0o600))
	git(t, clone, "init", "--object-format=sha256")
	commit(t, clone, "work")
	remote := filepath.Join(t.TempDir(), "remote.git")
	git(t, t.TempDir(), "init", "--bare", "--object-format=sha256", remote)
	config := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(config, []byte("[url \""+remote+"\"]\n\tinsteadOf = "+originURL+".256\n"), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	git(t, clone, "remote", "add", "origin", originURL+".256")

	log, warn := warnings()
	between := atSecondList(func() {
		git(t, clone, "push", "-q", "origin", "HEAD:refs/heads/done")
		require.NoError(t, os.RemoveAll(folder))
	})

	require.NoError(t, host.BankAfterJob(t.Context(), tool("git"), between, tool("sh"), root, "", warn))
	assert.Empty(t, log.String())
}

// cancelingRemote is sh on a host whose remote ends the call of the engine when it is asked.
type cancelingRemote struct {
	proc.Runner
	cancel context.CancelFunc
}

func (c cancelingRemote) Run(ctx context.Context, args []string) model.CommandResult {
	if strings.Contains(strings.Join(args, " "), " fetch ") {
		c.cancel()
	}

	return c.Runner.Run(ctx, args)
}

func TestBankAfterJob_WritesNoWarningWhenTheCallIsCanceledWhileARemoteIsAsked(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, folder, clone, _ := killedJob(t)
	remoteOf(t, clone, originURL+".other")
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	log := &bytes.Buffer{}
	warn := host.WithLostWarnings(cancelingRemote{Runner: tool("sh"), cancel: cancel}, slog.New(slog.NewTextHandler(log, nil)))
	between := atSecondList(func() { require.NoError(t, os.RemoveAll(folder)) })

	require.NoError(t, host.BankAfterJob(ctx, tool("git"), between, tool("sh"), root, "", warn))

	require.ErrorIs(t, ctx.Err(), context.Canceled, "control: the remote was asked")
	assert.Empty(t, log.String())
}
