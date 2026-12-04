package skypilot

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestLog_ReadsTheLastSixteenKilobytesOfTheLogFileOnTheHeadNodeAndNeverAsksSkyForTheLog(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "SUCCEEDED"), "queue")
	ssh.Plan("the end of the log", "sh", "-c")

	got, err := h.Log(t.Context(), lostJobID)

	require.NoError(t, err)
	assert.Equal(t, "the end of the log", got)
	assert.False(t, sky.Called("logs"), "sky logs reads lines, so it is not asked for the log")
	assert.True(t, ssh.CalledContaining(`tail -c "$2" "$p"`))
	assert.True(t, ssh.Called(model.ShellQuote("~/sky_logs/job"), model.ShellQuote("16384")), "the head node gets the log path of the queue and the byte count")
}

func TestLog_ANinetySixStepGateWithNamesOfTheLongestLengthKeepsTheCodeOfEveryStep(t *testing.T) {
	t.Parallel()

	const count = 96

	sky, ssh := &skyWithLines{Scripted: &proctest.Scripted{}}, &headWithTail{}
	h, err := New(clusterName, hostConfig(nil), sky, ssh, WithNonce(func() string { return "n1" }))
	require.NoError(t, err)

	sky.Plan(upList, "status")
	sky.Plan(queuedJob(7, "gate-n1", "FAILED"), "queue")

	log, markers := gateLog(count)
	sky.log, ssh.log = log, log

	got, err := h.Log(t.Context(), lostJobID)

	require.NoError(t, err)
	require.Greater(t, strings.Count(log[len(log)-16384:], "\n"), 200, "the closing block holds more lines than a read of 200 lines")

	for _, marker := range markers {
		assert.Equal(t, 1, strings.Count(got, marker), "the log read keeps %s", marker)
	}
}

func TestLog_AJobThatTheQueueDoesNotListOrThatHasNoLogPathHasNoLogToRead(t *testing.T) {
	t.Parallel()

	for name, queue := range map[string]string{
		"the queue lists no such job": queuedJob(8, "gate-n1", "SUCCEEDED"),
		"the log path is empty":       strings.Replace(queuedJob(7, "gate-n1", "SUCCEEDED"), "~/sky_logs/job", "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, sky, ssh := newJobHost(t)
			sky.Plan(queue, "queue")

			_, err := h.Log(t.Context(), lostJobID)

			require.ErrorContains(t, err, "lists no log for the job")
			assert.Empty(t, ssh.Calls, "no read of a log goes to the head node")
		})
	}
}

func TestLog_ReadsTheQueueBeforeTheLaunchHashAndFailsOnAQueueThatItCannotRead(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.Plan(queuedJob(7, "gate-n1", "SUCCEEDED"), "queue")
	ssh.Plan("the log", "sh", "-c")

	_, err := h.Log(t.Context(), lostJobID)

	require.NoError(t, err)
	assert.Equal(t, []string{"queue", "status"}, firstWords(sky), "a cluster that came back between the reads is seen by the second read")

	sky.PlanFail("boom", "queue")

	_, err = h.Log(t.Context(), lostJobID)

	require.ErrorIs(t, err, link.ErrCommand)
}

func TestLog_ReadsTheLogOfTheJobThatTheIdNamesWhenTheQueueListsOtherJobsFirst(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.Plan(`{"lane-host": [`+
		`{"job_id": 6, "job_name": "gate-n0", "status": "SUCCEEDED", "log_path": "~/sky_logs/job6"},`+
		`{"job_id": 7, "job_name": "gate-n1", "status": "SUCCEEDED", "log_path": "~/sky_logs/job7"}]}`, "queue")
	ssh.Plan("the end of the log", "sh", "-c")

	_, err := h.Log(t.Context(), lostJobID)

	require.NoError(t, err)
	assert.True(t, ssh.Called(model.ShellQuote("~/sky_logs/job7"), model.ShellQuote("16384")), "the tail call carries the log path of job 7")
	assert.False(t, ssh.CalledContaining("job6"), "the log path of job 6 is not read")
}

func TestLog_AClusterThatIsGoneWhenTheQueueCannotBeReadIsALostJobAndKeepsTheQueueError(t *testing.T) {
	t.Parallel()

	h, sky, ssh := newJobHost(t)
	sky.PlanFail("boom", "queue")
	sky.Plan(`[{"name": "other", "status": "UP", "cluster_hash": "h9"}]`, "status")

	_, err := h.Log(t.Context(), lostJobID)

	require.ErrorIs(t, err, host.ErrLost)
	require.ErrorIs(t, err, link.ErrCommand)
	assert.Empty(t, ssh.Calls)
}

func TestTailShell_PrintsTheLastBytesOfTheLogFileOfAPathInARealShell(t *testing.T) {
	login := t.TempDir()
	t.Setenv("HOME", login)

	folder := filepath.Join(login, "job folder")
	require.NoError(t, os.MkdirAll(folder, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "run.log"), []byte("in the folder\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(login, "short.log"), []byte("short\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(login, "long.log"), []byte(strings.Repeat("a", 23616)+strings.Repeat("b", 16384)), 0o600))

	for _, tc := range []struct{ name, path, want string }{
		{"a file of the login folder with ~/", "~/short.log", "short\n"},
		{"a folder with ~/ holds run.log", "~/job folder", "in the folder\n"},
		{"a folder holds run.log", folder, "in the folder\n"},
		{"a path with a space", filepath.Join(folder, "run.log"), "in the folder\n"},
		{"a short file is printed whole", filepath.Join(login, "short.log"), "short\n"},
		{"a file over 16384 bytes is cut to 16384", filepath.Join(login, "long.log"), strings.Repeat("b", 16384)},
		{"a missing file fails", "~/missing.log", ""},
		{"an empty path fails", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := exec.CommandContext(t.Context(), "sh", "-c", tailShell, "sh", tc.path, "16384").Output() //nolint:gosec // fixed script, arguments from the test

			if tc.want == "" {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(out))
		})
	}
}

// skyWithLines is a sky runner that also answers `sky logs --tail <lines>` with the last lines of its log, as sky does.
type skyWithLines struct {
	*proctest.Scripted
	log string
}

func (s *skyWithLines) Run(ctx context.Context, args []string) model.CommandResult {
	at := slices.Index(args, "--tail")
	if !slices.Contains(args, "logs") || at < 0 {
		return s.Scripted.Run(ctx, args)
	}

	lines := strings.SplitAfter(s.log, "\n")
	keep := atoi(args[at+1])

	return ok(strings.Join(lines[max(0, len(lines)-keep):], ""))
}

// headWithTail is an ssh runner that answers the tail script of Log with the last bytes of its log, as `tail -c` does. The byte count is the last word.
type headWithTail struct{ log string }

func (h *headWithTail) Run(_ context.Context, args []string) model.CommandResult {
	return ok(h.log[max(0, len(h.log)-atoi(args[len(args)-1])):])
}

// stepOutput is the bytes of output that each step of the test gate keeps: 96 steps of it and their marker lines fit in the 16 KiB tail.
const (
	stepOutput = 60
	stepLines  = 3
)

// gateLog returns the log of a gate of count steps with names of the longest length, and the marker line of each step.
func gateLog(count int) (string, []string) {
	var log strings.Builder

	log.WriteString(strings.Repeat("the output of a step before the closing block\n", 4000))

	markers := make([]string, 0, count)

	for n := range count {
		marker := fmt.Sprintf("beehest-gate-step %s%02d rc=0", strings.Repeat("n", model.MaxStepName-2), n)
		markers = append(markers, marker)

		log.WriteString(strings.Repeat(strings.Repeat("x", stepOutput/stepLines-1)+"\n", stepLines) + marker + "\n")
	}

	return log.String(), markers
}
