package gate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// The stand-ins for the `env` of a host: one lacks --default-signal, and one has it.
const (
	envWithoutTheOption = "#!/bin/sh\nexit 125\n"
	envWithTheOption    = "#!/bin/sh\nexit 0\n"
)

// timeoutWithoutALimit stands in for `timeout --kill-after=<s> <s>` in a test of the bytes that perl gets. It starts the program at once and keeps each
// argument as it is. The `timeout` of uutils, which Ubuntu 26.04 ships, refuses an argument that is not UTF-8.
const timeoutWithoutALimit = "#!/bin/sh\nshift 2\nexec \"$@\"\n"

// resetProbeWait ends a run whose check does not end. It is far above the limit of the check, so a slow machine does not reach it.
const resetProbeWait = time.Minute

// afterResetProbe runs the shell line after the words of resetProbe, with the scripts of tools first on the PATH, and returns what it printed.
func afterResetProbe(t *testing.T, tools map[string]string, line string, env ...string) (string, error) {
	t.Helper()

	return afterResetProbeAs(t, nil, tools, line, env...)
}

// afterResetProbeAs is afterResetProbe with the words of caller before the shell.
func afterResetProbeAs(t *testing.T, caller []string, tools map[string]string, line string, env ...string) (string, error) {
	t.Helper()

	dirs := []string{t.TempDir()}
	for name, script := range tools {
		require.NoError(t, exectest.Write(filepath.Join(dirs[0], name), script))
	}

	for _, tool := range []string{"timeout", "perl"} {
		found, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("no %s on this machine", tool)
		}

		dirs = append(dirs, filepath.Dir(found))
	}

	ctx, cancel := context.WithTimeout(t.Context(), resetProbeWait)
	defer cancel()

	words := append(append([]string{}, caller...), "/bin/sh", "-c", endGroup+resetProbe+line)
	cmd := exec.CommandContext(ctx, words[0], words[1:]...) //nolint:gosec // the words under test
	cmd.WaitDelay = time.Second
	cmd.Env = append([]string{"PATH=" + strings.Join(append(dirs, "/usr/bin", "/bin"), ":")}, env...)

	out, err := cmd.CombinedOutput()

	return string(out), err
}

// A step whose `timeout` cannot start must not pass: perl ends with status 0 when its exec fails and nothing sets the status.
func TestResetProbe_AProgramThatPerlCannotStartEndsWithStatus127AndNamesIt(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "no-such-program")
	out, err := afterResetProbe(t, map[string]string{"env": envWithoutTheOption}, `echo "starts with $1"; "$@" `+missing)

	var exit *exec.ExitError

	require.ErrorAs(t, err, &exit, out)
	assert.Equal(t, 127, exit.ExitCode())
	assert.Contains(t, out, "starts with perl\n"+missing+": ")
}

// A perl that does not run the reset program and then the command must not start the step: the step would not run, and its status could be 0.
func TestResetProbe_AStepRunsWithoutAPerlThatDoesNotWork(t *testing.T) {
	t.Parallel()

	for name, perl := range map[string]string{
		"ends with 0 and runs nothing":            "#!/bin/sh\nexit 0\n",
		"ends with 0 and prints a text":           "#!/bin/sh\necho perl 5\n",
		"ends with 1":                             "#!/bin/sh\nexit 1\n",
		"hangs":                                   "#!/bin/sh\nexec sleep 300\n",
		"hangs and ignores TERM":                  "#!/bin/sh\ntrap '' TERM\nexec sleep 300\n",
		"prints the word of a check":              "#!/bin/sh\necho reset\n",
		"prints its arguments":                    "#!/bin/sh\necho \"$@\"\n",
		"always ends with 41":                     "#!/bin/sh\nexit 41\n",
		"always ends with 42":                     "#!/bin/sh\nexit 42\n",
		"ends with a number of its last argument": "#!/bin/sh\nfor last; do :; done\nn=$(printf %s \"$last\" | tr -dc 0-9)\nexit \"${n:-0}\"\n",
		"runs the command and then hangs":         "#!/bin/sh\nshift 4\n\"$@\"\nexec sleep 300\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, err := afterResetProbe(t, map[string]string{"env": envWithoutTheOption, "perl": perl}, `echo "words $#"; "$@" echo step-ran; echo "opt=$PERL5OPT"`, "PERL5OPT=-w")

			require.NoError(t, err, out)
			assert.Equal(t, "words 0\nstep-ran\nopt=-w\n", out)
		})
	}
}

// timeoutThatKeepsAnIgnoredTerm models a `timeout` that signals its child only and leaves an ignored TERM ignored. The `timeout` of GNU and of macOS reset it.
const timeoutThatKeepsAnIgnoredTerm = `#!/bin/sh
grace=
case "$1" in
--kill-after=*) grace=${1#--kill-after=}; shift ;;
esac
limit=$1
shift
"$@" &
c=$!
( sleep "$limit"; kill -s TERM "$c"; if [ -n "$grace" ]; then sleep "$grace"; kill -s KILL "$c"; fi ) &
w=$!
wait "$c"
rc=$?
kill -s KILL "$w"
exit "$rc"
`

// A caller that ignores TERM can hand that on to the check, and then only the KILL ends it.
func TestResetProbe_ACheckThatIgnoresTermEnds(t *testing.T) {
	t.Parallel()

	left := filepath.Join(t.TempDir(), "left")
	caller := []string{"/bin/sh", "-c", `trap '' TERM; exec "$@"`, "sh"}
	tools := map[string]string{
		"env":     envWithoutTheOption,
		"perl":    "#!/bin/sh\necho $$ > \"$LEFT\"\nexec sleep 300\n",
		"timeout": timeoutThatKeepsAnIgnoredTerm,
	}

	out, err := afterResetProbeAs(t, caller, tools, `"$@" echo step-ran`, "LEFT="+left)
	// This timeout leads no group, so the test ends the sleeper itself.
	t.Cleanup(func() { killPids(pidsIn(t, left)) })

	require.NoError(t, err, out)
	assert.Equal(t, "step-ran\n", out)
}

// ownSession starts a sleeper in a session of its own with the perl of the machine, and gives its pid as the variable c.
// The sleeper holds the output of the check through descriptor 3.
const ownSession = `exec 3>&1; c=$("$REAL_PERL" -MPOSIX -e 'my $pid = fork; if ($pid) { print $pid; exit 0 } POSIX::setsid(); open STDOUT, ">&3"; exec "sleep", "300"')` + "\n"

// A process that perl leaves behind holds the output that it got. The check ends all the same, and it ends each process of its own group.
func TestResetProbe_AProcessThatPerlLeavesBehindDoesNotHoldTheCheck(t *testing.T) {
	t.Parallel()

	realPerl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("no perl on this machine")
	}

	const (
		record  = `echo "$c" >> "$LEFT"` + "\n"
		sleeper = "#!/bin/sh\nsleep 300 & c=$!\n" + record
		works   = `exec "$REAL_PERL" "$@"` + "\n"
	)

	for name, c := range map[string]struct {
		perl, want string
		lives      bool
	}{
		"a perl that does not work":                     {sleeper, "words 0\nstep-ran\n", false},
		"a perl that works":                             {sleeper + works, "words 5\nstep-ran\n", false},
		"a perl that does not work, in its own session": {"#!/bin/sh\n" + ownSession + record, "words 0\nstep-ran\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			left := filepath.Join(t.TempDir(), "left")
			tools := map[string]string{"env": envWithoutTheOption, "perl": c.perl}

			// The step starts a perl that works once more, so the line keeps the pids of the check apart and gives the step a file for its output.
			out, err := afterResetProbe(t, tools, `cp "$LEFT" "$LEFT.check"; echo "words $#"; "$@" echo step-ran > "$LEFT.step" 2>&1; cat "$LEFT.step"`, "REAL_PERL="+realPerl, "LEFT="+left)
			all := pidsIn(t, left)
			t.Cleanup(func() { killPids(all) })

			require.NoError(t, err, out)
			assert.Equal(t, c.want, out)

			for _, pid := range pidsIn(t, left+".check") {
				if c.lives {
					require.NoError(t, syscall.Kill(pid, 0), "the check does not reach another session")

					continue
				}

				assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }, 10*time.Second, 20*time.Millisecond, "the check ends process %d", pid)
			}
		})
	}
}

// pidsIn reads the pids of a file, one on each line. The file holds at least one.
func pidsIn(t *testing.T, path string) []int {
	t.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // a file of the test
	require.NoError(t, err)

	var pids []int

	for _, word := range strings.Fields(string(text)) {
		pid, convErr := strconv.Atoi(word)
		require.NoError(t, convErr)

		pids = append(pids, pid)
	}

	require.NotEmpty(t, pids)

	return pids
}

// killPids ends the processes that a test left. One that is gone gives an error, and that is the wanted end.
func killPids(pids []int) {
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // see above
	}
}

// The two variables can make perl load a module that does not exist, or start its debugger. Perl starts without them, and the step gets them as they were.
func TestResetProbe_PerlStartsWithoutTheVariablesThatTheStepKeeps(t *testing.T) {
	t.Parallel()

	const show = `echo "starts with $1"; "$@" sh -c 'printf "[%s][%s]" "${PERL5OPT-unset}" "${PERL5LIB-unset}"'`

	for name, c := range map[string]struct {
		env  []string
		want string
	}{
		"not set":                         {nil, "[unset][unset]"},
		"empty":                           {[]string{"PERL5OPT=", "PERL5LIB="}, "[][]"},
		"one is set":                      {[]string{"PERL5LIB=/a:/b"}, "[unset][/a:/b]"},
		"a module that does not exist":    {[]string{"PERL5OPT=-MNoSuchModuleOfThisTest"}, "[-MNoSuchModuleOfThisTest][unset]"},
		"the debugger":                    {[]string{"PERL5OPT=-d"}, "[-d][unset]"},
		"quotes, spaces and a line break": {[]string{"PERL5LIB=/a b'\"$c\n/d "}, "[unset][/a b'\"$c\n/d ]"},
		"text that is not ASCII":          {[]string{"PERL5OPT=-Mé", "PERL5LIB=/é:/日本"}, "[-Mé][/é:/日本]"},
		"text that perl decodes":          {[]string{"PERL_UNICODE=A", "PERL5OPT=-Mé", "PERL5LIB=/é:/日本"}, "[-Mé][/é:/日本]"},
		"bytes that perl cannot decode":   {[]string{"PERL_UNICODE=A", "PERL5LIB=/\xe9\xff"}, "[unset][/\xe9\xff]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			out, err := afterResetProbe(t, map[string]string{"env": envWithoutTheOption, "timeout": timeoutWithoutALimit}, show, c.env...)

			require.NoError(t, err, out)
			assert.Equal(t, "starts with perl\n"+c.want, out)
		})
	}
}

func TestResetProbe_AnEnvWithTheOptionStartsTheStepAndPerlDoesNot(t *testing.T) {
	t.Parallel()

	out, err := afterResetProbe(t, map[string]string{"env": envWithTheOption, "perl": "#!/bin/sh\necho perl-ran >&2\n"}, `echo "$#: $*, opt=$PERL5OPT"`, "PERL5OPT=-w")

	require.NoError(t, err, out)
	assert.Equal(t, "2: env --default-signal=INT,QUIT, opt=-w\n", out)
}
