package main

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host"
)

// These tests run beehest run in this process, over the real engine and the real client. A hook of the test ends the run at an exact point of the command: while the command opens its own engine.
// The order of the events is fixed by the hooks, so no test depends on the speed of the machine.

const (
	continuedItem = "api-1"
	continuedRun  = "item-api-1-r1"
	// continuedFlow asks once. The answer decides whether the run succeeds.
	continuedFlow = `def main(item):
    got = wait(name = "close", question = "go?")
    if got.answer == "bad":
        fail("the work is bad")
`
	// continuedGrace is the time that a join waits for a new engine after its engine stops.
	continuedGrace = 20 * time.Millisecond
	continuedPoll  = 5 * time.Millisecond
	stateDone      = "done"
)

// lockedBuffer is a buffer that the command writes and the test reads at the same time.
type lockedBuffer struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.text.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.text.String()
}

// continuedRig holds one state folder. The hooks run in the goroutine of the command, just before it gets its client or its engine.
type continuedRig struct {
	t                  *testing.T
	work               string
	env                map[string]string
	base               cli.Flow
	onClient, onEngine func(config.Config, flow.Options) error
}

func newContinuedRig(t *testing.T) *continuedRig {
	t.Helper()

	work := t.TempDir()
	require.NoError(t, writeE2EFiles(work, map[string]e2eFile{
		"config/runners.star":       {strings.ReplaceAll(e2eRunners, "%DIR%", work), false},
		"config/projects/shop.star": {e2eProject, false},
		"flow/workflow.star":        {continuedFlow, false},
	}))

	none := func(config.Config, flow.Options) error { return nil }
	env := map[string]string{
		"HOME": work, "BEEHEST_CONFIG": filepath.Join(work, "config"), "BEEHEST_STATE_DIR": filepath.Join(work, "state"), "BEEHEST_AGENTS_REAP_LEFTOVERS": "false",
	}

	return &continuedRig{t: t, work: work, env: env, base: e2eFlow(work, ""), onClient: none, onEngine: none}
}

// client is the client of the command, with a short grace time. It reads no host.
func (r *continuedRig) client(ctx context.Context, opts flow.Options) (cli.Steering, error) {
	files := e2eFiles{dir: r.work}
	give := flow.ReleaseDeps{Lifecycle: files, Trees: files}
	give.Clock.Gone, give.Clock.Poll = continuedGrace, continuedPoll

	client, err := flow.OpenClient(ctx, withModules(opts), give)
	if err != nil {
		return nil, err
	}

	return hostsClient{Client: client, read: func(context.Context) ([]host.Reading, error) { return nil, nil }}, nil
}

// factory gives the command the real engine and client, each after the hook of the test.
func (r *continuedRig) factory() cli.Flow {
	return cli.Flow{
		Client: func(ctx context.Context, cfg config.Config, opts flow.Options) (cli.Steering, error) {
			if err := r.onClient(cfg, opts); err != nil {
				return nil, err
			}

			return r.client(ctx, opts)
		},
		Engine: func(ctx context.Context, cfg config.Config, opts flow.Options) (cli.Runner, error) {
			if err := r.onEngine(cfg, opts); err != nil {
				return nil, err
			}

			return r.base.Engine(ctx, cfg, opts)
		},
	}
}

// commandRun is a beehest run that goes on in the background.
type commandRun struct {
	stop           context.CancelFunc
	stdout, stderr lockedBuffer
	code           chan int
}

func (r *continuedRig) start() *commandRun {
	ctx, stop := context.WithCancel(r.t.Context())
	command := &commandRun{stop: stop, code: make(chan int, 1)}
	info := cli.BuildInfo{Version: e2eVersion, Modules: stepModules(), Registry: newAdapters(nil, nil, nil).registry(), Flow: r.factory()}
	args := []string{"run", continuedItem, "shop", "--workflow", filepath.Join(r.work, "flow", "workflow.star")}

	go func() { command.code <- cli.Execute(ctx, args, info, r.env, &command.stdout, &command.stderr) }()

	return command
}

// says waits until the command wrote the text to stderr.
func (c *commandRun) says(t *testing.T, text string) {
	t.Helper()

	require.NoError(t, until(t, func() (bool, error) { return strings.Contains(c.stderr.String(), text), nil }), c.stderr.String())
}

// otherEngine is an engine of another command on the same state folder.
type otherEngine struct {
	cli.Runner

	stop context.CancelFunc
}

func (r *continuedRig) otherEngine(cfg config.Config, opts flow.Options) (*otherEngine, error) {
	opts.Progress = nil
	ctx, stop := context.WithCancel(r.t.Context())

	engine, err := r.base.Engine(ctx, cfg, opts)
	if err != nil {
		stop()

		return nil, err
	}

	return &otherEngine{Runner: engine, stop: stop}, engine.Launch()
}

// close stops the engine as Ctrl-C does: an open run stays open.
func (e *otherEngine) close() error {
	e.stop()

	return e.Shutdown(context.Background())
}

var errNeverHappened = errors.New("the state that the test waits for never came")

// until reads check again and again until it is true. The limit is near the end of the test, and only a fault reaches it.
func until(t *testing.T, check func() (bool, error)) error {
	t.Helper()

	for limit := testEnd(t); time.Now().Before(limit); time.Sleep(continuedPoll) {
		if ok, err := check(); ok || err != nil {
			return err
		}
	}

	return errNeverHappened
}

// testEnd is the time at which a wait of a test gives up: near the end of the test, or after e2eWait when the test has no limit.
func testEnd(t *testing.T) time.Time {
	t.Helper()

	if end, limited := t.Deadline(); limited {
		return end.Add(-time.Until(end) / e2eEndShare)
	}

	return time.Now().Add(e2eWait)
}

// continuedRuns lists the runs of the item.
func continuedRuns(client cli.Steering) ([]flow.RunInfo, error) {
	infos, err := client.Status()

	var own []flow.RunInfo

	for _, info := range infos {
		if strings.HasPrefix(info.ID, "item-"+continuedItem+"-r") {
			own = append(own, info)
		}
	}

	return own, err
}

// asks reports whether the one run of the item shows its question.
func asks(client cli.Steering) func() (bool, error) {
	return func() (bool, error) {
		runs, err := continuedRuns(client)

		return len(runs) == 1 && runs[0].Question != "", err
	}
}

// runEnd is a way that the run of another engine ends, and what the command that waited for it returns.
type runEnd struct {
	end    func(cli.Steering) error
	state  string
	code   int
	stdout string
	stderr string
}

func answered(text string) func(cli.Steering) error {
	return func(client cli.Steering) error {
		_, err := client.Answer(continuedItem, flow.Reply{Text: text})

		return err
	}
}

var runEnds = map[string]runEnd{
	"a success": {answered("good"), stateDone, 0, "item api-1 finished", ""},
	"a failure": {answered("bad"), "failed", 1, "", "the work is bad"},
	"a cancel":  {func(client cli.Steering) error { return client.Cancel(continuedItem) }, "cancelled", 1, "", continuedRun}, //nolint:misspell // the word of the store
}

// endOnOtherEngine opens another engine on the state folder, which recovers the open run, and ends the run as asked. It returns with the run ended.
func (r *continuedRig) endOnOtherEngine(cfg config.Config, opts flow.Options, how runEnd) (*otherEngine, error) {
	engine, err := r.otherEngine(cfg, opts)
	if err != nil {
		return nil, err
	}

	client, err := r.client(r.t.Context(), opts)
	if err != nil {
		return engine, err
	}

	err = until(r.t, asks(client))
	if err == nil {
		err = how.end(client)
	}

	if err == nil {
		err = until(r.t, func() (bool, error) {
			runs, err := continuedRuns(client)

			return len(runs) == 1 && string(runs[0].State) == how.state, err
		})
	}

	return engine, errors.Join(err, client.Close())
}

// requireOneRun waits for the command and requires the one run of the item, with the end that the command waited for. A second run stops the command at once.
func (r *continuedRig) requireOneRun(command *commandRun, opts flow.Options, how runEnd) {
	r.t.Helper()

	client, err := r.client(r.t.Context(), opts)
	require.NoError(r.t, err)

	defer func() { require.NoError(r.t, client.Close()) }()

	require.NoError(r.t, until(r.t, func() (bool, error) {
		runs, err := continuedRuns(client)

		return len(command.code) == 1 || len(runs) > 1, err
	}))
	runs, err := continuedRuns(client)
	require.NoError(r.t, err)
	command.stop()

	code := <-command.code

	require.Len(r.t, runs, 1, "the item ran a second time: %s", command.stderr.String())
	assert.Equal(r.t, continuedRun, runs[0].ID)
	assert.Equal(r.t, how.state, string(runs[0].State))
	assert.Equal(r.t, how.code, code, command.stderr.String())
	assert.Contains(r.t, command.stdout.String(), how.stdout)
	assert.Contains(r.t, command.stderr.String(), how.stderr)
}

// takeoverLost makes the next engine of the command come second: another engine takes the state folder, ends the run and, with leave, stops before the command opens its own.
func (r *continuedRig) takeoverLost(how runEnd, leave bool) {
	r.onEngine = func(cfg config.Config, opts flow.Options) error {
		other, err := r.endOnOtherEngine(cfg, opts, how)
		if other == nil || err != nil {
			return err
		}

		if leave {
			return other.close()
		}

		r.t.Cleanup(func() { assert.NoError(r.t, other.close()) })

		return nil
	}
}

func TestRun_ATakeoverWhoseRunAnotherEngineEndsFirstReturnsThatEndAndRunsNothingAgain(t *testing.T) {
	t.Parallel()

	for name, how := range runEnds {
		for _, leave := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", the other engine stays", true: ", the other engine stops"}[leave], func(t *testing.T) {
				t.Parallel()

				rig := newContinuedRig(t)

				var (
					first *otherEngine
					opts  flow.Options
					once  sync.Once
				)

				rig.onClient = func(cfg config.Config, given flow.Options) (err error) {
					once.Do(func() {
						opts = given
						first, err = rig.otherEngine(cfg, given)
					})

					return err
				}
				rig.takeoverLost(how, leave)

				command := rig.start()
				command.says(t, "joins the engine that runs")

				client, err := rig.client(t.Context(), opts)
				require.NoError(t, err)
				require.NoError(t, until(t, asks(client)))
				require.NoError(t, client.Close())
				require.NoError(t, first.close())

				rig.requireOneRun(command, opts, how)
				assert.Contains(t, command.stderr.String(), "this command continues the run")
			})
		}
	}
}

func TestRun_AStartThatFindsAnOpenRunWhichAnotherEngineEndsReturnsThatEndAndRunsNothingAgain(t *testing.T) {
	t.Parallel()

	for name, how := range runEnds {
		for _, leave := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", the other engine stays", true: ", the other engine stops"}[leave], func(t *testing.T) {
				t.Parallel()

				rig := newContinuedRig(t)

				var opts flow.Options

				rig.onEngine = func(_ config.Config, given flow.Options) error {
					opts = given

					return nil
				}
				interrupted := rig.start()
				interrupted.says(t, "step wait:close started")

				client, err := rig.client(t.Context(), opts)
				require.NoError(t, err)
				require.NoError(t, until(t, asks(client)))
				require.NoError(t, client.Close())
				interrupted.stop()
				require.Equal(t, 1, <-interrupted.code, interrupted.stderr.String())

				rig.takeoverLost(how, leave)

				command := rig.start()
				rig.requireOneRun(command, opts, how)
				assert.Contains(t, command.stdout.String(), "continues its open run")
			})
		}
	}
}

func TestRun_AFinishedItemThatAPersonStartsAgainGetsANewRun(t *testing.T) {
	t.Parallel()

	rig := newContinuedRig(t)

	var opts flow.Options

	rig.onEngine = func(_ config.Config, given flow.Options) error {
		opts = given

		return nil
	}

	for number := 1; number <= 2; number++ {
		command := rig.start()

		command.says(t, "step wait:close started")

		client, err := rig.client(t.Context(), opts)
		require.NoError(t, err)
		require.NoError(t, until(t, func() (bool, error) {
			runs, err := continuedRuns(client)

			return len(runs) == number && runs[0].Question+runs[len(runs)-1].Question != "", err
		}))
		require.NoError(t, answered("good")(client))
		require.Zero(t, <-command.code, command.stderr.String())
		require.NoError(t, client.Close())
	}
}
