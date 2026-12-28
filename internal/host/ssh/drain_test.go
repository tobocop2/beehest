package ssh_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
	"github.com/tobocop2/beehest/internal/model"
)

// drainFile is the drain marker of the work root of an engine.
func (e *engine) drainFile() string { return filepath.Join(e.root, ".beehest", "drain") }

// waitingFile is the marker of a job that waits.
func (j *job) waitingFile() string {
	return filepath.Join(j.e.root, ".beehest", j.unit+".waiting")
}

func TestHostDrain_ARunningJobFinishesAndAWaitingJobDoesNotStart(t *testing.T) {
	t.Parallel()

	requireFlock(t)

	root := t.TempDir()
	a, b := newEngine(t, root, "a"), newEngine(t, root, "b")

	ja := a.submit("mutation", 1)
	eventually(t, "the first job starts", ja.started)

	jb := b.submit("mutation", 1)
	eventually(t, "the second job waits", func() bool { return exists(jb.waitingFile()) })

	require.NoError(t, os.WriteFile(a.drainFile(), nil, 0o600))
	ja.release()
	require.NoError(t, ja.wait(), "the drain does not stop the running job")

	still(t, "the waiting job started on a drained host", jb.started)
	still(t, "the waiting job started on a drained host at a later try", jb.started)
	assert.FileExists(t, jb.waitingFile())

	require.NoError(t, os.Remove(a.drainFile()))
	eventually(t, "the waiting job starts after the drain ended", jb.started)
}

func TestSubmit_AReplayOnADrainedHostFindsTheJobThatItStarted(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	h, _, _ := newHost(t, m, config())
	spec := model.JobSpec{Name: "gate", Command: "true", Key: "run-1/gate"}

	first, err := h.Submit(t.Context(), spec)
	require.NoError(t, err)

	m.Mu.Lock()
	m.Files[sshtest.Root+"/work/.beehest/drain"] = true
	m.Mu.Unlock()

	again, err := h.Submit(t.Context(), spec)
	require.NoError(t, err, "the job runs already, so the replay takes no new place on the host")
	assert.Equal(t, first, again)

	spec.Key = "run-2/gate"
	_, err = h.Submit(t.Context(), spec)
	require.ErrorIs(t, err, ssh.ErrDraining)
	require.ErrorContains(t, err, "is drained, with no name on record. Run `beehest host resume ")
	require.ErrorContains(t, err, "then `beehest resume <item>`")
	assert.Len(t, m.Units, 1, "a refused job starts no unit")
}

// note is the note of a person at a fixed time.
func note(by, reason string) model.DrainNote {
	return model.DrainNote{Since: time.Date(2026, time.December, 27, 9, 10, 0, 0, time.UTC), By: by, Reason: reason}
}

// realHost is a host whose commands run on this machine with the work root in a temporary folder.
func realHost(t *testing.T) (*ssh.Host, string) {
	t.Helper()

	root := t.TempDir()
	h, err := ssh.New("box", configRoot(root), localRunner{})
	require.NoError(t, err)

	return h, root
}

func TestHostDrain_TheMarkerKeepsTheFirstPersonTimeAndReason(t *testing.T) {
	t.Parallel()

	h, root := realHost(t)

	_, drained, err := h.DrainNote(t.Context())
	require.NoError(t, err)
	assert.False(t, drained)

	require.NoError(t, h.Drain(t.Context(), note("ana@desk", "kernel update")))
	require.NoError(t, h.Drain(t.Context(), note("ben@desk", "disk")), "a second drain is no error")

	got, drained, err := h.DrainNote(t.Context())
	require.NoError(t, err)
	assert.True(t, drained)
	assert.Equal(t, note("ana@desk", "kernel update"), got)

	require.NoError(t, h.Resume(t.Context()))
	assert.NoFileExists(t, filepath.Join(root, ".beehest", "drain"))
	require.NoError(t, h.Resume(t.Context()), "a resume of a host that is not drained is no error")
}

func TestHostDrain_ATextInTheReasonOrTheNameRunsNothingOnTheHost(t *testing.T) {
	t.Parallel()

	for name, text := range map[string]string{
		"a command":         "$(touch hit) `touch hit`; touch hit",
		"quotes":            `it's "done" \ '; touch hit; '`,
		"a format":          `%s %n \n \x41`,
		"an option":         "-n --help",
		"letters of a name": "Übung für Ana",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, root := realHost(t)
			want := note("ana@desk", text)
			require.NoError(t, h.Drain(t.Context(), want))

			got, drained, err := h.DrainNote(t.Context())
			require.NoError(t, err)
			assert.True(t, drained)
			assert.Equal(t, want, got)
			assert.NoFileExists(t, "hit")
			assert.NoFileExists(t, filepath.Join(root, "hit"))
		})
	}
}

func TestHostDrain_ADrainThatCannotBeWrittenIsAnError(t *testing.T) {
	t.Parallel()

	h, root := realHost(t)
	require.NoError(t, os.Symlink(filepath.Join(root, "missing", "file"), filepath.Join(root, "link")))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".beehest"), 0o700))
	require.NoError(t, os.Rename(filepath.Join(root, "link"), filepath.Join(root, ".beehest", "drain")))

	require.Error(t, h.Drain(t.Context(), note("ana@desk", "")), "the marker is not there after the write, so the host is not drained")
}

// resumeRunner runs each call on this machine, and removes the marker after each call that names it.
type resumeRunner struct {
	localRunner

	marker string
}

func (r resumeRunner) Run(ctx context.Context, args []string) model.CommandResult {
	result := r.localRunner.Run(ctx, args)

	if strings.Contains(strings.Join(args, " "), r.marker) {
		if err := os.RemoveAll(r.marker); err != nil {
			return model.CommandResult{ExitCode: failed, Stderr: err.Error()}
		}
	}

	return result
}

// fullDisk runs each call on this machine with a limit of zero bytes for each file that it writes.
type fullDisk struct{ localRunner }

func (r fullDisk) Run(ctx context.Context, args []string) model.CommandResult {
	words := slices.Index(args, "--") + 2

	return r.localRunner.Run(ctx, slices.Insert(slices.Clone(args), words, "trap '' XFSZ; ulimit -f 0;"))
}

func TestHostDrain_AResumeDuringTheReadOfTheNoteIsNoError(t *testing.T) {
	t.Parallel()

	h, root := realHost(t)
	require.NoError(t, h.Drain(t.Context(), note("ana@desk", "kernel update")))

	h, err := ssh.New("box", configRoot(root), resumeRunner{marker: filepath.Join(root, ".beehest", "drain")})
	require.NoError(t, err)

	got, drained, err := h.DrainNote(t.Context())
	require.NoError(t, err)
	assert.True(t, drained)
	assert.Equal(t, note("ana@desk", "kernel update"), got)

	_, drained, err = h.DrainNote(t.Context())
	require.NoError(t, err)
	assert.False(t, drained)
}

func TestHostDrain_AMarkerThatCannotBeReadIsAnErrorWithItsReason(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	h, root := realHost(t)
	require.NoError(t, h.Drain(t.Context(), note("ana@desk", "")))
	require.NoError(t, os.Chmod(filepath.Join(root, ".beehest", "drain"), 0o000))

	_, _, err := h.DrainNote(t.Context())
	require.ErrorContains(t, err, "ermission denied")
}

func TestHostDrain_AWriteThatFailsLeavesNoMarkerAndNoOtherFile(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	h, err := ssh.New("box", configRoot(root), fullDisk{})
	require.NoError(t, err)

	require.Error(t, h.Drain(t.Context(), note("ana@desk", "kernel update")))

	files, err := os.ReadDir(filepath.Join(root, ".beehest"))
	require.NoError(t, err)
	assert.Empty(t, files, "an empty marker would drain the host with no name on record")
}

func TestHostDrain_AReadThatFailsIsAnErrorAndNeverAnOpenHost(t *testing.T) {
	t.Parallel()

	for name, plan := range map[string]func(*sshtest.Machine){
		"the root":            func(m *sshtest.Machine) { m.Fail = map[string]int{"test -d": failed} },
		"the link":            func(m *sshtest.Machine) { m.Fail = map[string]int{"sh": dropped} },
		"the marker":          func(m *sshtest.Machine) { m.Fail = map[string]int{"sh": failed} },
		"an answer of no use": func(m *sshtest.Machine) { m.Say = map[string]string{"sh": "hello\n"} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := machineWith(nil, nil)
			h, _, _ := newHost(t, m, config())
			require.NoError(t, h.Drain(t.Context(), note("ana@desk", "")))

			plan(m)
			h, _, _ = newHost(t, m, config())

			_, _, err := h.DrainNote(t.Context())
			require.Error(t, err)

			_, err = h.Submit(t.Context(), model.JobSpec{Name: "x", Command: "x"})
			require.Error(t, err)
			assert.Empty(t, m.Units)
		})
	}
}
