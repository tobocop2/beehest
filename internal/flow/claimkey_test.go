package flow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/claim"
	"github.com/tobocop2/beehest/internal/store/local"
)

// keyedLife takes the claim in the claim rows of the database for the owner that the key names, as the real lifecycle does.
// The take with the number stopAt waits after its write until the engine stops, and ends with the error of the stop. taken is closed when it waits.
type keyedLife struct {
	*fakeLifecycle

	claims *claim.Claims
	owners []string
	stopAt int
	taken  chan struct{}
}

func (l *keyedLife) Owner(key string) string { return keyOwner(key) }

// keyOwner is the token of a key: letters and digits, the same for the same key, as the real lifecycle gives it.
func keyOwner(key string) string {
	sum := sha256.Sum256([]byte(key))

	return hex.EncodeToString(sum[:])
}

func (l *keyedLife) Claim(ctx context.Context, project, item, key string) (string, error) {
	owner := l.Owner(key)

	if err := l.claims.Take(ctx, owner, item); err != nil {
		return "", err
	}

	l.mu.Lock()
	l.owners = append(l.owners, owner)
	number := len(l.owners)
	l.mu.Unlock()

	if number == l.stopAt {
		close(l.taken)
		<-ctx.Done()

		return "", ctx.Err()
	}

	return owner, l.step("claim", project, item)
}

func (l *keyedLife) Release(ctx context.Context, project, item, owner string) error {
	return errors.Join(l.claims.Release(ctx, owner, item), l.fakeLifecycle.Release(ctx, project, item, owner))
}

// takes lists the owner of each take, in order.
func (l *keyedLife) takes() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.owners...)
}

// keyedLifeOf is a keyedLife over the database of the rig that waits in the take with the number stopAt, and the claim rows that it writes.
func keyedLifeOf(t *testing.T, rig *agentRig, stopAt int) (*keyedLife, *local.Store) {
	t.Helper()

	database := rig.h.opts.Database
	if database.Postgres() {
		database = sameDatabase(t, database)
	}

	rows, err := local.Open(t.Context(), database, rig.h.opts.StateDir, testProject, time.Now)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, rows.Close()) })

	claims, err := claim.New(claim.Options{Rows: rows, Clock: time.Now, Out: io.Discard})
	require.NoError(t, err)

	return &keyedLife{fakeLifecycle: rig.h.life, claims: claims, stopAt: stopAt, taken: make(chan struct{})}, rows
}

// holdersOf lists who holds a claim now.
func holdersOf(t *testing.T, rows *local.Store) []string {
	t.Helper()

	held, err := rows.HeldRows(t.Context())
	require.NoError(t, err)

	holders := make([]string, 0, len(held))
	for _, row := range held {
		holders = append(holders, row.Holder)
	}

	return holders
}

// stoppedInTheClaim runs a round whose engine stops when pass 1 took its claim and did not record it, as a beehest run does that ends after pass 0.
func stoppedInTheClaim(t *testing.T, rig *agentRig) (*keyedLife, *local.Store, string) {
	t.Helper()

	life, rows := keyedLifeOf(t, rig, 2)
	file := writeFlow(t, oneHopFlow)
	engine := engineWith(t, rig, life)

	_, err := engine.RunFile(testRound, testProject, file, modeOff())
	require.NoError(t, err, "pass 0 ends")
	receive(t, life.taken)
	require.NoError(t, engine.Shutdown(t.Context()))

	client := rig.h.client(t, testVersion)
	recorded, err := recordedClaim(client.flow, passID(testRoundBase, 1, 1))
	require.NoError(t, err)
	require.Empty(t, recorded, "the claim step of pass 1 has no record")
	require.Len(t, holdersOf(t, rows), 1, "the claim of pass 1 is held")

	return life, rows, file
}

func noRepositoryRig(t *testing.T) *agentRig {
	t.Helper()

	return &agentRig{h: roundOfNoRepository(t)}
}

func TestClaimKey_ARunThatStoppedBeforeItRecordedItsClaimGoesOnWithThatClaim(t *testing.T) {
	t.Parallel()
	eachStoreOf(t, noRepositoryRig, func(t *testing.T, rig *agentRig) {
		t.Helper()

		life, rows, file := stoppedInTheClaim(t, rig)

		_, err := engineWith(t, rig, life).RunFile(testRound, testProject, file, modeOff())
		require.NoError(t, err, "the second command runs pass 1")

		takes := life.takes()
		require.Len(t, takes, 3)
		assert.NotEqual(t, takes[0], takes[1], "each run has its own claim")
		assert.Equal(t, takes[1], takes[2], "pass 1 takes the claim that it holds")
		pollRunState(t, rig.h.client(t, testVersion), passID(testRoundBase, 1, 1), runDone)
		assert.Empty(t, holdersOf(t, rows), "pass 1 gave its claim back")
	})
}

func TestClaimKey_ARunThatStoppedBeforeItRecordedItsClaimNeverTakesTheClaimOfAnotherOwner(t *testing.T) {
	t.Parallel()
	eachStoreOf(t, noRepositoryRig, func(t *testing.T, rig *agentRig) {
		t.Helper()

		life, rows, file := stoppedInTheClaim(t, rig)

		// The lease of pass 1 ended, and a command on another machine took the item.
		require.NoError(t, life.claims.Release(t.Context(), life.takes()[1], testRound))
		require.NoError(t, life.claims.Take(t.Context(), "other", testRound))

		_, err := engineWith(t, rig, life).RunFile(testRound, testProject, file, modeOff())

		require.ErrorContains(t, err, "is held by session-other")
		assert.Equal(t, []string{"session-other"}, holdersOf(t, rows))
	})
}

func TestClaimKey_EachRunHasItsOwnKeyAndKeepsIt(t *testing.T) {
	t.Parallel()

	first, second := ItemInput{}.startedIn("dir"), ItemInput{}.startedIn("dir")

	key := first.claimKey("item-12-r1")

	assert.Equal(t, key, first.claimKey("item-12-r1"))
	assert.NotEqual(t, key, second.claimKey("item-12-r1"), "two stores can hold the same run id")
	assert.NotEqual(t, key, first.claimKey("item-12-r2"), "a fork copies the input")

	unkeyed := ItemInput{}.claimKey("item-12-r1")

	assert.NotEqual(t, unkeyed, ItemInput{}.claimKey("item-12-r1"), "a run with no recorded key never shares a claim")
}

// spawnOnceFlow runs one child in a run of its own.
const spawnOnceFlow = `def worker(item):
    pass

def main(item):
    gather(spawn(items = ["21"], entry = "worker"), failure = "return")
`

func TestClaimKey_EveryStartOfARunRecordsAKey(t *testing.T) {
	t.Parallel()

	for name, start := range map[string]func(t *testing.T, h *harness, file string) error{
		"an engine starts the run": func(t *testing.T, h *harness, file string) error {
			t.Helper()

			_, err := h.engine(t).RunFile(testItem, testProject, file, modeOff())

			return err
		},
		"a client queues the run": func(t *testing.T, h *harness, file string) error {
			t.Helper()
			h.engine(t)

			_, err := h.client(t, testVersion).JoinRun(t.Context(), testItem, testProject, file, modeOff())

			return err
		},
		"a client holds the start back": func(t *testing.T, h *harness, file string) error {
			t.Helper()
			h.engine(t)

			_, err := h.client(t, testVersion).JoinRun(t.Context(), testItem, testProject, file, modeOff(), RunDebounce(debounceWindow))

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			require.NoError(t, start(t, h, writeFlow(t, spawnOnceFlow)))

			client, keys := h.client(t, testVersion), map[string]bool{}

			for _, id := range []string{runID(testItem, 1), runID("21", 1)} {
				row, err := client.runWithID(id)
				require.NoError(t, err)

				in, err := row.input()
				require.NoError(t, err)
				require.NotEmpty(t, in.ClaimKey, id)

				keys[in.ClaimKey] = true
			}

			assert.Len(t, keys, 2, "a child has its own key")
		})
	}
}

func TestClaimKey_EachClaimOfANewRunHasItsOwnToken(t *testing.T) {
	t.Parallel()

	rig := noRepositoryRig(t)
	life, _ := keyedLifeOf(t, rig, 0)
	client := rig.h.client(t, testVersion)
	client.give.Lifecycle = life

	first, err := client.claimFresh(t.Context(), testProject, testItem, testRun, "one", "again")
	require.NoError(t, err)

	_, err = client.claimFresh(t.Context(), testProject, testItem, testRun, "two", "again")
	require.ErrorContains(t, err, "is held by session-"+first, "another key never shares the claim of the first")
}

// TestForkClaim_AForkThatStoppedAfterItsTakeTakesItsOwnClaimAgain stops a fork between the take of its claim and the save of its token, as a killed command does, and gives the same command again.
func TestForkClaim_AForkThatStoppedAfterItsTakeTakesItsOwnClaimAgain(t *testing.T) {
	t.Parallel()
	eachStore(t, func(t *testing.T, base *agentRig) {
		t.Helper()

		rig := newRowRig(t, base)
		rig.failed(t)

		fork := ForkRequest{Run: testRun, Step: "command#2"}
		stopped, other := rig.folder(t, false), rig.folder(t, true)
		stopped.life.after = func(context.Context) error { return errHalfway }

		_, err := stopped.client.Fork(fork)
		require.ErrorIs(t, err, errHalfway)

		held := holdersOf(t, rig.rows)
		require.Len(t, held, 1, "the stopped fork holds the item")

		_, err = other.client.Fork(fork)
		require.ErrorContains(t, err, "is held by "+held[0], "a fork from another folder is refused")

		id, err := stopped.client.Fork(fork)
		require.NoError(t, err)
		require.Equal(t, held, holdersOf(t, rig.rows), "the same command takes its own claim again")

		rig.launch(t, "")
		require.NoError(t, rig.ends(t, id))
		require.Empty(t, holdersOf(t, rig.rows), "the end of the run frees the item")
	})
}
