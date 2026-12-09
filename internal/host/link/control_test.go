package link_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

const sharedPath = `ControlPath="/state/ssh-control/%C"`

func shared() link.Options {
	return link.Options{Block: "ssh", ControlPersist: time.Minute, ControlDir: "/state/ssh-control"}
}

func argsOf(t *testing.T, o link.Options, credentials model.HostCredentials) []string {
	t.Helper()

	ssh := proctest.Always(model.CommandResult{})

	l, err := link.ForMachine("gates", o, ssh)
	require.NoError(t, err)

	l.WithCredentials(credentials).Exec(t.Context(), "true")
	require.Len(t, ssh.Calls, 1)

	return ssh.Calls[0]
}

func TestForMachine_ShareOneConnectionBetweenTheCallsAfterTheOptionsOfTheLinkAndBeforeTheTarget(t *testing.T) {
	t.Parallel()

	args := argsOf(t, shared(), "")

	assert.Equal(t, []string{
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-o", "StrictHostKeyChecking=yes",
		"-o", "ControlMaster=auto", "-o", "ControlPersist=60", "-o", sharedPath, "--", "gates", "true",
	}, args)
}

func TestForMachine_ASharedConnectionNeedsAnIdleTimeAndAFolder(t *testing.T) {
	t.Parallel()

	for name, opts := range map[string]link.Options{
		"idle time zero": {ControlDir: "/state/ssh-control"},
		"no folder":      {ControlPersist: time.Minute},
		"neither":        {},
	} {
		assert.NotContains(t, strings.Join(argsOf(t, opts, ""), " "), "Control", name)
	}
}

func TestForMachine_ACredentialsNoneLinkHoldsNoControlOptionOfTheSharing(t *testing.T) {
	t.Parallel()

	args := strings.Join(argsOf(t, shared(), model.HostCredentialsNone), " ")

	assert.NotContains(t, args, "ControlMaster=auto")
	assert.NotContains(t, args, "ControlPersist")
	assert.Equal(t, 1, strings.Count(args, "ControlMaster"))
	assert.Equal(t, 1, strings.Count(args, "ControlPath"))
	assert.Contains(t, args, "-o ControlMaster=no -o ControlPath=none")
}

func TestForMachine_APercentSignInTheFolderIsEscapedAndTheWholePathIsQuoted(t *testing.T) {
	t.Parallel()

	o := shared()
	o.ControlDir = "/state 100%/ssh-control"

	assert.Contains(t, argsOf(t, o, ""), `ControlPath="/state 100%%/ssh-control/%C"`)
}

func TestForMachine_ARefusalOfTheControlFolderNamesTheKeyAndTheFix(t *testing.T) {
	t.Parallel()

	tooLong := shared()
	tooLong.ControlDir = "/" + strings.Repeat("x", 47) // 48 + 1 + 40 + 17 = 106 bytes

	// macOS binds a socket path of 103 bytes and fails on 104, because sun_path holds 104 bytes with the NUL.
	atLimit := shared()
	atLimit.ControlDir = "/" + strings.Repeat("x", 44) // 45 + 1 + 40 + 17 = 103 bytes

	overLimit := shared()
	overLimit.ControlDir = "/" + strings.Repeat("x", 45) // 46 + 1 + 40 + 17 = 104 bytes

	quote := shared()
	quote.ControlDir = `/state"/ssh-control`

	backslash := shared()
	backslash.ControlDir = `/state\ssh-control`

	control := shared()
	control.ControlDir = "/state\n/ssh-control"

	_, err := link.ForMachine("gates", atLimit, proctest.Always(model.CommandResult{}))
	require.NoError(t, err, "a path of 103 bytes is the longest that binds")

	for name, tc := range map[string]struct {
		opts link.Options
		fix  string
	}{
		"too long":  {tooLong, "BEEHEST_STATE_DIR"},
		"104 bytes": {overLimit, "104 bytes, and the limit is 103"},
		"quote":     {quote, "use another state folder"},
		"backslash": {backslash, "use another state folder"},
		"control":   {control, "use another state folder"},
	} {
		tc.opts.At = "p.star:3:4"

		_, err := link.ForMachine("gates", tc.opts, proctest.Always(model.CommandResult{}))

		require.ErrorIs(t, err, link.ErrConfig, name)
		assert.Contains(t, err.Error(), "`host.ssh.control_persist` to `0`", name)
		assert.Contains(t, err.Error(), tc.fix, name)
		assert.Contains(t, err.Error(), "p.star:3:4", name)
	}
}

func TestForMachine_ALongFolderIsNoErrorWhenTheSharingIsOff(t *testing.T) {
	t.Parallel()

	o := shared()
	o.ControlDir = "/" + strings.Repeat("x", 200)
	o.ControlPersist = 0

	_, err := link.ForMachine("gates", o, proctest.Always(model.CommandResult{}))

	require.NoError(t, err)
}

func TestControlFolder_MakesTheFolderInTheStateFolderWithModeOwnerOnly(t *testing.T) {
	t.Parallel()

	state := t.TempDir()

	dir, err := link.ControlFolder(state)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(state, "ssh-control"), dir)

	info, err := os.Lstat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())

	again, err := link.ControlFolder(state)
	require.NoError(t, err)
	assert.Equal(t, dir, again, "a second call accepts the folder it made")
}

func TestControlFolder_RefusesAFolderThatIsNotOwnerOnlyOrNotAFolder(t *testing.T) {
	t.Parallel()

	wrongMode := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(wrongMode, "ssh-control"), 0o500)) // the umask can only remove bits, so the mode stays unlike 0700

	linked := t.TempDir()
	elsewhere := t.TempDir()
	require.NoError(t, os.Symlink(elsewhere, filepath.Join(linked, "ssh-control")))

	file := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(file, "ssh-control"), nil, 0o600))

	for name, tc := range map[string]struct {
		state string
		words string
	}{
		"a mode other than 0700": {wrongMode, "has mode 0500, and beehest needs 0700"},
		"a link to a folder":     {linked, "is not a folder"},
		"a file in its place":    {file, "cannot make the folder"},
	} {
		_, err := link.ControlFolder(tc.state)

		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.words, name)
	}
}

func TestShare_NamesTheKeyInEveryRefusalOfTheFolder(t *testing.T) {
	t.Parallel()

	wrongMode := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(wrongMode, "ssh-control"), 0o500))

	linked := t.TempDir()
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(linked, "ssh-control")))

	file := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(file, "ssh-control"), nil, 0o600))

	for name, state := range map[string]string{"mode": wrongMode, "not a folder": linked, "cannot make": file} {
		o := link.Options{Block: "slurm", At: "p.star:3:4", ControlPersist: time.Minute}

		_, err := o.Share("", func() (string, error) { return link.ControlFolder(state) })

		require.ErrorIs(t, err, link.ErrConfig, name)
		assert.Contains(t, err.Error(), "`host.slurm.control_persist` to `0`", name)
		assert.Contains(t, err.Error(), "p.star:3:4", name)
	}
}

func TestShare_MakesTheFolderOnlyForAHostThatSharesAConnection(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		persist     time.Duration
		credentials model.HostCredentials
		calls       int
	}{
		"shares":           {persist: time.Minute, calls: 1},
		"persist zero":     {persist: 0, calls: 0},
		"credentials none": {persist: time.Minute, credentials: model.HostCredentialsNone, calls: 0},
	} {
		calls := 0

		got, err := link.Options{Block: "ssh", ControlPersist: tc.persist}.Share(tc.credentials, func() (string, error) {
			calls++

			return "/state/ssh-control", nil
		})

		require.NoError(t, err, name)
		assert.Equal(t, tc.calls, calls, name)
		assert.Equal(t, tc.calls == 1, got.ControlDir != "", name)
	}
}

func TestShare_AHostWithNoFolderMakerSharesNothing(t *testing.T) {
	t.Parallel()

	got, err := link.Options{Block: "ssh", ControlPersist: time.Minute}.Share("", nil)

	require.NoError(t, err)
	assert.Empty(t, got.ControlDir)
}

func TestControlFolder_RefusesAFolderThatAnotherUserOwns(t *testing.T) {
	t.Parallel()

	_, err := link.ControlFolderFor(t.TempDir(), os.Getuid()+1)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "belongs to another user")
}

func TestDecodeControlPersist_TheDefaultTheOffValueAndTheEdges(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		block *model.Block
		want  time.Duration
	}{
		"left out":    {model.NewBlock("t", nil), time.Minute},
		"a nil block": {nil, time.Minute},
		"zero":        {model.NewBlock("t", []model.BlockEntry{model.TextEntry(link.ControlPersistKey, "0")}), 0},
		"one second":  {model.NewBlock("t", []model.BlockEntry{model.TextEntry(link.ControlPersistKey, "1s")}), time.Second},
		"two hours":   {model.NewBlock("t", []model.BlockEntry{model.TextEntry(link.ControlPersistKey, "2h")}), 2 * time.Hour},
	} {
		got, err := link.DecodeControlPersist(tc.block, "slurm")

		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
}

func TestDecodeControlPersist_RefusesWhatSshReadsWrongAndNamesTheKeyOfTheBlock(t *testing.T) {
	t.Parallel()

	for _, text := range []string{"-1s", "-1m", "abc", "", "999ms", "1500ms", "1s500ms"} {
		_, err := link.DecodeControlPersist(model.NewBlock("p.star:1:2", []model.BlockEntry{model.TextEntry(link.ControlPersistKey, text)}), "slurm")

		require.ErrorIs(t, err, link.ErrConfig, text)
		assert.Contains(t, err.Error(), "`host.slurm.control_persist` must be a whole number of seconds", text)
		assert.Contains(t, err.Error(), "p.star:1:2", text)
	}
}
