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
