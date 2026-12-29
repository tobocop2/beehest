package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// sharedURL is the address of the remote of the killed job's clone. The host reaches the bare repository behind it.
const sharedURL = "git@example.test:org/repo.git"

// otherRemote gives the clone of another job a remote that the host reads, and returns its bare repository.
func otherRemote(t *testing.T, h shellHost, clone string) string {
	t.Helper()

	remote := filepath.Join(realTemp(t), "remote.git")
	hostGit(t, h.home, "init", "-q", "--bare", remote)
	require.NoError(t, os.WriteFile(filepath.Join(h.home, ".gitconfig"), fmt.Appendf(nil, "[url %q]\n\tinsteadOf = %s\n", remote, sharedURL), 0o600))
	hostGit(t, clone, "remote", "add", "origin", sharedURL)

	return remote
}

// beforeSecondLook runs the script on the host, once, before the second list of repositories that a look makes.
func beforeSecondLook(t *testing.T, h shellHost, script string) {
	t.Helper()

	find, err := exec.LookPath("find")
	require.NoError(t, err)

	bin, _, _ := strings.Cut(h.path, ":")
	require.NoError(t, exectest.Write(filepath.Join(bin, "find"), `#!/bin/sh
if [ "$1" = -H ]; then
  echo x >> "$HOME/looks"
  if [ "$(wc -l < "$HOME/looks")" -eq 2 ]; then
`+script+`
  fi
fi
exec `+find+` "$@"
`))
}

// warningsOf returns the lines of the log of the run that name the commit.
func warningsOf(t *testing.T, r shellRun, commit string) []string {
	t.Helper()

	log, err := os.ReadFile(filepath.Join(r.opts.StateDir, "flow.log"))
	require.NoError(t, err)

	var found []string

	for _, line := range strings.Split(string(log), "\n") {
		if strings.Contains(line, commit) {
			found = append(found, line)
		}
	}

	return found
}

func TestRemoteCommand_ACommitThatALookNamedAndThatGoesAwayIsInTheLogOfTheRun(t *testing.T) {
	t.Parallel()

	const (
		folder = `"$HOME/work/beehest-gate-other-abc"`
		away   = `mv ` + folder + ` "$HOME/gone"`
		push   = `git -C ` + folder + `/tree push -q ` + sharedURL + ` HEAD:refs/heads/done`
		goOn   = `git -C ` + folder + `/tree -c user.name=t -c user.email=t@example.test commit -q --allow-empty -m next`
	)

	for name, test := range map[string]struct {
		between string
		lost    bool
	}{
		"the_next_job_deletes_the_folder":      {between: away, lost: true},
		"the_commit_reaches_a_remote":          {between: push},
		"its_job_pushes_and_deletes":           {between: push + "\n" + away},
		"its_job_pushes_a_later_commit_on_top": {between: goOn + "\n" + push + "\n" + away},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newShellHost(t)
			clone := jobClone(t, h, false)
			commit := hostGit(t, clone, "rev-parse", "HEAD")
			otherRemote(t, h, clone)
			beforeSecondLook(t, h, test.between)

			run := newShellRun(t, h, `
command(name = "work", run = ["sh", "-c", "echo ran >> jobs"], host = "build", slots = "mutation")
`)
			run.table.runLog.use(run.engine.Logger())

			require.NoError(t, run.attempt(t), "the step passes")

			looks, err := os.ReadFile(filepath.Join(h.home, "looks"))
			require.NoError(t, err)
			require.Greater(t, strings.Count(string(looks), "x"), 1, "control: the look found the commit and looked again")

			warnings := warningsOf(t, run, commit)
			if !test.lost {
				assert.Empty(t, warnings, "the commit is on a remote")

				return
			}

			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], "WARN")
			assert.Contains(t, warnings[0], clone)
		})
	}
}

// resume reopens the stopped run of the item, as the resume command does, so that the next attempt continues it.
func (r *shellRun) resume(t *testing.T) {
	t.Helper()

	client, err := flow.OpenClient(t.Context(), withModules(r.opts), releaseDeps(r.cfg, r.opts, r.table))
	require.NoError(t, err)
	require.NoError(t, client.Resume("12"))
	require.NoError(t, client.Close())
}

// laterFailsOnce runs the programs of the engine, except the program whose last word is later: it does not start the first time, so no record holds its end.
type laterFailsOnce struct {
	engineCommands
	calls *atomic.Int32
}

func (c laterFailsOnce) Run(ctx context.Context, request flow.CommandRequest) (flow.CommandOutput, error) {
	if request.Run[len(request.Run)-1] != "later" {
		return c.engineCommands.Run(ctx, request)
	}

	if c.calls.Add(1) == 1 {
		return flow.CommandOutput{}, errors.New("the later step did not start")
	}

	return flow.CommandOutput{}, nil
}

func TestRemoteCommand_AResumeDoesNotWarnAgainForACommitThatWentAway(t *testing.T) {
	t.Parallel()

	storetest.OnEachBackend(t, func(t *testing.T, database config.Database) {
		t.Helper()

		h := newShellHost(t)
		clone := jobClone(t, h, false)
		commit := hostGit(t, clone, "rev-parse", "HEAD")
		beforeSecondLook(t, h, `mv "$HOME/work/beehest-gate-other-abc" "$HOME/gone"`)

		calls := &atomic.Int32{}
		run := newShellRunOn(t, h, `
command(name = "work", run = ["sh", "-c", "echo ran >> jobs"], host = "build", slots = "mutation")
command(name = "later", run = ["true", "later"])
`, database, func(deps *flow.Dependencies) {
			commands, ok := deps.Commands.(engineCommands)
			require.True(t, ok)
			deps.Commands = laterFailsOnce{engineCommands: commands, calls: calls}
		})
		run.table.runLog.use(run.engine.Logger())

		require.ErrorContains(t, run.attempt(t), "the later step did not start")
		require.Len(t, warningsOf(t, run, commit), 1)

		// The engine takes up the reopened run by itself.
		run.resume(t)
		require.Eventually(t, func() bool { return calls.Load() == 2 }, time.Minute, 10*time.Millisecond, "control: the resume ran the script again, past the step on the host")

		jobs, err := os.ReadFile(filepath.Join(h.root(), "jobs"))
		require.NoError(t, err)
		assert.Equal(t, "ran\n", string(jobs), "control: the step on the host is from the record")
		assert.Len(t, warningsOf(t, run, commit), 1)
	})
}
