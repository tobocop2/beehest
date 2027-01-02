package flow

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gatepkg "github.com/tobocop2/beehest/internal/gate"
)

const (
	localGateCall = `gate(name = "g")`
	hostGateCall  = `gate(name = "g", run = ["hold"], host = "build")`
	heldCommand   = `command(name = "c", run = ["hold"], host = "build")`
	movedBuild    = "moved-build"
)

// heldCalls holds each gate and each "hold" command until free is set, and then passes it.
type heldCalls struct {
	gate

	runs atomic.Int32
	free atomic.Bool
}

func (g *heldCalls) hold(ctx context.Context) error {
	g.runs.Add(1)

	if g.free.Load() {
		return nil
	}

	<-ctx.Done()

	return ctx.Err()
}

func (g *heldCalls) Run(ctx context.Context, _, _, _ string, _ GateJob) (GateResult, error) {
	if err := g.hold(ctx); err != nil {
		return GateResult{}, err
	}

	return GateResult{Passed: true, Steps: commandStep(true)}, nil
}

// State reads a clean worktree, as the fake gate does with no runner.
func (g *heldCalls) State(ctx context.Context, project, item string) (string, gatepkg.State, error) {
	return cleanTree{}.State(ctx, project, item)
}

// canceledInACall leaves a run that the library gave up while call was open, and that a person then canceled. The call passes from then on.
func canceledInACall(t *testing.T, c *storeCase, call string) *Client {
	t.Helper()

	held := &heldCalls{}
	c.slots = func(string, string, string) (SlotGrant, error) { return SlotGrant{Host: "box", Count: 1}, nil }
	c.gate.via = held
	c.commands.before = func(ctx context.Context, request CommandRequest) error {
		if len(request.Run) == 0 || request.Run[0] != "hold" {
			return nil
		}

		return held.hold(ctx)
	}

	file := writeFlow(t, "def main(item):\n    "+call+"\n")
	engine := c.start(t)

	var stopped error

	ended := inBackground(func() { _, stopped = engine.RunFile(testItem, testProject, file, modeOff()) })
	soon(t, func() bool { return held.runs.Load() >= 1 }, "the call holds")
	require.NoError(t, engine.Shutdown(t.Context()))
	<-ended
	require.Error(t, stopped)

	c.dropNotices(t)
	c.outOfAttempts(t, testRun)

	next := c.start(t)
	soon(t, func() bool { return c.status(t, testRun) == dbos.WorkflowStatusMaxRecoveryAttemptsExceeded }, "the library gives the run up")
	require.NoError(t, next.Shutdown(t.Context()))

	c.next(t)
	client := c.client(t, testVersion)
	require.NoError(t, client.Cancel(testItem))
	held.free.Store(true)

	return client
}

// onGates runs test for a local and for a host gate, on each store.
func onGates(t *testing.T, test func(t *testing.T, c *storeCase, call string)) {
	t.Helper()

	for name, call := range map[string]string{"local gate": localGateCall, "host gate": hostGateCall} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A gate needs a repository, which the harness of the notice tests does not have.
			onStoreCases(t, newHarness, func(t *testing.T, c *storeCase) {
				t.Helper()
				test(t, c, call)
			})
		})
	}
}

func TestGivenUp_ACanceledRunGetsItsGateBackOnResume(t *testing.T) {
	t.Parallel()

	onGates(t, func(t *testing.T, c *storeCase, call string) {
		t.Helper()
		require.NoError(t, canceledInACall(t, c, call).Resume(testItem))
		endsAfterRestart(t, c)
	})
}

func TestGivenUp_ACanceledChildRunGetsItsGateBackWhenAParentReopensIt(t *testing.T) {
	t.Parallel()

	onGates(t, func(t *testing.T, c *storeCase, call string) {
		t.Helper()
		reopenAsParent(t, canceledInACall(t, c, call))
		endsAfterRestart(t, c)
	})
}

func TestGivenUp_AMoveOfACanceledChildRunMovesItsCanceledJobs(t *testing.T) {
	t.Parallel()

	for name, call := range map[string]string{"local gate": localGateCall, "host gate": hostGateCall, "command": heldCommand} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			onStoreCases(t, newHarness, func(t *testing.T, c *storeCase) {
				t.Helper()

				client := canceledInACall(t, c, call)
				reopenAsParent(t, client, dbos.WithRewindApplicationVersion(movedBuild))

				rows, err := client.store().List()
				require.NoError(t, err)

				var jobs int

				for _, row := range rows {
					if row.Name != exclusiveName && row.Name != hostJobName {
						continue
					}

					jobs++

					assert.Equal(t, movedBuild, row.ApplicationVersion, row.ID)
				}

				assert.Positive(t, jobs, "the run has a job")
			})
		})
	}
}
