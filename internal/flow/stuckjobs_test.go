package flow

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stuckJobKinds are the bodies of a run whose job is a command.
var stuckJobKinds = map[string]string{"a slot command": slotJob + "\n", "a command with a host and no slots": hostJob + "\n"}

// stuckJob is a harness for a run of the item whose first job does not stop after its cancel, until the test closes stops.
func stuckJob(t *testing.T, h *harness, item string) *jobRig {
	t.Helper()

	rig := newJobRig(h, 2, nil, item)
	rig.job.stops = make(chan struct{})
	h.jobStop = 300 * time.Millisecond

	return rig
}

// failsAfterAResume cancels the item while its job runs and resumes it while the program still runs. It returns the error of the resumed run.
func (r *jobRig) failsAfterAResume(t *testing.T, client *Client, engine *Engine, file string) error {
	t.Helper()

	done := make(chan error, 1)

	go func() {
		_, err := engine.RunFile(testItem, testProject, file, modeOff())
		done <- err
	}()

	require.NoError(t, r.job.started(t.Context()))
	require.NoError(t, client.Cancel(testItem))
	waitOn(t, condition(func() bool { r.h.tick(t); return r.job.cutOff.Load() }))
	t.Logf("the canceled run: %v", receive(t, done))
	require.NoError(t, client.Resume(testItem))

	return passError(t, client, testRun)
}

// A merge and a command job run again after a resume once the program stopped: the error names that command, and it works.
func TestHints_ACommandJobThatDidNotStopRunsAgainAfterTheResumeThatTheErrorNames(t *testing.T) {
	t.Parallel()

	for kind, body := range stuckJobKinds {
		for name, restart := range map[string]bool{"same process": false, "new process": true} {
			t.Run(kind+", "+name, func(t *testing.T) {
				t.Parallel()

				h := newHarness(t)
				rig := stuckJob(t, h, testItem)
				engine, client := h.engine(t), h.client(t, testVersion)
				file := writeFlow(t, "def main(item):\n"+body)

				failed := rig.failsAfterAResume(t, client, engine, file)
				require.ErrorContains(t, failed, "did not stop within 300ms, so it does not start again. Stop the program of the job. Run beehest resume 12")
				require.Equal(t, []string{"resume " + testItem}, namedCommands(failed), "%v", failed)
				assert.Equal(t, int32(1), rig.job.runs.Load(), "no second job starts beside the first")

				close(rig.job.stops)
				waitOn(t, condition(rig.job.ended.Load))

				if restart {
					require.NoError(t, engine.Shutdown(t.Context()))
					engine = h.engine(t)
				}

				follow(t, engine, client, testItem, file, namedCommands(failed))
				assert.Equal(t, int32(2), rig.job.runs.Load(), "the job starts again")
			})
		}
	}
}

// startsAgainAfterThePass cancels the pass while its job runs on, stops the program and follows the refusal of the resume. No second job starts before that.
func (r *jobRig) startsAgainAfterThePass(t *testing.T, client *Client, engine *Engine, file string) {
	t.Helper()

	_, err := engine.RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err)
	require.NoError(t, r.job.started(t.Context()))
	require.NoError(t, client.CancelRun(testPass))
	waitOn(t, condition(func() bool { r.h.tick(t); return r.job.cutOff.Load() }))

	refused := client.Resume(testRound)
	require.Error(t, refused)
	require.Equal(t, []string{"run " + testRound}, namedCommands(refused), "%v", refused)
	assert.Equal(t, int32(1), r.job.runs.Load(), "no second job starts beside the first")

	close(r.job.stops)
	waitOn(t, condition(func() bool { r.h.tick(t); return r.job.ended.Load() }))
	follow(t, engine, client, testRound, file, namedCommands(refused))
}

// A pass does not resume. The refusal of the resume names the command that starts the job again.
func TestHints_ACommandJobOfACanceledPassStartsAgainInTheNextPass(t *testing.T) {
	t.Parallel()

	for kind, body := range stuckJobKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			h := roundOfNoRepository(t)
			rig := stuckJob(t, h, testRound)
			engine, client := h.engine(t), h.client(t, testVersion)

			rig.startsAgainAfterThePass(t, client, engine, writeFlow(t, "def main(item):\n"+inPass(body)))
			assert.Equal(t, int32(2), rig.job.runs.Load(), "the job starts again")
		})
	}
}

// stuckMerge is a harness for a run of the item whose first merge does not stop after its cancel.
type stuckMerge struct {
	*jobRig

	start  func() *Engine
	client *Client
	world  *landWorld
	body   string
	merged []string
}

// newStuckMerge builds the harness over a repository with one pull request. body is the workflow text that merges it.
func newStuckMerge(t *testing.T, item string) *stuckMerge {
	t.Helper()

	const member = "3"

	batch := newBatchRig(t)
	rig := stuckJob(t, batch.h, item)
	pull := shipPull(t, batch.heads[member], map[string]any{"baseRefName": "main", "headRefName": member})
	world := &landWorld{shipWorld: &shipWorld{pull: pull}, repo: batch.repo}
	batch.foldOf(member)

	return &stuckMerge{
		jobRig: rig,
		start: func() *Engine {
			return launchedWith(t, batch.h, func(deps *Deps) {
				deps.Batch, deps.Gate = headIntents{repoHost: batch.host, heads: batch.heads}, batch.gate
				deps.Merge = cutMerger{forgeMerger: &forgeMerger{worlds: map[string]*landWorld{member: world}, lines: map[string][]string{}}, cut: member, job: rig.job}
			})
		},
		client: batch.h.client(t, testVersion),
		world:  world,
		body: `    g = gate(name = "g")
    merge(members = [struct(item = "3", head = "` + batch.heads[member] + `", closes = [])], base = "main", repo = "o/r", gate = g, own = {"logins": ["` + shipOwner + `"], "emails": ["` + shipMail + `"]}, name = "b")
`,
		merged: []string{fmt.Sprintf("MergePR %d %s", testPull, batch.heads[member])},
	}
}

func TestHints_AMergeThatDidNotStopRunsAgainAfterTheResumeThatTheErrorNames(t *testing.T) {
	t.Parallel()

	for name, restart := range map[string]bool{"same process": false, "new process": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newStuckMerge(t, testItem)
			engine, file := rig.start(), writeFlow(t, "def main(item):\n"+rig.body)

			failed := rig.failsAfterAResume(t, rig.client, engine, file)
			require.ErrorContains(t, failed, "did not stop within 300ms, so it does not start again. Stop the program of the job. Run beehest resume 12")
			require.Equal(t, []string{"resume " + testItem}, namedCommands(failed), "%v", failed)

			close(rig.job.stops)
			waitOn(t, condition(rig.job.ended.Load))

			if restart {
				require.NoError(t, engine.Shutdown(t.Context()))
				engine = rig.start()
			}

			follow(t, engine, rig.client, testItem, file, namedCommands(failed))
			assert.Equal(t, rig.merged, rig.world.writes, "the forge is asked to merge once")
		})
	}
}

func TestHints_AMergeOfACanceledPassStartsAgainInTheNextPass(t *testing.T) {
	t.Parallel()

	rig := newStuckMerge(t, testRound)
	rig.startsAgainAfterThePass(t, rig.client, rig.start(), writeFlow(t, "def main(item):\n"+inPass(rig.body)))
	assert.Equal(t, rig.merged, rig.world.writes, "the forge is asked to merge once")
}
