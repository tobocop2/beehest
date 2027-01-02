package flow

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// syncText is a writer that a timer goroutine and a test can use together.
type syncText struct {
	mu   sync.Mutex
	text strings.Builder
}

func (s *syncText) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.text.Write(p)
}

func (s *syncText) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.text.String()
}

func TestLockNotice_ALineComesOnceAfterTheDelay(t *testing.T) {
	t.Parallel()

	out := &syncText{}
	notice := newLockNotice(out, 10*time.Millisecond, "waiting for the lock")

	require.Eventually(t, func() bool { return out.String() != "" }, time.Minute, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	notice.end()

	assert.Equal(t, "waiting for the lock\n", out.String(), "one line for one wait")
}

func TestLockNotice_AnEndBeforeTheDelayPrintsNothing(t *testing.T) {
	t.Parallel()

	out := &syncText{}
	notice := newLockNotice(out, 100*time.Millisecond, "waiting for the lock")
	notice.end()
	time.Sleep(300 * time.Millisecond)

	assert.Empty(t, out.String(), "a wait that ended before the delay says nothing")
}

func TestLockNotice_ANilWriterPrintsNothingAndEndsCleanly(t *testing.T) {
	t.Parallel()

	notice := newLockNotice(nil, time.Millisecond, "waiting for the lock")
	time.Sleep(20 * time.Millisecond)

	assert.NotPanics(t, notice.end)
}

func TestHoldProbe_AWaitInThisProcessEndsWhenTheHolderUnlocks(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	held := lockFile(dir, probeLockName)
	require.NoError(t, held.Lock())

	taken := make(chan error, 1)

	go func() {
		probe, err := holdProbe(dir, nil)
		if err == nil {
			err = probe.Unlock()
		}

		taken <- err
	}()

	select {
	case err := <-taken:
		t.Fatalf("holdProbe returned while the lock was held: %v", err)
	case <-time.After(200 * time.Millisecond):
	}

	require.NoError(t, held.Unlock())
	require.NoError(t, <-taken)
}

func TestHoldProbe_AShortWaitInAProcessThatLivesOnPrintsNothing(t *testing.T) {
	t.Parallel()

	const after = 150 * time.Millisecond

	dir := t.TempDir()
	held := lockFile(dir, probeLockName)
	require.NoError(t, held.Lock())

	go func() {
		time.Sleep(after / 5)
		assert.NoError(t, held.Unlock())
	}()

	out := &syncText{}
	probe, err := holdProbeAfter(dir, out, after)
	require.NoError(t, err)

	time.Sleep(2 * after)
	require.NoError(t, probe.Unlock())

	assert.Empty(t, out.String(), "a wait that ended before the delay says nothing, even when the process lives on")
}

func TestEngineWatch_ALongWaitForProbeLockSaysSoOnProgress(t *testing.T) {
	t.Parallel()

	out := &syncText{}
	opts := probeWaitOptions(t.TempDir())
	opts.Progress = out

	client, err := OpenClient(t.Context(), opts, ReleaseDeps{})
	require.NoError(t, err)

	t.Cleanup(func() { require.NoError(t, client.Close()) })

	held := lockFile(client.dir, probeLockName)
	require.NoError(t, held.Lock())

	go func() {
		time.Sleep(waitNotice + 500*time.Millisecond)
		assert.NoError(t, held.Unlock())
	}()

	watch := client.watchEngine(testItem, "run-1")
	require.NoError(t, watch.check())

	assert.Equal(t, 1, strings.Count(out.String(), probeLockName), "the watch of a run says once what it waits for: %q", out.String())
}
