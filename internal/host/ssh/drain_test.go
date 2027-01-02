package ssh_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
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

	exectest.RequireFlock(t)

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

// letters are letters of two, three and four bytes that dash 0.5.13 changes in the C locale outside an argument.
const letters = "ü ł € 語 𝄞"

// cLocale runs each call on this machine in the C locale, with the programs of the folder first on the PATH.
type cLocale struct{ localRunner }

func (r cLocale) Run(ctx context.Context, args []string) model.CommandResult {
	words := slices.Index(args, "--") + 2

	return r.localRunner.Run(ctx, slices.Insert(slices.Clone(args), words, "export LC_ALL=C;"))
}

// hostShells are the shells that can be the sh of a host.
var hostShells = []string{"dash", "bash"}

// shellFolder is a folder whose sh is the shell of that name. The test is skipped when this machine lacks the shell.
func shellFolder(t *testing.T, name string) string {
	t.Helper()

	shell, err := exec.LookPath(name)
	if err != nil {
		t.Skip(name + " is not on PATH")
	}

	first := t.TempDir()
	require.NoError(t, os.Symlink(shell, filepath.Join(first, "sh")))

	return first
}

// hostIn is a host whose work root is the folder root and whose programs come from the folder first before the PATH.
func hostIn(t *testing.T, root, first string) *ssh.Host {
	t.Helper()

	h, err := ssh.New("box", configRoot(root), cLocale{localRunner{first: first}})
	require.NoError(t, err)

	return h
}

func TestHostDrain_TheNoteKeepsEachLetterInEachShell(t *testing.T) {
	t.Parallel()

	for _, shell := range hostShells {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			first := shellFolder(t, shell)

			for name, want := range map[string]model.DrainNote{
				"the reason":   note("ana@desk", letters),
				"the name":     note(strings.ReplaceAll(letters, " ", "-")+"@desk", "kernel update"),
				"no reason":    note("ana@desk", ""),
				"a command":    note("ana@desk", "$(touch hit) `touch hit`; touch hit "+letters),
				"quotes":       note("ana@desk", `it's "done" \ '; touch hit; ' `+letters),
				"a format":     note("ana@desk", `%s %n \n \x41 \c `+letters),
				"an option":    note("ana@desk", "-n --help "+letters),
				"a state word": note("ana@desk", "open drained"),
			} {
				root := t.TempDir()
				h := hostIn(t, root, first)
				require.NoError(t, h.Drain(t.Context(), want), name)

				text, err := os.ReadFile(filepath.Join(root, ".beehest", "drain")) //nolint:gosec // the path is inside the temporary folder of the test
				require.NoError(t, err, name)
				assert.Equal(t, want.Line()+"\n", string(text), name)

				got, drained, err := h.DrainNote(t.Context())
				require.NoError(t, err, name)
				assert.True(t, drained, name)
				assert.Equal(t, want, got, name)
				assert.NoFileExists(t, "hit", name)
				assert.NoFileExists(t, filepath.Join(root, "hit"), name)
			}
		})
	}
}

func TestHostDrain_AWorkRootWithLettersIsDrainedInEachShell(t *testing.T) {
	t.Parallel()

	for _, shell := range hostShells {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			first := shellFolder(t, shell)

			root := filepath.Join(t.TempDir(), letters)
			require.NoError(t, os.Mkdir(root, 0o700))

			h := hostIn(t, root, first)
			require.NoError(t, h.Drain(t.Context(), note("ana@desk", "kernel update")))

			files, err := os.ReadDir(filepath.Join(root, ".beehest"))
			require.NoError(t, err)
			require.Len(t, files, 1, "the marker is the only file")
			assert.Equal(t, "drain", files[0].Name())

			got, drained, err := h.DrainNote(t.Context())
			require.NoError(t, err)
			assert.True(t, drained)
			assert.Equal(t, note("ana@desk", "kernel update"), got)
		})
	}
}

func TestHostDrain_TheReadOfTheMarkerEndsAtItsLimitAndDropsACutLetter(t *testing.T) {
	t.Parallel()

	const limit = 512

	for _, shell := range hostShells {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			first := shellFolder(t, shell)

			root := t.TempDir()
			h := hostIn(t, root, first)
			file := filepath.Join(root, ".beehest", "drain")
			require.NoError(t, os.Mkdir(filepath.Dir(file), 0o700))

			for _, letter := range strings.Fields(letters) {
				for kept := range len(letter) + 1 {
					// The read takes kept bytes of the letter. The spaces before it become one space in the note.
					text := "ana" + strings.Repeat(" ", limit-len("ana")-kept) + letter + " later"
					require.NoError(t, os.WriteFile(file, []byte(text), 0o600))

					want := "ana"
					if kept == len(letter) {
						want += " " + letter
					}

					got, drained, err := h.DrainNote(t.Context())
					require.NoError(t, err)
					assert.True(t, drained)
					assert.Equal(t, model.DrainNote{Reason: want}, got, "%d bytes of %s", kept, letter)
				}
			}
		})
	}
}

func TestHostDrain_AMarkerWithAnyTextIsADrain(t *testing.T) {
	t.Parallel()

	for _, shell := range hostShells {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()

			first := shellFolder(t, shell)

			root := t.TempDir()
			h := hostIn(t, root, first)
			file := filepath.Join(root, ".beehest", "drain")
			require.NoError(t, os.Mkdir(filepath.Dir(file), 0o700))

			for text, want := range map[string]model.DrainNote{
				"":               {},
				"\n":             {},
				"open":           {Reason: "open"},
				"open\n":         {Reason: "open"},
				"ü\nopen\n":      {Reason: "ü open"},
				letters:          {Reason: letters},
				"\n" + letters:   {Reason: letters},
				letters + "\n\n": {Reason: letters},
			} {
				require.NoError(t, os.WriteFile(file, []byte(text), 0o600))

				got, drained, err := h.DrainNote(t.Context())
				require.NoError(t, err, "%q", text)
				assert.True(t, drained, "%q", text)
				assert.Equal(t, want, got, "%q", text)
			}
		})
	}
}

func TestHostDrain_AMarkerThatGoesDuringTheReadIsNoError(t *testing.T) {
	t.Parallel()

	head, err := exec.LookPath("head")
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		script string
		want   bool
	}{
		"before its text is read": {"rm -f \"$3\"\nexec " + head + " \"$@\"", false},
		"after its text is read":  {head + " \"$@\"\nrm -f \"$3\"", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root, first := t.TempDir(), t.TempDir()
			require.NoError(t, exectest.Write(filepath.Join(first, "head"), "#!/bin/sh\n"+tc.script+"\n"))

			h := hostIn(t, root, first)
			require.NoError(t, h.Drain(t.Context(), note("ana@desk", "kernel update")))

			got, drained, err := h.DrainNote(t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, drained)
			assert.NoFileExists(t, filepath.Join(root, ".beehest", "drain"))

			if tc.want {
				assert.Equal(t, note("ana@desk", "kernel update"), got)
			}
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
