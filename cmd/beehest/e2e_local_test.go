package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
	"github.com/tobocop2/beehest/internal/store/local"
)

// The scripts of the local example run beehestreal. It is the command that main builds, the real composition root, and it differs in two ways:
// the version is e2e, and the pool pick reads a usage of zero for every runner, because a fake claude has no login to ask.
// The agent is the fake claude program of the script, which the real agent runner starts from PATH.

const (
	e2eWorkMarker = "@WORK@"
	e2eModeBits   = 32
)

// e2eTools are the programs that the scripts of the examples find on PATH. Nothing else is there: no bd and no gh.
// The local example needs sh, git, sed, mkdir and make. The check and report scripts of the research example also use grep, sort, cat, dirname, curl and date. The record of the base reds of the remediation example uses tee.
func e2eTools() []string {
	return []string{"sh", "git", "sed", "mkdir", "make", "grep", "sort", "cat", "dirname", "curl", "date", "awk", "tr", "head", "wc", "mv", "cut", "sleep", "uniq", "comm", "cmp", "mktemp", "tail", "rmdir", "basename", "cp", "tee"}
}

// e2eOptionalTools are the programs that only some scripts need. A machine without one still runs the other scripts, and a script that needs one
// starts with the condition [!exec:name] skip. The desk example needs jq for its gateway and eval scripts, and a SHA-256 tool for its mask:
// sha256sum on Linux and shasum on macOS. The approvals example also needs ssh-keygen for the signatures, sqlite3 for the ledger and flock for its lock.
// The maintenance tick takes its lock through perl, which macOS and Linux both have.
// On macOS the engine finds the developer folder through xcode-select, and make of Apple does not start in the sandbox of a gate without that folder.
func e2eOptionalTools() []string {
	return []string{"jq", "sha256sum", "shasum", "ssh-keygen", "sqlite3", "flock", "perl", "xcode-select"}
}

// e2eReal is the beehestreal command of the scripts.
func e2eReal() {
	// The umask is open, so a file is private only when the code asks for it. main sets privateUmask, and this proves the explicit mode under it.
	syscall.Umask(0)

	hangupStops := !signal.Ignored(syscall.SIGHUP)
	ctx, stop, interruptIgnored := stopContext()
	env := config.ProcessEnv()
	idle := func(context.Context, model.Runner) model.Reading { return model.Known(model.Usage{}) }
	factory := flowFactoryFrom(func(ctx context.Context, cfg config.Config, opts flow.Options) (*flow.Engine, error) {
		return newEngineQuickPoll(ctx, cfg, opts, idle)
	})
	factory.SendLimit = e2eSendLimit()
	factory.Logins = e2eUsageReads(idle)

	e2eRecordRun(os.Args[1:])

	info := buildInfo(env, e2eVersion, factory)
	info.InterruptIgnored, info.HangupStops = interruptIgnored, hangupStops
	code := cli.Execute(ctx, os.Args[1:], info, env, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// e2eUsageReads is the usage read of the commands with read in place of each agent, as the engine of the scripts has it: a fake claude answers no usage request.
func e2eUsageReads(read pool.Reader) func(flow.Options) map[model.Agent]func(context.Context, model.Runner) model.Reading {
	return func(opts flow.Options) map[model.Agent]func(context.Context, model.Runner) model.Reading {
		logins := clientLogins(opts)
		for agent := range logins {
			logins[agent] = read
		}

		return logins
	}
}

// newEngineQuickPoll is newEngineReading with a short gap between two reads of the comments of a wait, so a script that answers by comment needs no minute of waiting.
// The real binary has no such setting, because the gap is a schedule of the design and not a key of the configuration.
func newEngineQuickPoll(ctx context.Context, cfg config.Config, opts flow.Options, read pool.Reader) (*flow.Engine, error) {
	table, err := engineAdapters(opts).started(ctx, cfg, opts)
	if err != nil {
		return nil, err
	}

	deps := depsOn(cfg, opts, loginsReading(cfg, read), table)
	deps.Clock.CommentsFirst, deps.Clock.CommentsCap = e2eCommentsGap, e2eCommentsGap

	return table.bindRunLog(flow.NewEngine(ctx, withModules(opts), deps))
}

// cmdExample is "example <path> [<to>]": it copies examples/<path> of the repository to <to> (default <path>) in the work folder.
// The script then runs the file that users copy, not a second version of it.
func cmdExample(ts *testscript.TestScript, _ bool, args []string) {
	copyIntoWork(ts, "example", filepath.Join("..", ".."), "examples", args)
}

// cmdFixture is "fixture <path> [<to>]": it copies testdata/fixtures/<path> to <to> (default <path>) in the work folder.
// The fixture is a file of this package that stays valid for the engine; it does not follow a file of the examples folder.
func cmdFixture(ts *testscript.TestScript, _ bool, args []string) {
	copyIntoWork(ts, "fixture", "testdata", "fixtures", args)
}

// copyIntoWork copies the file args[0] of the folder parent/folder to args[1] (default args[0]) in the work folder, for the command name.
func copyIntoWork(ts *testscript.TestScript, name, parent, folder string, args []string) {
	if len(args) < 1 || len(args) > 2 {
		ts.Fatalf("usage: %s <path> [<to>]", name)
	}

	to := args[len(args)-1]

	source := openRoot(ts, parent, folder)
	defer source.Close()

	work := openRoot(ts, ts.Getenv("WORK"), "")
	defer work.Close()

	text, err := source.ReadFile(args[0])
	if err != nil {
		ts.Fatalf("%s: %v", name, err)
	}

	if err := work.MkdirAll(filepath.Dir(to), e2eFolderMode); err != nil {
		ts.Fatalf("%s: %v", name, err)
	}

	if err := work.WriteFile(to, text, e2eFileMode); err != nil {
		ts.Fatalf("%s: %v", name, err)
	}
}

// cmdScript is "script <path> [<to>]": it copies scripts/<path> of the repository to <to> (default <path>) in the work folder.
func cmdScript(ts *testscript.TestScript, _ bool, args []string) {
	copyIntoWork(ts, "script", filepath.Join("..", ".."), "scripts", args)
}

// cmdReplace is "replace <file> <old> <new>": it replaces the one text old in the file, and fails when the file does not hold it.
func cmdReplace(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 3 {
		ts.Fatalf("usage: replace <file> <old> <new>")
	}

	work := openRoot(ts, ts.Getenv("WORK"), "")
	defer work.Close()

	text, err := work.ReadFile(args[0])
	if err != nil {
		ts.Fatalf("replace: %v", err)
	}

	if !strings.Contains(string(text), args[1]) {
		ts.Fatalf("replace: %s does not hold %q", args[0], args[1])
	}

	if err := work.WriteFile(args[0], []byte(strings.Replace(string(text), args[1], args[2], 1)), e2eFileMode); err != nil {
		ts.Fatalf("replace: %v", err)
	}
}

// openRoot opens the folder below parent. The script reads and writes only inside it.
func openRoot(ts *testscript.TestScript, parent, folder string) *os.Root {
	root, err := os.OpenRoot(filepath.Join(parent, folder))
	if err != nil {
		ts.Fatalf("open the folder %s: %v", folder, err)
	}

	return root
}

// writeFake writes a fake program of the script into its work folder, with the work folder in place of the marker.
// A fake named claude also models the sandbox of the real CLI (see withSandboxModel).
func writeFake(ts *testscript.TestScript, name string, text []byte) error {
	body := string(text)

	if filepath.Base(name) == "claude" {
		body = withSandboxModel(body)
	}

	return exectest.Write(filepath.Join(ts.Getenv("WORK"), name), strings.ReplaceAll(body, e2eWorkMarker, ts.Getenv("WORK")))
}

// fakeBwrap is a fake bwrap. On Linux beehest starts the CLI of a sandboxed Claude step under bubblewrap. The fake logs one line to bwrap.log for each call,
// "writable=<folders bound writable> cmd=<program>", and runs the program with its arguments, outside any sandbox.
const fakeBwrap = `#!/bin/sh
writable=
while [ $# -gt 0 ]; do
  case $1 in
    --ro-bind|--ro-bind-try|--symlink) shift 3 ;;
    --bind-fd) writable="$writable $3"; shift 3 ;;
    --dev|--proc|--tmpfs) shift 2 ;;
    --unshare-net) shift ;;
    *) break ;;
  esac
done
echo "writable=$writable cmd=$1" >> "@WORK@/bwrap.log"
exec "$@"
`

// writeFakeBwrap writes fakeBwrap into the folder fake, the first folder on the PATH of an isolated script, which also holds its fake CLIs.
func writeFakeBwrap(ts *testscript.TestScript, fake string) {
	if err := os.MkdirAll(fake, e2eFolderMode); err != nil {
		ts.Fatalf("isolate: %v", err)
	}

	if err := exectest.Write(filepath.Join(fake, "bwrap"), strings.ReplaceAll(fakeBwrap, e2eWorkMarker, ts.Getenv("WORK"))); err != nil {
		ts.Fatalf("isolate: %v", err)
	}
}

// writeBwrapTo writes fakeBwrap into folder, which holds the fake claude of a test, and logs its calls to bwrap.log in folder.
// On Linux the usage read of Claude starts the CLI under bubblewrap, and the PATH of such a test holds no real one.
func writeBwrapTo(t *testing.T, folder string) {
	t.Helper()

	require.NoError(t, exectest.Write(filepath.Join(folder, "bwrap"), strings.ReplaceAll(fakeBwrap, e2eWorkMarker, folder)))
}

// fakeClaudeSandbox is the start of a fake claude. It answers --version as a CLI that is new enough for the sandbox. It logs one line to sandbox.log for each call:
// "sandboxed domains=<allowedDomains>" when the arguments hold the flags and the sandbox block that Sandbox of the Claude adapter builds, every key and value
// in place and only the path and domain lists free, and "open" when the settings hold no sandbox. Any other sandbox fails the call.
const fakeClaudeSandbox = `sandbox_model() {
  sources=unset mcp= tools= settings=
  while [ $# -gt 0 ]; do
    case $1 in
      --setting-sources) sources=x$2 ;;
      --strict-mcp-config) mcp=yes ;;
      --disallowedTools) tools="$2 $3 $4 $5 $6" ;;
      --settings) settings=$2 ;;
    esac
    shift
  done
  case $settings in *'"sandbox":'*) ;; *) echo open >> @WORK@/sandbox.log; return ;; esac
  block='"sandbox":\{"enabled":true,"failIfUnavailable":true,"allowUnsandboxedCommands":false,"filesystem":\{"denyRead":\["~/"[^]]*\],"allowRead":\[[^]]*\],"denyWrite":\[[^]]*\]\},"network":\{"allowedDomains":\[[^]]*\],"strictAllowlist":true\}\},"permissions":\{"blockReadsOutsideWorkingDirectories":true,.*"deny":\["WebFetch","WebSearch"'
  if [ "$sources" = x ] && [ "$mcp" = yes ] && [ "$tools" = "WebFetch WebSearch Agent Task Workflow" ] && printf '%s' "$settings" | grep -Eq "$block"; then
    echo "sandboxed domains=$(printf '%s' "$settings" | sed -n 's/.*"allowedDomains":\[\([^]]*\)\].*/\1/p')" >> @WORK@/sandbox.log
    return
  fi
  echo "the fake claude: the sandbox settings differ from the ones of the Claude adapter: $settings" >&2
  exit 1
}
if [ "$1" = --version ]; then echo "2.1.290 (Claude Code)"; exit 0; fi
sandbox_model "$@"
`

// withSandboxModel returns the text of a fake program with fakeClaudeSandbox after its first line.
func withSandboxModel(text string) string {
	first, rest, _ := strings.Cut(text, "\n")

	return first + "\n" + fakeClaudeSandbox + rest
}

// cmdClaudeModel is "claudemodel <file>": it gives a fake claude that the script wrote itself the sandbox model and the sandbox home, as writeFake does.
func cmdClaudeModel(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: claudemodel <file>")
	}

	work := openRoot(ts, ts.Getenv("WORK"), "")
	defer work.Close()

	text, err := work.ReadFile(args[0])
	if err != nil {
		ts.Fatalf("claudemodel: %v", err)
	}

	if err := work.WriteFile(args[0], []byte(withSandboxModel(string(text))), e2eFileMode); err != nil {
		ts.Fatalf("claudemodel: %v", err)
	}

	sandboxHome(ts)
}

// sandboxHome gives the script what a sandboxed step needs of a user machine: a home folder with a global git identity, as the sandbox refuses to start without
// one, and a login folder for the runners that is not the work folder, because the login folder is a credential path and the state folder lies in the work folder.
func sandboxHome(ts *testscript.TestScript) {
	work := ts.Getenv("WORK")
	home, login := filepath.Join(work, "home"), filepath.Join(work, "login")

	for _, folder := range []string{home, login} {
		if err := os.MkdirAll(folder, e2eFolderMode); err != nil {
			ts.Fatalf("sandbox home: %v", err)
		}
	}

	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\n\tname = e2e\n\temail = e2e@example.com\n"), e2eFileMode); err != nil {
		ts.Fatalf("sandbox home: %v", err)
	}

	ts.Setenv("HOME", home)

	root := openRoot(ts, work, "")
	defer root.Close()

	runners := filepath.Join("config", "runners.star")

	text, err := root.ReadFile(runners)
	if err != nil {
		return // a script that writes its runners later names the login folder itself
	}

	moved := strings.ReplaceAll(string(text), `config_dir = "`+work+`"`, `config_dir = "`+login+`"`)
	if err := root.WriteFile(runners, []byte(moved), e2eFileMode); err != nil {
		ts.Fatalf("sandbox home: %v", err)
	}
}

// cmdSubst is "subst <file>...": it replaces @WORK@ in each file with the work folder of the script.
func cmdSubst(ts *testscript.TestScript, _ bool, args []string) {
	work := openRoot(ts, ts.Getenv("WORK"), "")
	defer work.Close()

	for _, name := range args {
		text, err := work.ReadFile(name)
		if err != nil {
			ts.Fatalf("subst: %v", err)
		}

		if err := work.WriteFile(name, []byte(strings.ReplaceAll(string(text), e2eWorkMarker, ts.Getenv("WORK"))), e2eFileMode); err != nil {
			ts.Fatalf("subst: %v", err)
		}
	}
}

// isolateFunc is the "isolate" command over the folder of the wrappers that writeTools made.
// The wrappers are written once, before any script runs. A script that wrote them itself held a write descriptor open while a parallel script
// forked, and Linux refuses to run a file that a forked child still holds open for writing (text file busy).
func isolateFunc(tools string) func(*testscript.TestScript, bool, []string) {
	return func(ts *testscript.TestScript, _ bool, _ []string) { cmdIsolate(ts, tools) }
}

// writeTools writes one wrapper for each of e2eTools into a new folder of t and returns the folder.
func writeTools(t *testing.T) string {
	t.Helper()

	tools := t.TempDir()

	for _, name := range append(e2eTools(), e2eOptionalTools()...) {
		found, err := exec.LookPath(name)
		if err != nil && slices.Contains(e2eOptionalTools(), name) {
			continue
		}

		require.NoError(t, err)

		require.NoError(t, exectest.Write(filepath.Join(tools, name), wrapperText(found)))
	}

	return tools
}

// wrapperText is the script of a wrapper: it runs the program at found, by its full path, with the arguments of the caller.
func wrapperText(found string) string {
	return "#!/bin/sh\nexec \"" + found + "\" \"$@\"\n"
}

// cmdIsolate sets PATH to the fake claude of the script (the folder fake), the beehest commands and the wrappers in tools, and TOOLS to the folder of the wrappers.
// A script that turns the sandbox on lists $TOOLS in the sandbox_read of its project file, so that the sandbox can start the wrappers.
// COMMANDS is the folder of the beehest commands, for a script whose fake CLI starts one of them in the sandbox.
// A wrapper runs the program of the machine by its full path, so the script sees git and sh and no other tool of the machine.
// The folder fake also gets fakeBwrap: on Linux a sandboxed Claude step starts its CLI under bwrap, and the isolated PATH has no real one.
func cmdIsolate(ts *testscript.TestScript, tools string) {
	work := ts.Getenv("WORK")

	var commands string

	for _, folder := range filepath.SplitList(ts.Getenv("PATH")) {
		if _, err := os.Stat(filepath.Join(folder, "beehestreal")); err == nil {
			commands = folder

			break
		}
	}

	if commands == "" {
		ts.Fatalf("isolate: beehestreal is not on PATH")
	}

	fake := filepath.Join(work, "fake")
	writeFakeBwrap(ts, fake)
	ts.Setenv("PATH", strings.Join([]string{fake, commands, tools}, string(os.PathListSeparator)))
	ts.Setenv("TOOLS", tools)
	ts.Setenv("COMMANDS", commands)
}

// cmdExitCode is "exitcode <code> <command> [args...]": it runs the command and fails unless it exits with the code.
// The output stays for the stdout and stderr commands that follow.
func cmdExitCode(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) < 2 {
		ts.Fatalf("usage: exitcode <code> <command> [args...]")
	}

	want, err := strconv.Atoi(args[0])
	if err != nil {
		ts.Fatalf("exitcode: %v", err)
	}

	err = ts.Exec(args[1], args[2:]...)

	var exit *exec.ExitError

	switch {
	case err == nil && want != 0:
		ts.Fatalf("exitcode: %s exited 0, want %d", args[1], want)
	case err != nil && !errors.As(err, &exit):
		ts.Fatalf("exitcode: %v", err)
	case exit != nil && exit.ExitCode() != want:
		ts.Fatalf("exitcode: %s exited %d, want %d", args[1], exit.ExitCode(), want)
	}
}

// cmdNoClaims is "noclaims <project>": it fails when local.db in the state folder holds a claim row with a holder for the project.
func cmdNoClaims(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: noclaims <project>")
	}

	ctx := context.Background()

	store, err := local.Open(ctx, config.Database{}, ts.Getenv("BEEHEST_STATE_DIR"), args[0], time.Now)
	if err != nil {
		ts.Fatalf("noclaims: %v", err)
	}

	rows, err := store.HeldRows(ctx)
	if err != nil {
		ts.Fatalf("noclaims: %v", err)
	}

	if err := store.Close(); err != nil {
		ts.Fatalf("noclaims: %v", err)
	}

	if len(rows) != 0 {
		ts.Fatalf("noclaims: project %s holds %d claim rows: %v", args[0], len(rows), rows)
	}
}

// cmdMode is "mode <path> <octal>": it fails unless the file has the permission bits.
func cmdMode(ts *testscript.TestScript, _ bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: mode <path> <octal>")
	}

	want, err := strconv.ParseUint(args[1], 8, e2eModeBits)
	if err != nil {
		ts.Fatalf("mode: %v", err)
	}

	info, err := os.Stat(ts.MkAbs(args[0]))
	if err != nil {
		ts.Fatalf("mode: %v", err)
	}

	if got := info.Mode().Perm(); got != os.FileMode(want) {
		ts.Fatalf("mode: %s is %s, want %s", args[0], fmt.Sprintf("%04o", uint32(got)), args[1])
	}
}
