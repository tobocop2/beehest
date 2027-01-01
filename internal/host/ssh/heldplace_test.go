package ssh_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

const heldState = sshtest.Root + "/work/.beehest/"

const (
	unitRunning  = "LoadState=loaded\nActiveState=active\nSubState=running\nResult=success\nExecMainCode=0\nExecMainStatus=0\n"
	unitStopping = "LoadState=loaded\nActiveState=deactivating\nSubState=stop-sigterm\nResult=timeout\nExecMainCode=0\nExecMainStatus=0\n"
	unitTimedOut = "LoadState=loaded\nActiveState=failed\nSubState=failed\nResult=timeout\nExecMainCode=2\nExecMainStatus=15\n"
)

// heldWait is a submitted job whose marker says what it waits for, on a machine whose load read prints the lines of the holders. The stop limit is 5 minutes and a poll is 10 seconds.
type heldWait struct {
	m      *sshtest.Machine
	h      *ssh.Host
	id     model.JobID
	marker string
	logged *bytes.Buffer
	// each is called before each sleep of the wait with the count of the sleeps.
	each func(poll int)
}

func newHeldWait(t *testing.T, waitsFor, holders string) *heldWait {
	t.Helper()

	w := &heldWait{m: sshtest.New(hosttest.Working), logged: &bytes.Buffer{}}
	cfg := configRoot(sshtest.Root + "/work")
	cfg.StopLimit = 5 * time.Minute

	clock, polls := newClock().clock(), 0
	sleep := clock.Sleep
	clock.Sleep = func(ctx context.Context, d time.Duration) error {
		polls++

		if w.each != nil {
			w.each(polls)
		}

		return sleep(ctx, d)
	}

	w.h, _, _ = newHost(t, w.m, cfg, ssh.WithClock(clock), ssh.WithLogger(slog.New(slog.NewJSONHandler(w.logged, nil))))

	id, err := w.h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: hosttest.PassingCommand, Slot: model.Slot{Class: "gate", Count: 2}})
	require.NoError(t, err)

	w.id, w.marker = id, heldState+string(id)+host.WaitingSuffix
	w.say(waitsFor, holders, 4)

	return w
}

// say sets the marker of the job, the answer of the load read and the count of polls for which the job still runs.
func (w *heldWait) say(waitsFor, holders string, polls int) {
	w.m.Mu.Lock()
	defer w.m.Mu.Unlock()

	unit := w.m.Units[string(w.id)]
	unit.Live = unit.Polls + polls
	w.m.Files[w.marker], w.m.Texts[w.marker] = true, waitsFor
	w.m.Say = map[string]string{loadCall: loadHead + holders + "beehest-df\n" + hosttest.DFBoth}
}

func (w *heldWait) unmark() {
	w.m.Mu.Lock()
	defer w.m.Mu.Unlock()

	delete(w.m.Files, w.marker)
}

// waits are the texts of the lines that the log got for a waiting job.
func (w *heldWait) waits(t *testing.T) []string {
	t.Helper()

	var texts []string

	for line := range strings.Lines(w.logged.String()) {
		var entry struct{ Msg, Job, Wait string }
		require.NoError(t, json.Unmarshal([]byte(line), &entry))

		if entry.Msg == "a job waits on the build host" {
			assert.Equal(t, string(w.id), entry.Job)
			texts = append(texts, entry.Wait)
		}
	}

	return texts
}

func (w *heldWait) loadReads() int {
	w.m.Mu.Lock()
	defer w.m.Mu.Unlock()

	n := 0

	for _, call := range w.m.Calls {
		if strings.HasPrefix(strings.Join(call, " "), loadCall) {
			n++
		}
	}

	return n
}

func TestHeldPlace_AWaitingJobGoesOnWaitingAndTheLogSaysWhoHasItsPlace(t *testing.T) {
	t.Parallel()

	const (
		old  = "beehest-held gate 1 41 beehest-old.service canceled\n"
		live = "beehest-held gate 2 42 beehest-b.service\n"
		stop = "; free it with `systemctl --user stop beehest-old` on the host; if the place stays held after that, end the program of the job by hand"
	)

	for name, c := range map[string]struct{ marker, holders, want string }{
		"a_canceled_job_has_the_slot": {"- slot gate 1", old, "waits for a slot of the class gate; job beehest-old (canceled) has the place" + stop},
		"a_live_and_a_canceled_job":   {"- slot gate 2", old + live, "waits for a slot of the class gate; job beehest-old (canceled) and job beehest-b have the places" + stop},
		"the_whole_host":              {"- whole", "beehest-whole held beehest-old canceled\n", "waits for the job that takes the whole host; job beehest-old (canceled) has the place" + stop},
		"a_live_whole_host_job":       {"- whole", "beehest-whole held beehest-live\n", "waits for the job that takes the whole host; job beehest-live has the place"},
		"the_jobs_before_it":          {"- jobs", "beehest-shared beehest-old.service canceled\n", "waits for the running jobs, because it takes the whole host; job beehest-old (canceled) has the place" + stop},
		"a_drain":                     {"- drain", old, "waits for the end of the drain of this host"},
		"no_marker_text":              {"", old, ""},
		"a_marker_with_the_key_alone": {"run-1:2", old, ""},
		"words_that_are_not_read":     {"- other", old, ""},
		"a_load_that_is_not_read":     {"- slot gate 1", "beehest-held gate\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newHeldWait(t, c.marker, c.holders)

			state, err := w.h.Wait(t.Context(), w.id)

			require.NoError(t, err)
			assert.Equal(t, model.JobSucceeded, state)
			assert.False(t, w.m.Units[string(w.id)].Stopped, "the job goes on waiting")

			var want []string
			if c.want != "" {
				want = []string{c.want}
			}

			assert.Equal(t, want, w.waits(t))
		})
	}
}

func TestHeldPlace_AJobThatWaitsForTheEndOfADrainReadsNoLoad(t *testing.T) {
	t.Parallel()

	w := newHeldWait(t, "- drain", "")
	w.say("- drain", "", 100)

	_, err := w.h.Wait(t.Context(), w.id)

	require.NoError(t, err)
	assert.Equal(t, []string{"waits for the end of the drain of this host"}, w.waits(t))
	assert.Zero(t, w.loadReads(), "the text of a drain names no job, so it needs no read")
}

func TestHeldPlace_TheLogGetsALineAtTheStartAndOneWhenTheHolderChanges(t *testing.T) {
	t.Parallel()

	const first, second = "beehest-held gate 1 41 beehest-a.service\n", "beehest-held gate 1 42 beehest-b.service\n"

	w := newHeldWait(t, "- slot gate 1", first)
	w.say("- slot gate 1", first, 100)
	w.each = func(poll int) {
		if poll == 40 {
			w.say("- slot gate 1", second, 60)
		}
	}

	_, err := w.h.Wait(t.Context(), w.id)

	require.NoError(t, err)
	assert.Equal(t, []string{
		"waits for a slot of the class gate; job beehest-a has the place",
		"waits for a slot of the class gate; job beehest-b has the place",
	}, w.waits(t))
	// 100 polls of 10 seconds cover the first look and three more at 5 minutes apart.
	assert.Equal(t, 4, w.loadReads())
}

func TestHeldPlace_AJobThatReachedItsRunLimitWhileItWaitedNamesTheHolder(t *testing.T) {
	t.Parallel()

	const holder = "beehest-held gate 1 41 beehest-old.service canceled\n"

	for name, c := range map[string]struct {
		// freed is the poll at which the marker goes, and last are the reads of the unit.
		freed  int
		reads  []string
		waited bool
	}{
		"the_limit_ends_the_wait": {2, []string{unitRunning, unitRunning, unitStopping, unitTimedOut}, true},
		"the_job_got_its_place":   {1, []string{unitRunning, unitRunning, unitRunning, unitTimedOut}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newHeldWait(t, "- slot gate 1", holder)
			w.m.Units[string(w.id)].Raw = c.reads
			w.each = func(poll int) {
				if poll == c.freed {
					w.unmark()
				}
			}

			state, err := w.h.Wait(t.Context(), w.id)

			assert.Equal(t, model.JobTimedOut, state)

			if !c.waited {
				require.NoError(t, err)

				return
			}

			var waited *model.WaitedError
			require.ErrorAs(t, err, &waited)
			assert.Contains(t, waited.Wait, "job beehest-old (canceled) has the place")
		})
	}
}

func TestReadLoad_SaysWhoWasCanceledWhoSharesTheHostAndWhoWaits(t *testing.T) {
	t.Parallel()

	load, err := readAnswer(t, loadHead+"beehest-held gate 1 41 beehest-a.service canceled\nbeehest-held gate 2 42 beehest-b.service\nbeehest-whole held beehest-a canceled\n"+
		"beehest-shared beehest-a.service canceled\nbeehest-shared beehest-b.service\nbeehest-shared session-3.scope\n"+
		"beehest-waits beehest-c run-1:2 slot gate 1\nbeehest-waits beehest-d - jobs\nbeehest-waits beehest-e\nbeehest-waits beehest-e run-1:2\nbeehest-waits note - jobs\nbeehest-df\n"+hosttest.DFBoth)

	require.NoError(t, err)
	assert.Equal(t, []bool{true, false}, []bool{load.Held[0].Canceled, load.Held[1].Canceled})
	assert.True(t, load.Whole.Canceled)
	assert.Equal(t, []model.HostUnit{{Unit: "beehest-a", Canceled: true}, {Unit: "beehest-b"}}, load.Shared)
	assert.Equal(t, []model.HostWait{
		{Unit: "beehest-c", Key: "run-1:2", For: []string{"slot", "gate", "1"}},
		{Unit: "beehest-d", Key: "-", For: []string{"jobs"}},
	}, load.Waits)

	for _, bad := range []string{
		"beehest-held gate 1 41 beehest-a.service gone\n", "beehest-held gate 1 41 beehest-a.service canceled 8\n",
		"beehest-whole held beehest-a x\n", "beehest-whole held beehest-a canceled 8\n",
		"beehest-shared\n", "beehest-shared beehest-a.service x\n",
	} {
		_, err := readAnswer(t, loadHead+bad+"beehest-df\n"+hosttest.DFBoth)
		require.ErrorIs(t, err, ssh.ErrLoadText, bad)
	}
}

func TestHeldPlace_TheMarkerOfAWaitingJobSaysWhatItWaitsForAndTheReadListsIt(t *testing.T) {
	t.Parallel()

	exectest.RequireFlock(t)

	gate := model.Slot{Class: "gate", Count: 1}

	for name, c := range map[string]struct {
		holder, waiter model.Slot
		drain          bool
		want           []string
	}{
		"a_slot":                 {gate, gate, false, []string{"slot", "gate", "1"}},
		"the_running_jobs":       {gate, whole("bench"), false, []string{"jobs"}},
		"the_whole_host_job":     {whole("bench"), gate, false, []string{"whole"}},
		"another_whole_host_job": {whole("bench"), whole("bench"), false, []string{"whole"}},
		"the_drain":              {gate, gate, true, []string{"drain"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			holder := newEngine(t, root, "a").submitSlot(c.holder)
			eventually(t, "the holder starts", holder.started)

			if c.drain {
				require.NoError(t, os.WriteFile(filepath.Join(root, ".beehest", host.DrainMarker), nil, 0o600))
			}

			waiter := newEngine(t, root, "b").submitSlot(c.waiter)

			want := "- " + strings.Join(c.want, " ") + "\n"
			eventually(t, "the marker says what the job waits for", func() bool { return waiter.marker() == want })
			assert.False(t, waiter.started())

			if runtime.GOOS != "linux" {
				return // the read script reads /proc
			}

			// The fake machine of the jobs runs no load script, so the read goes to a real shell on the same work root.
			reader, err := ssh.New("gates", configRoot(root), localRunner{})
			require.NoError(t, err)

			load, err := reader.ReadLoad(t.Context())
			require.NoError(t, err)
			assert.Equal(t, []model.HostWait{{Unit: waiter.unit, Key: "-", For: c.want}}, load.Waits)

			old := time.Now().Add(-time.Hour)
			stale := filepath.Join(root, ".beehest", "beehest-gone"+host.WaitingSuffix)
			require.NoError(t, os.WriteFile(stale, []byte("- jobs\n"), 0o600))
			require.NoError(t, os.Chtimes(stale, old, old))

			load, err = reader.ReadLoad(t.Context())
			require.NoError(t, err)
			assert.Len(t, load.Waits, 1, "a marker that no job writes again names no wait")
		})
	}
}

func (j *job) marker() string {
	text, err := os.ReadFile(j.waitingFile())
	if err != nil {
		return ""
	}

	return string(text)
}

func TestHeldPlace_TheMarkerCarriesTheKeyOfTheCall(t *testing.T) {
	t.Parallel()

	for key, want := range map[string]string{"": "-", "item-7-r1:4": "item-7-r1:4", "a b": "'a b'"} {
		m := sshtest.New(hosttest.Working)
		h, _, _ := newHost(t, m, configRoot(sshtest.Root+"/work"))

		id, err := h.Submit(t.Context(), model.JobSpec{Name: "gate", Command: hosttest.PassingCommand, Slot: model.Slot{Class: "gate", Count: 1}, Key: key})

		require.NoError(t, err)
		assert.Contains(t, m.Units[string(id)].Command, "echo "+want+` "$bh_on" > `, key)
	}
}
