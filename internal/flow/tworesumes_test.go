package flow

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/claim"
	"github.com/tobocop2/beehest/internal/store/local"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// rowLife takes each claim for the owner of its key in the claim rows of the database, as each beehest command does. before runs once, at the start of the first take.
type rowLife struct {
	*fakeLifecycle

	claims *claim.Claims
	before func()
	// after runs once, after the first take that the rows took. Its error replaces the answer of that take.
	after func(ctx context.Context) error
}

func (l *rowLife) Owner(key string) string { return keyOwner(key) }

func (l *rowLife) Claim(ctx context.Context, project, item, key string) (string, error) {
	if before := l.before; before != nil {
		l.before = nil
		before()
	}

	owner := l.Owner(key)
	if err := l.claims.Take(context.WithoutCancel(ctx), owner, item); err != nil {
		return "", err
	}

	if after := l.after; after != nil {
		l.after = nil

		if err := after(ctx); err != nil {
			return "", err
		}
	}

	return owner, l.step("claim", project, item)
}

// Release frees the row of the owner. The first run of a test took its claim from the fake, so it holds no row.
func (l *rowLife) Release(ctx context.Context, project, item, owner string) error {
	if strings.HasPrefix(owner, testOwner) {
		return l.fakeLifecycle.Release(ctx, project, item, owner)
	}

	return errors.Join(l.claims.Release(ctx, owner, item), l.fakeLifecycle.Release(ctx, project, item, owner))
}

// resumer is a beehest resume command on the database of the rig.
type resumer struct {
	client *Client
	life   *rowLife
	spy    *moveSpy
	rows   *local.Store
}

func resumerOf(t *testing.T, rig *agentRig) *resumer {
	t.Helper()

	client := rig.h.client(t, testVersion)

	database := rig.h.opts.Database
	if database.Postgres() {
		database = sameDatabase(t, database)
	}

	rows, err := local.Open(t.Context(), database, rig.h.opts.StateDir, testProject, time.Now)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, rows.Close()) })

	claims, err := claim.New(claim.Options{Rows: rows, Clock: time.Now, Out: io.Discard})
	require.NoError(t, err)

	life := &rowLife{fakeLifecycle: rig.h.life, claims: claims}
	client.give.Lifecycle = life

	return &resumer{client: client, life: life, spy: spyOn(t, client), rows: rows}
}

func TestNewPhase_OneOfTwoResumesOfARunOnPostgresIsRefusedByTheClaim(t *testing.T) {
	t.Parallel()

	for name, come := range map[string]func(first *resumer, other func()){
		"the other one comes before the claim": func(first *resumer, other func()) { first.life.before = other },
		"the other one comes between two rewinds": func(first *resumer, other func()) {
			first.spy.conflicts, first.spy.onRewind = 1, other
		},
	} {
		for from, stopped := range stoppedAtTheAgent {
			t.Run(name+"/"+from, func(t *testing.T) {
				t.Parallel()

				rig := newAgentRig(t)
				rig.h.opts.Database = storetest.NewPostgres(t)
				rig.h.fresh(t)
				stopped(t, rig)

				// The agent waits until both resumes returned, so the run is still open when the second one comes.
				proceed := make(chan struct{})
				goOn := sync.OnceFunc(func() { close(proceed) })
				rig.h.agents.gate = proceed

				first, second := resumerOf(t, rig), resumerOf(t, rig)
				engine := engineWith(t, rig, first.life)
				t.Cleanup(goOn)

				// The first resume holds probe.lock of its state folder, so the other one comes from another folder.
				second.client.dir = t.TempDir()

				var otherErr error

				come(first, func() { otherErr = second.client.Resume(testItem) })

				err := first.client.Resume(testItem)
				goOn()

				require.NotEqual(t, err == nil, otherErr == nil, "one resume goes on: %v; %v", err, otherErr)
				require.ErrorContains(t, errors.Join(err, otherErr), "is held by")

				last := acc933Last(t, engine, run.terminal)
				require.Equal(t, dbos.WorkflowStatusSuccess, last.Status.Status, "error: %v", last.Status.Error)
				require.Len(t, rig.h.agents.seen(), 2, "the two resumes start one agent")
			})
		}
	}
}
