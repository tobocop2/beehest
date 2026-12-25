package cli_test

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
)

const (
	gaveUpText   = "gave up after 2m0s, because the database did not answer. Check that the database server runs and answers"
	runAgainText = "run the command again"
)

// slowStore is a client whose store takes each message after the given time, or never when its command gives up first.
type slowStore struct {
	*fakeSteering

	ctx  context.Context //nolint:containedctx // the real client holds the context of its command too
	time time.Duration
	// opens and closes are the times that the open and the close of the client take.
	opens, closes time.Duration
	// writes is set when the write of the message began before the store went silent.
	writes bool
	// quick are the items whose runs take an answer at once.
	quick []string
}

func endsAfter(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (s slowStore) take(ctx context.Context, key string) error {
	err := endsAfter(ctx, s.time)
	if err != nil && s.writes {
		return &flow.UnsureSendError{Command: "beehest send", Key: key, Cause: err}
	}

	return err
}

func (s slowStore) Send(string, flow.Outgoing) (string, error) { return "id-1", s.take(s.ctx, "k1") }

func (s slowStore) Say(string, flow.TalkMessage) (string, error) { return "id-1", s.take(s.ctx, "k1") }

func (s slowStore) Answer(string, flow.Reply) (string, error) { return "", s.take(s.ctx, "k1") }

func (s slowStore) AnswerWithin(ctx context.Context, item string, reply flow.Reply) (string, error) {
	choice, err := s.fakeSteering.Answer(item, reply)
	if err != nil || slices.Contains(s.quick, item) {
		return choice, err
	}

	return choice, s.take(ctx, reply.Key)
}

func (s slowStore) Close() error {
	if s.closes == 0 {
		return nil
	}

	time.Sleep(s.closes)

	return errFake
}

// onStore runs a command over a slow store, on a clock that jumps, and returns its exit code, its output and the time that it took. The person stops the command after the time stop, when it is set.
func onStore(t *testing.T, rig *flowRig, store slowStore, stop time.Duration, args ...string) (code int, stdout, stderr string, took time.Duration) {
	t.Helper()

	factory := rig.factory()
	factory.Client = func(ctx context.Context, _ config.Config, _ flow.Options) (cli.Steering, error) {
		store.fakeSteering, store.ctx = rig.steering, ctx

		return store, endsAfter(ctx, store.opens)
	}

	var out, problems bytes.Buffer

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		if stop > 0 {
			defer time.AfterFunc(stop, cancel).Stop()
		}

		start := time.Now()
		info := cli.BuildInfo{Modules: modules(), Registry: registry(), Version: "v9", Flow: factory}
		code = cli.Execute(ctx, append(args, "--config", rig.dir), info, rig.env, &out, &problems)
		took = time.Since(start)
	})

	return code, out.String(), problems.String(), took
}

// threeWaiting is a rig with three runs that wait for an answer.
func threeWaiting(t *testing.T) *flowRig {
	t.Helper()

	rig := newRig(t)
	rig.steering.infos = []flow.RunInfo{waiting("12", "p", "go?"), waiting("13", "p", "go?"), waiting("14", "p", "go?")}

	return rig
}

// oneMessage are the commands that send one message.
func oneMessage() map[string][]string {
	return map[string][]string{
		"send":   {"send", "12", "--topic", "go", "x"},
		"say":    {"say", "12", "hello"},
		"answer": {"answer", "12", "yes"},
	}
}

func TestSendingCommands_GiveUpAfterTwoMinutesAndSayWhatToDo(t *testing.T) {
	t.Parallel()

	for name, args := range oneMessage() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			code, _, stderr, took := onStore(t, newRig(t), slowStore{time: time.Hour}, 0, args...)

			assert.Equal(t, 1, code)
			assert.Equal(t, 2*time.Minute, took)
			assert.Contains(t, stderr, gaveUpText+", then "+runAgainText)
		})
	}
}

func TestSendingCommands_AnOpenThatNeverEndsIsGivenUp(t *testing.T) {
	t.Parallel()

	commands := oneMessage()
	commands["answer all"] = []string{"answer", "--all", "yes"}

	for name, args := range commands {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			code, _, stderr, took := onStore(t, threeWaiting(t), slowStore{opens: time.Hour}, 0, args...)

			assert.Equal(t, 1, code)
			assert.Equal(t, 2*time.Minute, took)
			assert.Contains(t, stderr, gaveUpText+", then "+runAgainText)
		})
	}
}

func TestSendingCommands_AWriteThatBeganNamesOnlyTheRepeatWithTheKey(t *testing.T) {
	t.Parallel()

	for name, args := range oneMessage() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			code, _, stderr, _ := onStore(t, newRig(t), slowStore{time: time.Hour, writes: true}, 0, args...)

			assert.Equal(t, 1, code)
			assert.Contains(t, stderr, gaveUpText+": ")
			assert.Contains(t, stderr, "To repeat the command, put --key k1 directly after beehest send, so")
			assert.NotContains(t, stderr, runAgainText)
		})
	}
}

func TestSendingCommands_ASlowStoreIsNotGivenUp(t *testing.T) {
	t.Parallel()

	code, stdout, stderr, _ := onStore(t, newRig(t), slowStore{time: 90 * time.Second}, 0, "send", "12", "--topic", "go", "x")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "id-1\n", stdout)
}

func TestSendingCommands_ACloseThatOutlastsTheLimitDoesNotAskForARepeat(t *testing.T) {
	t.Parallel()

	code, stdout, stderr, _ := onStore(t, newRig(t), slowStore{closes: time.Hour}, 0, "send", "12", "--topic", "go", "x")

	assert.Equal(t, 1, code)
	assert.Equal(t, "id-1\n", stdout)
	assert.Contains(t, stderr, errFake.Error())
	assert.NotContains(t, stderr, "gave up")
}

func TestAnswerAll_EachRunGetsTheWholeLimit(t *testing.T) {
	t.Parallel()

	code, stdout, stderr, took := onStore(t, threeWaiting(t), slowStore{opens: 90 * time.Second, time: 90 * time.Second}, 0, "answer", "--all", "yes")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "12\tanswered\n13\tanswered\n14\tanswered\n", stdout)
	assert.Equal(t, 4*90*time.Second, took)
}

func TestAnswerAll_ARunThatReachesTheLimitLeavesTheOthersTheirAnswer(t *testing.T) {
	t.Parallel()

	rig := threeWaiting(t)
	rig.steering.answerErrs = map[string]error{"13": errFake}

	code, stdout, stderr, took := onStore(t, rig, slowStore{time: time.Hour, writes: true, quick: []string{"14"}}, 0, "answer", "--all", "yes", "--key", "k1")

	assert.Equal(t, 1, code)
	assert.Equal(t, "12\tnot known: the database did not answer within 2m0s\n13\trefused: fake failure\n14\tanswered\n", stdout)
	assert.Equal(t, 2*time.Minute, took)
	assert.Equal(t, []string{"answer 12 yes key=k1", "answer 13 yes key=k1", "answer 14 yes key=k1"}, rig.steering.calls)
	assert.Contains(t, stderr, "1 of 3 runs did not take the answer")
	assert.Contains(t, stderr, "it is not known if some runs took the answer: 1 of 3 runs")
	assert.Contains(t, stderr, "put --items 12 --key k1 directly after beehest answer, so")
	assert.NotContains(t, stderr, runAgainText)
}

func TestAnswerAll_AWriteThatFailsForAnotherReasonIsNotKnownAndNotRefused(t *testing.T) {
	t.Parallel()

	rig := threeWaiting(t)
	rig.steering.answerErrs = map[string]error{"13": &flow.UnsureSendError{Key: "k1", Cause: errFake}}

	code, stdout, stderr := rig.execute(t.Context(), "answer", "--all", "yes", "--key", "k1")

	assert.Equal(t, 1, code)
	assert.Equal(t, "12\tanswered\n13\tnot known: fake failure\n14\tanswered\n", stdout)
	assert.Contains(t, stderr, "put --items 13 --key k1 directly after beehest answer, so")
	assert.NotContains(t, stderr, "did not take the answer")
}

func TestAnswerAll_AStopByThePersonEndsTheWholeCommand(t *testing.T) {
	t.Parallel()

	code, stdout, stderr, took := onStore(t, threeWaiting(t), slowStore{time: time.Hour, writes: true}, 10*time.Second, "answer", "--all", "yes", "--key", "k1")

	assert.Equal(t, 1, code)
	assert.Equal(t, 10*time.Second, took)
	assert.Equal(t, "12\tnot known: context canceled\n13\tnot known: context canceled\n14\tnot known: context canceled\n", stdout)
	assert.Contains(t, stderr, "put --items 12,13,14 --key k1 directly after beehest answer, so")
}
