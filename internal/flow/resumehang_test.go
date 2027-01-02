package flow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// cutOnce is a job that hangs the first time that it runs, until a cancel cuts it off. Every later run ends at once.
// With stops set, the first run is still running after the cut, until the test closes stops.
type cutOnce struct {
	runs   atomic.Int32
	cutOff atomic.Bool
	ended  atomic.Bool
	// twice is set when a later run starts while the first one still runs.
	twice atomic.Bool
	// beside is set when a job of another item starts while the first run still runs after its cut.
	beside atomic.Bool
	stops  chan struct{}
}

func (j *cutOnce) run(ctx context.Context) error {
	if j.runs.Add(1) > 1 {
		if !j.ended.Load() {
			j.twice.Store(true)
		}

		return nil
	}

	defer j.ended.Store(true)
	<-ctx.Done()
	j.cutOff.Store(true)

	if j.stops != nil {
		<-j.stops
	}

	return ctx.Err()
}

// started waits until the job runs, so the step that follows it cancels a job that is in flight.
func (j *cutOnce) started(ctx context.Context) error {
	for j.runs.Load() == 0 && ctx.Err() == nil {
		_ = pause(ctx, 5*time.Millisecond) //nolint:errcheck // the loop reads the end of the context
	}

	return ctx.Err()
}

// cutHostJobs is a host that counts the submits of each item. The first wait for the job of the cut item hangs until a cancel cuts it off.
type cutHostJobs struct {
	cut     string
	job     *cutOnce
	mu      sync.Mutex
	submits map[string]int
}

func (h *cutHostJobs) Submit(_ context.Context, request CommandRequest) (model.JobID, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.submits[request.Item]++

	return model.JobID("job-" + request.Item), nil
}

func (h *cutHostJobs) Await(ctx context.Context, request CommandRequest, _ model.JobID) (CommandOutput, error) {
	if request.Item != h.cut {
		return CommandOutput{}, nil
	}

	return CommandOutput{}, h.job.run(ctx)
}

func (h *cutHostJobs) submitted() map[string]int {
	h.mu.Lock()
	defer h.mu.Unlock()

	out := map[string]int{}
	for item, count := range h.submits {
		out[item] = count
	}

	return out
}

// jobRound is the text of a round whose items build and then run job. The round holds its gather back until the last item is in that job.
func jobRound(items []string, head, job string) string {
	return head + `def worker(item):
    command(name = "build", run = ["build"])
` + job + `
def main(item):
    fan = spawn(items = ["` + strings.Join(items, `", "`) + `"], entry = "worker", name = "fan")
    command(name = "hold", run = ["hold"])
    gather(fan.runs, failure = "raise", name = "fan")
    command(name = "after", run = ["after"])
`
}

// jobRig is a harness for a round whose first items fail in their build and whose last item is canceled in its job.
type jobRig struct {
	h     *harness
	last  string
	early []string
	job   *cutOnce
}

func newJobRig(h *harness, places int, early []string, last string) *jobRig {
	rig := &jobRig{h: h, last: last, early: early, job: &cutOnce{}}
	h.opts.MaxConcurrent = places
	h.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }

	breaks := brokenOnce(early)
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		switch request.Run[0] {
		case "hold":
			return rig.job.started(ctx)
		case "build":
			return breaks(request)
		case "job":
			if request.Item == last {
				return rig.job.run(ctx)
			}

			if rig.job.cutOff.Load() && !rig.job.ended.Load() {
				rig.job.beside.Store(true)
			}
		}

		return nil
	}

	return rig
}

// cut runs the round until the raise of its gather canceled the last item, and waits for the end of the job that the cancel cut off.
func (r *jobRig) cut(t *testing.T, engine *Engine, file string) {
	t.Helper()

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "did not finish")
	require.Equal(t, dbos.WorkflowStatusCancelled, childStatus(t, engine, r.last))
	waitOn(t, condition(func() bool { r.h.tick(t); return r.job.ended.Load() }))
}

// resumeWhileTheJobStops runs the round, resumes it while the job that the cancel cut off still runs, and lets that run end three seconds after
// the first item works again. The job keeps its place while it stops, so the first item waits behind it and the canceled item comes last.
func (r *jobRig) resumeWhileTheJobStops(t *testing.T, engine *Engine, file string) {
	t.Helper()

	r.job.stops = make(chan struct{})

	// The hook runs when the wait for the earlier run of a canceled job returned, before the job goes back on its queue.
	var reopened, early atomic.Bool

	engine.jobStopped = func(dbos.Context) {
		reopened.Store(true)

		if !r.job.ended.Load() {
			early.Store(true)
		}
	}

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "did not finish")
	waitOn(t, condition(func() bool { r.h.tick(t); return r.job.cutOff.Load() }))
	require.NoError(t, r.h.client(t, testVersion).Resume(testItem))

	waitOn(t, condition(func() bool {
		status := childStatus(t, engine, r.early[0])

		return status == dbos.WorkflowStatusPending || status == dbos.WorkflowStatusSuccess
	}))

	release := time.AfterFunc(3*time.Second, func() { close(r.job.stops) })
	t.Cleanup(func() {
		if release.Stop() {
			close(r.job.stops)
		}
	})

	r.ends(t, engine)
	assert.True(t, reopened.Load(), "the run of the job reopens it")
	assert.False(t, early.Load(), "the job goes back on its queue only after its earlier run ended")
	assert.False(t, r.job.twice.Load(), "two runs of the job are never open at once")
}

// resumeWhileTheJobNeverStops runs the round and resumes it while the job that the cancel cut off still runs. The round ends with the limit. The program then
// stops, and the next resume ends the work.
func (r *jobRig) resumeWhileTheJobNeverStops(t *testing.T, engine *Engine, file string) {
	t.Helper()

	r.job.stops = make(chan struct{})
	release := sync.OnceFunc(func() { close(r.job.stops) })
	t.Cleanup(release)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "did not finish")
	waitOn(t, condition(func() bool { r.h.tick(t); return r.job.cutOff.Load() }))
	require.NoError(t, r.h.client(t, testVersion).Resume(testItem))

	last := acc933Last(t, engine, run.terminal)
	// Two errors report the limit: the refusal of the next job, and the end of the wait of the canceled job. The round ends with the one that comes first.
	require.Error(t, last.Status.Error)
	require.Regexp(t, "did not stop within 2s( and still runs, so this job does not start beside it|, so it does not start again)", last.Status.Error.Error(), "the round ends with the limit while the program still runs")
	assert.Equal(t, int32(1), r.job.runs.Load(), "no second run of the job starts")
	assert.False(t, r.job.beside.Load(), "no job of another item starts beside the program")

	release()
	waitOn(t, condition(r.job.ended.Load))
	require.NoError(t, r.h.client(t, testVersion).Resume(testItem))
	r.ends(t, engine)
}

// ends waits for the end of the round and requires that each item of it finished.
func (r *jobRig) ends(t *testing.T, engine *Engine) {
	t.Helper()

	last := acc933Last(t, engine, run.terminal)
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)

	for _, item := range append(slices.Clone(r.early), r.last) {
		assert.Equal(t, dbos.WorkflowStatusSuccess, childStatus(t, engine, item), "item %s", item)
	}
}

const (
	slotJob = `    command(name = "job", run = ["job"], host = "build", slots = "mutation")`
	hostJob = `    command(name = "job", run = ["job"], host = "build")`
)

var programJobs = map[string]string{"a slot command": slotJob, "a command with a host and no slots": hostJob}

// onStores runs the case on the SQLite database of the harness, and with one place for items on a Postgres database too.
func onStores(t *testing.T, name string, places int, run func(t *testing.T, on func(*harness))) {
	t.Helper()

	t.Run(name, func(t *testing.T) {
		t.Parallel()
		run(t, func(*harness) {})
	})

	if places > 1 {
		return
	}

	t.Run(name+", postgres", func(t *testing.T) {
		t.Parallel()
		run(t, func(h *harness) { h.opts.Database = storetest.NewPostgres(t) })
	})
}

func TestResumeHang_ARoundWithACanceledCommandJobEndsAfterAResume(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		for name, c := range crowdedRounds {
			onStores(t, kind+", "+name, c.places, func(t *testing.T, on func(*harness)) {
				t.Helper()

				h := newHarness(t)
				on(h)

				rig := newJobRig(h, c.places, c.early, c.last)
				file := writeFlow(t, jobRound(append(slices.Clone(c.early), c.last), "", job))
				engine := rig.h.engine(t)

				rig.cut(t, engine, file)
				require.NoError(t, rig.h.client(t, testVersion).Resume(testItem))

				rig.ends(t, engine)
				assert.Equal(t, int32(2), rig.job.runs.Load(), "the program that the cancel cut off runs again")
			})
		}
	}
}

func TestResumeHang_ACommandJobThatTheHostStillRunsIsNotSubmittedAgain(t *testing.T) {
	t.Parallel()

	for name, c := range crowdedRounds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			rig := newJobRig(h, c.places, c.early, c.last)
			jobs := &cutHostJobs{cut: c.last, job: rig.job, submits: map[string]int{}}
			h.commands.jobs = jobs
			items := append(slices.Clone(c.early), c.last)
			file := writeFlow(t, jobRound(items, "", slotJob))
			engine := h.engine(t)

			rig.cut(t, engine, file)
			require.NoError(t, h.client(t, testVersion).Resume(testItem))

			rig.ends(t, engine)

			want := map[string]int{}
			for _, item := range items {
				want[item] = 1
			}

			assert.Equal(t, want, jobs.submitted(), "the resume waits for the recorded job of the canceled item")
			assert.Equal(t, int32(2), rig.job.runs.Load(), "the second wait reads the job")
		})
	}
}

// A program can take time to stop after its cancel. The run of the job waits for that end, as it does for the build job of a gate.
func TestResumeHang_ACanceledJobThatIsSlowToStopIsNotRunTwiceAtOnce(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			c := crowdedRounds["one place"]
			rig := newJobRig(h, c.places, c.early, c.last)
			rig.resumeWhileTheJobStops(t, h.engine(t), writeFlow(t, jobRound(append(slices.Clone(c.early), c.last), "", job)))
		})
	}
}

// A canceled program that never stops ends the round at the stop limit, and no other job starts beside it.
func TestResumeHang_ACanceledJobThatDoesNotStopEndsTheRoundWithTheLimit(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		onStores(t, kind, 1, func(t *testing.T, on func(*harness)) {
			t.Helper()

			h := newHarness(t)
			on(h)

			var shown safeBuffer

			h.opts.Progress = &shown
			h.jobStop = 2 * time.Second
			c := crowdedRounds["one place"]
			rig := newJobRig(h, c.places, c.early, c.last)

			rig.resumeWhileTheJobNeverStops(t, h.engine(t), writeFlow(t, jobRound(append(slices.Clone(c.early), c.last), "", job)))
			assert.Equal(t, int32(2), rig.job.runs.Load())
			assert.Contains(t, shown.String(), "was canceled and its program still runs. The jobs behind it wait for its end, for at most 2s", "the terminal says what the round waits for")
		})
	}
}

func TestResumeHang_AMoveToThisBuildLeavesTheCanceledJobForItsRun(t *testing.T) {
	t.Parallel()

	for kind, job := range programJobs {
		for name, stopped := range map[string]bool{kind: false, kind + " after a resume that stopped before the cancel of the job": true} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				h := newHarness(t)
				c := crowdedRounds["one place"]
				rig := newJobRig(h, c.places, c.early, c.last)
				file := writeFlow(t, jobRound(append(slices.Clone(c.early), c.last), "", job))
				engine := h.engine(t)

				rig.cut(t, engine, file)

				if stopped {
					stopBeforeTheCancelOfTheJob(t, h, engine)
					// The stopped resume reopened the earlier item too. It ends on this build, so only the canceled job is left to move.
					waitOn(t, condition(func() bool { return childStatus(t, engine, c.early[0]) == dbos.WorkflowStatusSuccess }))
				}

				require.NoError(t, engine.Shutdown(t.Context()))
				require.NoError(t, h.client(t, otherBuild).ResumeOnThisBuild(testItem))

				h.opts.Version = otherBuild
				rig.ends(t, h.engine(t))
			})
		}
	}
}

// failsAtTheWrite resumes the round and requires that the resumed run ends with the refusal of the store: the run opens its items, and no command does.
func failsAtTheWrite(t *testing.T, h *harness, engine *Engine) {
	t.Helper()
	require.NoError(t, h.client(t, testVersion).Resume(testItem))

	last := acc933Last(t, engine, run.terminal)
	require.ErrorContains(t, last.Status.Error, "the store refused the write")
}

// stopBeforeTheCancelOfTheJob runs a resume that writes the canceled job the first time and not the second: the store refuses the second write.
func stopBeforeTheCancelOfTheJob(t *testing.T, h *harness, engine *Engine) {
	t.Helper()

	_, err := sqlOf(t, h).ExecContext(t.Context(), refuseJobCancel)
	require.NoError(t, err)
	failsAtTheWrite(t, h, engine)

	_, err = sqlOf(t, h).ExecContext(t.Context(), allowJobCancel)
	require.NoError(t, err)

	jobs, err := dbos.ListWorkflows(h.client(t, testVersion).flow,
		dbos.WithFilterName(hostJobName), dbos.WithFilterStatus(dbos.WorkflowStatusEnqueued), dbos.WithFilterQueueName(heldQueueName))
	require.NoError(t, err)
	require.Len(t, jobs, 1, "the stopped resume left the canceled job on the held queue")
}

// A resume writes a canceled job in two steps: the rewind that queues it where no engine serves it, then its cancel. A resume that stopped between them
// leaves it queued there, and the next resume ends the work.
func TestResumeHang_AResumeThatStoppedBeforeTheCancelOfTheJobIsRepaired(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	c := crowdedRounds["one place"]
	rig := newJobRig(h, c.places, c.early, c.last)
	file := writeFlow(t, jobRound(append(slices.Clone(c.early), c.last), "", slotJob))
	engine := h.engine(t)

	rig.cut(t, engine, file)
	stopBeforeTheCancelOfTheJob(t, h, engine)

	require.NoError(t, h.client(t, testVersion).Resume(testItem))
	rig.ends(t, engine)
}

// A resume that the store refuses at the write of the canceled job reports it, and the next resume ends the work.
func TestResumeHang_AResumeWhoseWriteOfTheJobTheStoreRefusesReportsItAndTheNextOneEndsTheWork(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		stopped       bool
		refuse, allow string
	}{
		"the rewind of the canceled job": {
			refuse: "CREATE TRIGGER refuse_hold BEFORE UPDATE OF queue_name ON workflow_status WHEN NEW.queue_name = '" + heldQueueName +
				"' BEGIN SELECT RAISE(ABORT, 'the store refused the write'); END",
			allow: "DROP TRIGGER refuse_hold",
		},
		"the cancel of a job that a stopped resume left queued": {stopped: true, refuse: refuseJobCancel, allow: allowJobCancel},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			round := crowdedRounds["one place"]
			rig := newJobRig(h, round.places, round.early, round.last)
			file := writeFlow(t, jobRound(append(slices.Clone(round.early), round.last), "", slotJob))
			engine := h.engine(t)

			rig.cut(t, engine, file)

			if c.stopped {
				stopBeforeTheCancelOfTheJob(t, h, engine)
			}

			_, err := sqlOf(t, h).ExecContext(t.Context(), c.refuse)
			require.NoError(t, err)
			failsAtTheWrite(t, h, engine)

			_, err = sqlOf(t, h).ExecContext(t.Context(), c.allow)
			require.NoError(t, err)
			require.NoError(t, h.client(t, testVersion).Resume(testItem))
			rig.ends(t, engine)
		})
	}
}

func TestResumeHang_AJobThatWasStillQueuedAtTheCancelRunsAfterTheResume(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	rig := newJobRig(h, 3, []string{"21"}, "22")

	var engine *Engine

	// The one slot lets one of the two host jobs run, and the other waits on the queue.
	bothQueued := func(ctx context.Context) error {
		for ctx.Err() == nil {
			jobs, err := engine.store().List(dbos.WithFilterName(hostJobName))
			if err != nil || len(jobs) == 2 {
				return err
			}

			_ = pause(ctx, 5*time.Millisecond) //nolint:errcheck // the loop reads the end of the context
		}

		return ctx.Err()
	}
	breaks := brokenOnce([]string{"21"})
	h.commands.before = func(ctx context.Context, request CommandRequest) error {
		switch request.Run[0] {
		case "hold":
			return rig.job.started(ctx)
		case "build":
			if request.Item != "21" {
				return nil
			}

			if err := bothQueued(ctx); err != nil {
				return err
			}

			return breaks(request)
		case "job":
			return rig.job.run(ctx)
		}

		return nil
	}
	file := writeFlow(t, jobRound([]string{"21", "22", "23"}, "", slotJob))
	engine = h.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())
	require.ErrorContains(t, err, "did not finish")
	waitOn(t, condition(func() bool { h.tick(t); return rig.job.ended.Load() }))
	require.NoError(t, h.client(t, testVersion).Resume(testItem))

	last := acc933Last(t, engine, run.terminal)
	require.Equal(t, runDone, stateOf(last.Status.Status), "error: %v", last.Status.Error)

	for _, item := range []string{"21", "22", "23"} {
		assert.Equal(t, dbos.WorkflowStatusSuccess, childStatus(t, engine, item), "item %s", item)
	}

	// The cancel of the running job frees the slot, so the queued job can start before its own cancel reaches it. It then runs once more.
	assert.GreaterOrEqual(t, rig.job.runs.Load(), int32(3), "the job that was cut runs again, and the queued job runs")
}

// cutForge is the forge of one item that records its merge. The first merge of the cut item lands, and its answer never comes.
type cutForge struct {
	*landWorld

	item string
	cut  string
	job  *cutOnce
}

func (f cutForge) MergePR(ctx context.Context, pr int, sha string) error {
	if err := f.landWorld.MergePR(ctx, pr, sha); err != nil {
		return err
	}

	state, at := "MERGED", time.Now().UTC().Format(time.RFC3339)
	f.pull.State, f.pull.MergedAt = &state, &at

	if f.item != f.cut {
		return nil
	}

	return f.job.run(ctx)
}

// cutMerger runs the real merge over the forge of each item.
type cutMerger struct {
	*forgeMerger

	cut string
	job *cutOnce
}

func (m cutMerger) Merge(ctx context.Context, _, item, head string, settings MergeSettings) (merge.Result, error) {
	got, err := m.judged(ctx, item, head, settings, func(ctx context.Context, _ merge.Forge, req merge.Request) merge.Result {
		return merge.Run(ctx, cutForge{landWorld: m.worlds[item], item: item, cut: m.cut, job: m.job}, req)
	})
	if ctx.Err() != nil {
		return merge.Result{}, ctx.Err()
	}

	return got, err
}

// headIntents is a batch host whose intent names the pull request and the head that the merge gets, so a merged pull request is tied to its run.
type headIntents struct {
	*repoHost

	heads map[string]string
}

func (h headIntents) Intent(ctx context.Context, project, item, repo, base, tipTree string, now time.Time) (merge.Intent, error) {
	intent, err := h.repoHost.Intent(ctx, project, item, repo, base, tipTree, now)
	intent.PR, intent.Head = testPull, h.heads[item]

	return intent, err
}

func TestResumeHang_ARoundWithACanceledMergeEndsAfterAResumeAndMergesOnce(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		places int
		early  []string
		resume func(*jobRig, *testing.T, *Engine, string)
	}{
		"one place":                   {1, []string{"1"}, nil},
		"two places":                  {2, []string{"1", "2"}, nil},
		"a call that is slow to stop": {1, []string{"1"}, (*jobRig).resumeWhileTheJobStops},
		"a call that never stops":     {1, []string{"1"}, (*jobRig).resumeWhileTheJobNeverStops},
	} {
		onStores(t, name, c.places, func(t *testing.T, on func(*harness)) {
			t.Helper()

			const last = "3"

			batch := newBatchRig(t)
			on(batch.h)

			if name == "a call that never stops" {
				batch.h.jobStop = 2 * time.Second
			}

			rig := newJobRig(batch.h, c.places, c.early, last)
			items := append(slices.Clone(c.early), last)

			worlds := map[string]*landWorld{}
			for _, item := range items {
				pull := shipPull(t, batch.heads[item], map[string]any{"baseRefName": "main", "headRefName": item})
				worlds[item] = &landWorld{shipWorld: &shipWorld{pull: pull}, repo: batch.repo}
			}

			batch.foldOf(last)

			deps := batch.deps()
			deps.Batch = headIntents{repoHost: batch.host, heads: batch.heads}
			deps.Merge = cutMerger{forgeMerger: &forgeMerger{worlds: worlds, lines: map[string][]string{}}, cut: last, job: rig.job}

			// The harness gives each run the same item struct, so the call names the last member. An earlier item that builds after the resume makes the
			// same call and finds the pull request merged.
			text := jobRound(items, "", `    g = gate(name = "g")
    out = merge(members = [struct(item = "`+last+`", head = "`+batch.heads[last]+`", closes = [])], base = "main", repo = "o/r", gate = g, own = {"logins": ["`+shipOwner+`"], "emails": ["`+shipMail+`"]}, name = "b")
    command(name = "report", run = ["report", ",".join(out.merged)])`)
			file := writeFlow(t, text)

			engine, err := NewEngine(t.Context(), batch.h.opts, deps)
			require.NoError(t, err)
			require.NoError(t, engine.Launch())
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

			if c.resume != nil {
				c.resume(rig, t, engine, file)
			} else {
				rig.cut(t, engine, file)
				require.NoError(t, batch.h.client(t, testVersion).Resume(testItem))
				rig.ends(t, engine)
			}

			assert.Contains(t, filterReport(batch.h.commands.ran()), "report "+last, "the item reads its merge as done")
			assert.Equal(t, []string{fmt.Sprintf("MergePR %d %s", testPull, batch.heads[last])}, worlds[last].writes, "the forge is asked to merge once")
		})
	}
}
