package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
)

var (
	countedEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	countedNow   = countedEpoch.Add(6 * time.Hour)
	goWindow     = config.CountedWindow{Agent: "opencode", Name: "go_five_hour", Length: 5 * time.Hour, Anchor: countedEpoch, Budget: 10, Unit: config.UnitUSD, Max: 90}
)

// countedConfig has an OpenCode runner with a counted window, a Codex runner with none and a Claude runner.
func countedConfig() config.Config {
	return config.Config{
		Projects: map[string]config.Project{"p": {}},
		Runners:  []model.Runner{{Name: "oc-1", Agent: "opencode"}, {Name: "cx-1", Agent: "codex"}, {Name: "cl-1", Agent: claude.Name}},
		Pools:    map[model.Agent]config.Pool{"opencode": {"go_five_hour": 90}, claude.Name: {"five_hour": 90, "seven_day": 95}},
		Counted:  []config.CountedWindow{goWindow},
	}
}

func noUsage(context.Context, model.Runner) model.Reading { return model.Unknown("no usage") }

func clockAt(at time.Time) func() time.Time { return func() time.Time { return at } }

func TestReader_ACliReadingIsNeverReplacedByACount(t *testing.T) {
	t.Parallel()

	reported := claudeUsage(model.Window{Percent: 10}, model.Window{Percent: 20})
	read := func(context.Context, model.Runner) model.Reading { return reported }
	uses := func(context.Context, string, time.Time) ([]pool.Use, error) {
		t.Error("a reading that the CLI reported must not read the ledger")

		return nil, nil
	}

	got := countedReader(countedConfig(), read, uses, clockAt(countedNow))(t.Context(), model.Runner{Name: "oc-1", Agent: "opencode"})

	assert.Equal(t, reported, got)
}

func TestReader_AnAgentWithAWindowGetsACountedReading(t *testing.T) {
	t.Parallel()

	var (
		asked string
		since time.Time
	)

	uses := func(_ context.Context, login string, from time.Time) ([]pool.Use, error) {
		asked, since = login, from

		return []pool.Use{{At: countedEpoch.Add(5*time.Hour + time.Minute), Cost: 5}}, nil
	}

	got := countedReader(countedConfig(), noUsage, uses, clockAt(countedNow))(t.Context(), model.Runner{Name: "oc-1", Agent: "opencode"})
	usage, known := got.Usage()

	require.True(t, known)
	require.Len(t, usage.Windows, 1)
	assert.Equal(t, "go_five_hour", usage.Windows[0].Name)
	assert.InDelta(t, 50, usage.Windows[0].Percent, 1e-9)
	assert.Equal(t, "oc-1", asked)
	assert.True(t, since.Equal(countedEpoch.Add(5*time.Hour)), "the calls are read from the start of the window that holds now")
}

func TestReader_AnAgentWithNoWindowKeepsItsUnreadableReading(t *testing.T) {
	t.Parallel()

	uses := func(context.Context, string, time.Time) ([]pool.Use, error) {
		t.Error("an agent with no counted window must not read the ledger")

		return nil, nil
	}

	got := countedReader(countedConfig(), noUsage, uses, clockAt(countedNow))(t.Context(), model.Runner{Name: "cx-1", Agent: "codex"})
	_, known := got.Usage()

	assert.False(t, known)
	assert.Equal(t, "no usage", got.Reason())
}

func TestReader_AFailedReadOfTheCallsMakesTheReadingUnknownAndNamesTheRunner(t *testing.T) {
	t.Parallel()

	uses := func(context.Context, string, time.Time) ([]pool.Use, error) { return nil, errors.New("ledger gone") }

	got := countedReader(countedConfig(), noUsage, uses, clockAt(countedNow))(t.Context(), model.Runner{Name: "oc-1", Agent: "opencode"})
	_, known := got.Usage()

	assert.False(t, known)
	assert.Contains(t, got.Reason(), "read the calls of the runner oc-1")
	assert.Contains(t, got.Reason(), "ledger gone")
}

func TestEngineUses_ReadsTheBoundLedgerAndFailsBeforeItIsBound(t *testing.T) {
	t.Parallel()

	held := &engineUses{}

	_, err := held.read(t.Context(), "oc-1", countedNow)

	require.ErrorIs(t, err, errNoLedger)

	_, err = logins{uses: held}.bind(nil, errors.New("the engine failed"))

	require.ErrorContains(t, err, "the engine failed")

	_, err = held.read(t.Context(), "oc-1", countedNow)

	require.ErrorIs(t, err, errNoLedger, "an engine that failed to build binds nothing")

	read := usesOf(func(_ context.Context, login string, _ time.Time) ([]pool.Use, error) {
		return []pool.Use{{Cost: float64(len(login))}}, nil
	})

	held.bound.Store(&read)

	got, err := held.read(t.Context(), "oc-1", countedNow)

	require.NoError(t, err)
	assert.Equal(t, []pool.Use{{Cost: 4}}, got)
}

func TestLogins_StandingIsRoomSpentOrUnknown(t *testing.T) {
	t.Parallel()

	spentUses := func(context.Context, string, time.Time) ([]pool.Use, error) {
		return []pool.Use{{At: countedEpoch.Add(5*time.Hour + time.Minute), Cost: 9}}, nil
	}
	roomUses := func(context.Context, string, time.Time) ([]pool.Use, error) { return nil, nil }
	cfg := countedConfig()
	ctx := t.Context()

	room, err := loginsReading(cfg, countedReader(cfg, noUsage, roomUses, clockAt(countedNow))).Standing(ctx, "p", "oc-1")

	require.NoError(t, err)
	assert.Equal(t, flow.Standing{State: flow.StandingRoom}, room)

	spent, err := loginsReading(cfg, countedReader(cfg, noUsage, spentUses, clockAt(countedNow))).Standing(ctx, "p", "oc-1")

	require.NoError(t, err)
	assert.Equal(t, flow.StandingSpent, spent.State)
	assert.Equal(t, countedEpoch.Add(10*time.Hour), spent.Reset)
	assert.Equal(t, "oc-1", spent.Wait.Login)
	assert.Equal(t, countedEpoch.Add(10*time.Hour), spent.Wait.ResetsAt)

	unknown, err := loginsReading(cfg, countedReader(cfg, noUsage, roomUses, clockAt(countedNow))).Standing(ctx, "p", "cx-1")

	require.NoError(t, err)
	assert.Equal(t, flow.Standing{State: flow.StandingUnknown, Reason: "no usage"}, unknown, "a runner that reports no usage and has no counted window is never judged spent")
}

func TestLogins_StandingOfAnUnknownRunnerOrProjectIsAnError(t *testing.T) {
	t.Parallel()

	picks := loginsReading(countedConfig(), noUsage)

	_, err := picks.Standing(t.Context(), "p", "nobody")

	require.ErrorIs(t, err, errUnknownRunner)

	_, err = picks.Standing(t.Context(), "other", "oc-1")

	require.ErrorIs(t, err, errUnknownProject)
}

func TestLogins_APoolOfAnAgentWithACountedWindowRefusesWhileItIsSpent(t *testing.T) {
	t.Parallel()

	spent := func(context.Context, string, time.Time) ([]pool.Use, error) {
		return []pool.Use{{At: countedEpoch.Add(5*time.Hour + time.Minute), Cost: 9}}, nil
	}
	cfg := countedConfig()
	cfg.Runners = cfg.Runners[:1]

	_, err := loginsReading(cfg, countedReader(cfg, noUsage, spent, clockAt(countedNow))).Pick(t.Context(), "p", "1", nil, false)

	var refusal *pool.NoneQualifiesError

	require.ErrorAs(t, err, &refusal)

	reset, known := refusal.ResetAt()
	assert.True(t, known)
	assert.Equal(t, countedEpoch.Add(10*time.Hour), reset)

	cfg.Counted = nil
	login, err := loginsReading(cfg, countedReader(cfg, noUsage, spent, clockAt(countedNow))).Pick(t.Context(), "p", "1", nil, false)

	require.NoError(t, err, "with no window the pool reads nothing, as before")
	assert.Equal(t, "oc-1", login)
}
