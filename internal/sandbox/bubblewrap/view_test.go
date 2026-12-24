package bubblewrap_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

// socketLine is one row of the socket table of the kernel, for a socket that listens at path.
func socketLine(path string) string {
	return "0000000000000000: 00000002 00000000 00010000 0001 01 12345 " + path + "\n"
}

// socketAt makes a unix socket at path that answers "pong" to each client, and closes it at the end of the test.
func socketAt(t *testing.T, path string) string {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	require.NoError(t, err)

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := w.Write([]byte("pong"))
		assert.NoError(t, err)
	}))
	require.NoError(t, server.Listener.Close())
	server.Listener = ln
	server.Start()
	t.Cleanup(server.Close)

	return path
}

// settledAt is socketAt for a socket that listens for an hour already. Each bubblewrap that starts while the socket goes away fails, so a test that calls it runs alone.
func settledAt(t *testing.T, path string) string {
	t.Helper()

	then := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(socketAt(t, path), then, then))

	return path
}

// shortDir makes a folder with a short path below parent, because the path of a unix socket holds about 100 bytes, and removes it at the end of the test.
func shortDir(t *testing.T, parent string) string {
	t.Helper()

	dir, err := os.MkdirTemp(parent, "bh-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	dir, err = filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	return dir
}

// hostView is the socket table and the resolver file that a test gives the enforcer in place of the ones of the host.
func hostView(t *testing.T, table, resolver string) (tablePath, resolverPath string) {
	t.Helper()

	dir := shortDir(t, varTmp) // a link in /tmp would be made again in the new one
	tablePath, resolverPath = filepath.Join(dir, "unix"), filepath.Join(dir, "resolv.conf")
	require.NoError(t, os.WriteFile(tablePath, []byte("Num       RefCount Protocol Flags    Type St Inode Path\n"+table), 0o600))
	require.NoError(t, os.Symlink(resolver, resolverPath))

	return tablePath, resolverPath
}

// viewOptions returns the options that bubblewrap gets for a plan on a host with the socket table and the resolver file given.
func viewOptions(t *testing.T, plan sandbox.Plan, env []string, table, resolver string) []string {
	t.Helper()

	dir := installed(t, fakeBwrap)
	sockets, resolv := hostView(t, table, resolver)

	child, err := bubblewrap.New(dir).WithHostFiles(sockets, resolv).Start(t.Context(), plan, 0, sandbox.Command{Argv: []string{"true"}, Env: env})
	require.NoError(t, err)
	require.NoError(t, child.Wait())

	options, found := strings.CutSuffix(argsOf(t, dir), "\ntrue\n")
	require.True(t, found, "the command follows the options")

	return strings.Split(options, "\n")
}

func TestView_APlanPathInTheRuntimeFolderIsBoundIntoTheNewOne(t *testing.T) {
	t.Parallel()

	plan := sandbox.Plan{Read: []string{"/run/user/7/podman/podman.sock", "/running"}, Write: []string{"/run/user/7/work"}}

	assert.Equal(t, append(emptyOptions(),
		"--ro-bind-try", "/run/user/7/podman/podman.sock", "/run/user/7/podman/podman.sock",
		"--bind-try", "/run/user/7/work", "/run/user/7/work",
	), optionsOf(t, plan))
}

func TestView_AFolderOfTheSearchPathInTheRuntimeFolderIsBoundAndTheOthersAreNot(t *testing.T) {
	t.Parallel()

	env := []string{"HOME=/run/home", "PATH=/run/current-system/sw/bin:/usr/bin:/bin:/tmp/x/bin:run/x:"}

	assert.Equal(t, append(emptyOptions(), "--ro-bind-try", "/run/current-system/sw/bin", "/run/current-system/sw/bin"),
		viewOptions(t, sandbox.Plan{}, env, "", "/etc/hosts"))
}

func TestView_AResolverFileThatLeadsIntoTheRuntimeFolderIsBound(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("only Linux has the runtime folder")
	}

	target := filepath.Join(shortDir(t, runtimeFolder(t)), "stub-resolv.conf")
	require.NoError(t, os.WriteFile(target, []byte("nameserver 127.0.0.53\n"), 0o600))

	assert.Equal(t, append(emptyOptions(), "--ro-bind-try", target, target), viewOptions(t, sandbox.Plan{}, shell(), "", target))
}

func TestView_ASocketOutsideThePlanIsHiddenAndEveryOtherRowOfTheTableIsLeftAlone(t *testing.T) { //nolint:paralleltest // see settledAt
	dir := shortDir(t, varTmp)
	work := filepath.Join(dir, "w")
	opened := filepath.Join(dir, "r")
	require.NoError(t, os.Mkdir(work, 0o700))
	require.NoError(t, os.Mkdir(opened, 0o700))

	closed := settledAt(t, filepath.Join(dir, "a b.sock"))
	inWork, inRead := settledAt(t, filepath.Join(work, "s")), settledAt(t, filepath.Join(opened, "s"))
	young := socketAt(t, filepath.Join(dir, "young"))
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	require.NoError(t, os.Chtimes(file, time.Unix(1, 0), time.Unix(1, 0)))

	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(dir, link))

	private := ""
	if runtime.GOOS == "linux" {
		private = socketLine(settledAt(t, filepath.Join(shortDir(t, runtimeFolder(t)), "s"))) // the new /run holds no socket, so there is nothing to hide
	}

	table := private + socketLine(closed) + socketLine(closed) + socketLine(filepath.Join(link, "a b.sock")) + socketLine(inWork) + socketLine(inRead) +
		socketLine(young) + socketLine(file) + socketLine(filepath.Join(dir, "gone")) + socketLine("@"+closed) + socketLine("private/smtp") + "\n"
	plan := sandbox.Plan{Read: []string{opened}, Write: []string{work}}

	assert.Equal(t, append(emptyOptions(), "--bind-try", work, work, "--ro-bind", "/dev/null", closed),
		viewOptions(t, plan, shell(), table, "/etc/hosts"), "one socket is hidden once, by its real path")
}

func TestView_AReadPathThatIsALinkIntoAPrivateFolderOpensThePathThatItLeadsTo(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("only Linux has the runtime folder")
	}

	target := socketAt(t, filepath.Join(shortDir(t, runtimeFolder(t)), "s"))
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(target, link))

	options := optionsOf(t, sandbox.Plan{Read: []string{link}})

	assert.Equal(t, []string{"--ro-bind-try", target, target}, options[len(options)-3:], "/var/run/docker.sock names the socket in /run")
}

func TestView_TheLinksOnTheWayToAPathAreMadeAgainInTheNewFolderBeforeTheBinds(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("only Linux has the runtime folder")
	}

	run, disk := shortDir(t, runtimeFolder(t)), shortDir(t, varTmp)
	require.NoError(t, os.MkdirAll(filepath.Join(run, "real", "in"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(disk, "bin"), 0o700))

	for link, text := range map[string]string{
		filepath.Join(run, "one"): "./two", filepath.Join(run, "two"): filepath.Join(run, "real"), filepath.Join(run, "shell"): disk, filepath.Join(disk, "way"): filepath.Join(run, "one"),
	} {
		require.NoError(t, os.Symlink(text, link))
	}

	plan := sandbox.Plan{Read: []string{filepath.Join(disk, "way")}, Write: []string{filepath.Join(run, "one", "in")}}
	env := []string{"PATH=" + filepath.Join(run, "shell", "bin") + ":/usr/bin"}

	assert.Equal(t, append(emptyOptions(),
		"--symlink", "./two", filepath.Join(run, "one"),
		"--symlink", disk, filepath.Join(run, "shell"),
		"--symlink", filepath.Join(run, "real"), filepath.Join(run, "two"),
		"--ro-bind-try", filepath.Join(run, "real"), filepath.Join(run, "real"),
		"--bind-try", filepath.Join(run, "real", "in"), filepath.Join(run, "real", "in"),
	), viewOptions(t, plan, env, "", filepath.Join(run, "one")), "a bind behind a link fails, so each bind names the real path")
}

func TestView_ASocketTableThatCannotBeReadStopsTheStart(t *testing.T) {
	t.Parallel()

	dir := installed(t, fakeBwrap)

	child, err := bubblewrap.New(dir).WithHostFiles(t.TempDir(), "/etc/hosts").Start(t.Context(), sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"true"}, Env: shell()})

	require.ErrorContains(t, err, "bwrap cannot close the sockets of this machine, so the step did not start")
	assert.Nil(t, child)
	assert.NoFileExists(t, filepath.Join(dir, "args"), "bubblewrap never ran")
}

// varTmp is a folder of the disk that is outside the new folders of the command on Linux.
const varTmp = "/var/tmp"

// runtimeFolder returns a folder below /run in which this user can make a socket: the runtime folder of the user, or the lock folder that every user can write.
// A host with neither fails the test, because the test would prove nothing there.
func runtimeFolder(t *testing.T) string {
	t.Helper()

	for _, dir := range []string{"/run/user/" + strconv.Itoa(os.Getuid()), "/run/lock"} {
		if probe, err := os.MkdirTemp(dir, "bh-"); err == nil {
			require.NoError(t, os.Remove(probe))

			return dir
		}
	}

	require.Fail(t, "this user can write no folder below /run")

	return ""
}

// asks runs a real curl under the real bubblewrap with the plan and returns what it printed. The curl sends one request to the unix socket at path.
func asks(t *testing.T, plan sandbox.Plan, path string) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	var out bytes.Buffer

	_, err := bubblewrap.New("/usr/bin").Run(ctx, plan, 0, sandbox.Command{
		Argv: []string{"curl", "--silent", "--show-error", "--max-time", "20", "--unix-socket", path, "http://localhost/"}, Env: shell(), Stdout: &out, Stderr: &out,
	})
	require.NoError(t, err)

	return out.String()
}

// TestRun_ACommandReachesNoSocketOfTheHostUnlessThePlanListsIt runs a real curl under the real bubblewrap. A service on such a socket (the user manager, a container
// engine) starts processes outside the sandbox. On Linux it never skips: a host with no working bubblewrap, no curl or no folder below /run fails the test.
//
//nolint:paralleltest // see settledAt
func TestRun_ACommandReachesNoSocketOfTheHostUnlessThePlanListsIt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap runs on Linux only")
	}

	require.NoError(t, bubblewrap.New("/usr/bin").Check())

	for name, parent := range map[string]string{"in the runtime folder": runtimeFolder(t), "on the disk": varTmp} {
		t.Run(name, func(t *testing.T) {
			path := settledAt(t, filepath.Join(shortDir(t, parent), "s"))

			assert.NotContains(t, asks(t, sandbox.Plan{}, path), "pong", "the command reached a socket outside the plan")
			assert.Contains(t, asks(t, sandbox.Plan{Read: []string{path}}, path), "pong", "the plan lists the socket, so the command reaches it")
		})
	}
}

// TestRun_AProgramAndAFileBehindLinksInTheRuntimeFolderStillWork runs a real program under the real bubblewrap, in the layout of fnm with an npm install: a folder of
// the PATH leads through a link in /run to the disk, and the program there is a relative link. On Linux it never skips.
func TestRun_AProgramAndAFileBehindLinksInTheRuntimeFolderStillWork(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap runs on Linux only")
	}

	run, install, work := shortDir(t, runtimeFolder(t)), shortDir(t, varTmp), shortDir(t, varTmp)
	require.NoError(t, os.Mkdir(filepath.Join(install, "bin"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(install, "lib"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(run, "real"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(run, "real", "text"), []byte("read through two links"), 0o600))
	require.NoError(t, exectest.Write(filepath.Join(install, "lib", "cli"), "#!/bin/sh\ncat \"$1\" && echo written > \"$2\"\n"))

	for link, text := range map[string]string{
		filepath.Join(install, "bin", "claude"): "../lib/cli", filepath.Join(run, "shell"): install,
		filepath.Join(run, "one"): "two", filepath.Join(run, "two"): "real", filepath.Join(run, "work"): work,
	} {
		require.NoError(t, os.Symlink(text, link))
	}

	bin, out := filepath.Join(run, "shell", "bin"), bytes.Buffer{}
	plan := sandbox.Plan{Read: []string{filepath.Join(run, "one")}, Write: []string{filepath.Join(run, "work")}}

	code, err := bubblewrap.New("/usr/bin").Run(t.Context(), plan, 0, sandbox.Command{
		Argv: []string{filepath.Join(bin, "claude"), filepath.Join(run, "one", "text"), filepath.Join(run, "work", "mark")}, Env: []string{"PATH=" + bin + ":/usr/bin:/bin"},
		Stdout: &out, Stderr: &out,
	})
	require.NoError(t, err)
	assert.Zero(t, code, out.String())
	assert.Equal(t, "read through two links", out.String())
	assert.FileExists(t, filepath.Join(work, "mark"), "a write path behind a link stays writable")
}

// TestRun_TheCommandStillReadsTheResolverFileAndUsesItsOwnSocket runs a real bash and curl under the real bubblewrap. On Linux it never skips.
func TestRun_TheCommandStillReadsTheResolverFileAndUsesItsOwnSocket(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap runs on Linux only")
	}

	want, err := os.ReadFile("/etc/resolv.conf")
	require.NoError(t, err)

	var out bytes.Buffer

	code, err := bubblewrap.New("/usr/bin").Run(t.Context(), sandbox.Plan{}, 0, sandbox.Command{Argv: []string{"cat", "/etc/resolv.conf"}, Env: shell(), Stdout: &out, Stderr: &out})
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.Equal(t, string(want), out.String(), "the CLI finds its servers with this file")

	work := shortDir(t, varTmp)
	assert.Contains(t, asks(t, sandbox.Plan{Write: []string{work}}, socketAt(t, filepath.Join(work, "s"))), "pong", "a socket in a write path stays open")
}
