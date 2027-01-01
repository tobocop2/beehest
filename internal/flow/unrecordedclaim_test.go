package flow

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/claim"
)

// errHeldElsewhere is the error of a release of an item that another owner holds.
var errHeldElsewhere = &claim.Error{Code: claim.CodeHeld, Message: "another owner holds the item"}

// openRun is a run that an engine left open, and a client on its store. No claim was given back yet.
func openRun(t *testing.T) (*harness, *Client) {
	t.Helper()

	h := newHarness(t)
	leftOpen(t, h, testItem, 1)
	require.Empty(t, h.life.releasedBy())

	return h, h.client(t, testVersion)
}

func TestGiveUnrecorded_OnlyTheClaimThatTheRunCanHaveTakenGoesBack(t *testing.T) {
	t.Parallel()

	rows := func(change func([]dbos.WorkflowStatus) []dbos.WorkflowStatus) *forkFault {
		return &forkFault{list: func(rows []dbos.WorkflowStatus, err error) ([]dbos.WorkflowStatus, error) { return change(rows), err }}
	}
	input := func(text string) *forkFault {
		return rows(func(rows []dbos.WorkflowStatus) []dbos.WorkflowStatus {
			rows[0].Input = text

			return rows
		})
	}

	for name, c := range map[string]struct {
		fault   *forkFault
		failErr error
		gives   int
		want    string
	}{
		"the claim of the run":             {&forkFault{}, nil, 1, ""},
		"a claim that another owner holds": {&forkFault{}, errHeldElsewhere, 1, ""},
		"a release that fails":             {&forkFault{}, errFake, 1, "release of item " + testItem},
		"a run that is not in the store":   {rows(func([]dbos.WorkflowStatus) []dbos.WorkflowStatus { return nil }), nil, 0, ""},
		"a store that fails":               {&forkFault{failList: 1}, nil, 0, "the store failed"},
		"a run with no key":                {input(`{"item":"12","project":"p"}`), nil, 0, ""},
		"an input that cannot be read":     {input("{"), nil, 0, "read the input of run " + testRun},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, client := openRun(t)
			client.flow = c.fault.over(client.flow)

			if c.failErr != nil {
				h.life.failErr = c.failErr
				h.life.fail("release", true)
			}

			err := client.giveUnrecorded(t.Context(), testRun)
			if c.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.want)
			}

			assert.Len(t, h.life.releasedBy(), c.gives)
		})
	}
}

func TestGiveUnstarted_OnlyARunThatCanHoldTheClaimGivesItBack(t *testing.T) {
	t.Parallel()

	lost := &engineLock{lost: make(chan struct{}), why: errFake}
	close(lost.lost)

	for name, c := range map[string]struct {
		failed  error
		holder  *engineLock
		stopped bool
		gives   int
	}{
		"a step that failed":        {errFake, nil, false, 1},
		"an item held elsewhere":    {errHeldElsewhere, nil, false, 0},
		"a run of another engine":   {errors.Join(errFake, dbos.ErrConflictingWorkflowID), nil, false, 0},
		"a canceled run":            {errors.Join(errFake, dbos.ErrWorkflowCancelled), nil, false, 0},
		"an engine that lost it":    {errFake, lost, false, 0},
		"an engine that is stopped": {errFake, nil, true, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			live := h.engine(t)
			engine := &Engine{ctx: live.ctx, dir: live.dir, deps: live.deps, logger: live.logger, holder: c.holder}
			require.NoError(t, saveOwner(engine.dir, testRun, "saved"))

			ctx, cancel := dbos.WithCancelCause(engine.ctx)
			defer cancel(context.Canceled)

			if c.stopped {
				cancel(context.Canceled)
			}

			engine.giveUnstarted(ctx, &attempt{id: testRun, in: ItemInput{Item: testItem, Project: testProject}}, c.failed)

			assert.Len(t, h.life.releasedBy(), c.gives)
		})
	}
}

func TestGiveUnstarted_AClaimThatCannotGoBackIsSaidInTheLog(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.life.fail("release", true)

	live, said := h.engine(t), &lineLog{}
	engine := &Engine{ctx: live.ctx, dir: live.dir, deps: live.deps, logger: slog.New(slog.NewTextHandler(said, nil))}

	require.NoError(t, saveOwner(engine.dir, testRun, "saved"))
	engine.giveUnstarted(engine.ctx, &attempt{id: testRun, in: ItemInput{Item: testItem, Project: testProject}}, errFake)

	assert.Contains(t, said.String(), "the claim ends with its lease")
}
