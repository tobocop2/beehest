package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// waitProbe is a script that calls "probe" once and the swarm fakes, after e2eSetup.
func waitProbe(t *testing.T, probe func(ts *testscript.TestScript)) testscript.Params {
	t.Helper()

	return testscript.Params{
		Dir:   scriptDirWith(t, "probe\nswarmfakes\n! grep @END@ fake/claude\n"),
		Setup: e2eSetup,
		Cmds: map[string]func(*testscript.TestScript, bool, []string){
			"probe":      func(ts *testscript.TestScript, _ bool, _ []string) { probe(ts) },
			"swarmfakes": cmdSwarmFakes,
		},
	}
}

func TestE2EWaits_AWaitOfAScriptLastsUntilNearTheEndOfTheTest(t *testing.T) {
	t.Parallel()

	testscript.Run(t, waitProbe(t, func(ts *testscript.TestScript) {
		deadline, limited := t.Deadline()
		if !limited {
			return
		}

		want := time.Until(e2eScriptEnd(e2eStart, time.Now(), deadline))
		bound := e2eWaitingFor(ts, "a fact", nil).bound

		if (bound-want).Abs() > e2eWait/10 || bound >= time.Until(deadline) {
			ts.Fatalf("a wait lasts %s, and it must last %s", bound, want)
		}
	}))
}

func TestE2EWaits_AScriptThatStartsLateGivesUpBeforeTestscriptStopsIt(t *testing.T) {
	t.Parallel()

	start := time.Unix(0, 0)
	deadline := start.Add(100 * time.Second)
	// testscript stops its scripts when a tenth of the time from its own start is left.
	stop := start.Add(90 * time.Second)

	for _, after := range []time.Duration{0, 30 * time.Second, 50 * time.Second, 60 * time.Second, 85 * time.Second} {
		end := e2eScriptEnd(start, start.Add(after), deadline)
		assert.Truef(t, end.Before(stop), "a script that starts after %s gives up at %s", after, end.Sub(start))
	}

	assert.Equal(t, start.Add(80*time.Second), e2eScriptEnd(start, start, deadline))
}

func TestE2EWaits_TheSetupCountsALateStartFromTheStartOfTheRun(t *testing.T) {
	t.Parallel()

	deadline, limited := t.Deadline()
	if !limited {
		return
	}

	// The run started twice as long ago as the time that is left, so the share of the whole run ends a wait before the share of the script does.
	start := time.Now().Add(-2 * time.Until(deadline))
	params := waitProbe(t, func(ts *testscript.TestScript) {
		left := time.Until(deadline)
		want := time.Until(e2eScriptEnd(start, time.Now(), deadline))
		bound := e2eWaitingFor(ts, "a fact", nil).bound

		// The share of the script alone is four fifths of the time that is left. The share of the run is five eighths.
		if (bound-want).Abs() > left/20 || bound >= left*7/10 {
			ts.Fatalf("a wait lasts %s of %s, and it must last %s", bound, left, want)
		}
	})
	params.Setup = e2eSetupSince(start)

	testscript.Run(t, params)
}

func TestE2EWaits_AScriptWithoutTheDeadlineOfATestWaitsForTheGuardTime(t *testing.T) {
	t.Parallel()

	runWithinLimit(e2eT{t}, waitProbe(t, func(ts *testscript.TestScript) {
		if bound := e2eWaitingFor(ts, "a fact", nil).bound; bound <= e2eWait/2 || bound > e2eWait {
			ts.Fatalf("a wait lasts %s, and the guard time is %s", bound, e2eWait)
		}
	}), time.Minute)
}

// swarmRun is one run of the fake claude of the swarm scripts, with a sleep that returns at once and brings the event of the test at its call number at.
type swarmRun struct {
	work  string
	body  string
	end   time.Time
	at    int
	event string
}

// run writes the fake claude and its sleep, runs it, and returns the number of sleeps.
func (r swarmRun) run(t *testing.T) int {
	t.Helper()

	text, err := os.ReadFile(filepath.Join("testdata", swarmClaude))
	require.NoError(t, err)

	bin := filepath.Join(r.work, "bin")
	require.NoError(t, os.MkdirAll(bin, e2eFolderMode))

	sleeps := filepath.Join(r.work, "sleeps")
	require.NoError(t, os.WriteFile(sleeps, nil, e2eFileMode))

	script := strings.NewReplacer(e2eWorkMarker, r.work, "@END@", strconv.FormatInt(r.end.Unix(), 10)).Replace(string(text))
	require.NoError(t, exectest.Write(filepath.Join(r.work, "claude"), script))
	require.NoError(t, exectest.Write(filepath.Join(bin, "beehestprompt"), "#!/bin/sh\ncat\n"))
	require.NoError(t, exectest.Write(filepath.Join(bin, "sleep"), "#!/bin/sh\necho >> "+sleeps+"\nif [ \"$(wc -l < "+sleeps+")\" -eq "+strconv.Itoa(r.at)+" ]; then\n"+r.event+"\nfi\n"))

	claude := exec.CommandContext(t.Context(), filepath.Join(r.work, "claude")) //nolint:gosec // G204: the fake claude that this test wrote in its temporary folder
	claude.Dir = r.work
	claude.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "GIT_CEILING_DIRECTORIES=" + filepath.Dir(r.work)}
	claude.Stdin = strings.NewReader("Do the task.\n\n## The task\n\nt1: one task\n\n" + r.body + "\n")
	out, err := claude.CombinedOutput()
	require.NoError(t, err, string(out))

	counted, err := os.ReadFile(sleeps) //nolint:gosec // a file of the test
	require.NoError(t, err)

	return strings.Count(string(counted), "\n")
}

// The event of each mode comes after more sleeps than any count of a loop allowed, so only a wait for the event itself sees it.
const lateEvent = 650

func TestSwarmFake_AModeWaitsForItsEventAndNotForACountOfSleeps(t *testing.T) {
	t.Parallel()

	for mode, event := range map[string]string{
		"late":        "echo 'resolve x' >> calls.log",
		"after-four":  "printf 'task b\\ntask c\\ntask d\\n' >> calls.log",
		"after-start": "printf 'task b\\ntask c\\n' >> calls.log",
		"in-landing":  "mkdir -p forge; echo 'MergePR 1' >> forge/calls.log",
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			run := swarmRun{work: t.TempDir(), body: mode + " t1.txt", end: time.Now().Add(time.Hour), at: lateEvent, event: event}

			assert.Equal(t, lateEvent, run.run(t))
			assert.NoFileExists(t, filepath.Join(run.work, "harness-fault"))
		})
	}
}

func TestSwarmFake_AWaitWhoseEventNeverComesEndsAtTheEndAndSaysSo(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(work, "rendezvous"), nil, e2eFileMode))
	run := swarmRun{work: work, body: "after-four t1.txt", end: time.Now().Add(-time.Second), event: ":"}

	run.run(t)

	fault, err := os.ReadFile(filepath.Join(work, "harness-fault")) //nolint:gosec // a file of the test
	require.NoError(t, err)
	assert.Equal(t, "after-four t1\n", string(fault))
}

func TestSwarmFake_TheFirstTaskOfARendezvousWaitsForASlowPeer(t *testing.T) {
	t.Parallel()

	work := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(work, "rendezvous"), nil, e2eFileMode))
	run := swarmRun{work: work, body: "one task", end: time.Now().Add(time.Hour), at: 150, event: ": > running/other; : > saw-other; : > arrived-3"}

	run.run(t)

	seen, err := os.ReadFile(filepath.Join(work, "concurrency.log")) //nolint:gosec // a file of the test
	require.NoError(t, err)
	assert.Equal(t, "2\n", string(seen))
}
