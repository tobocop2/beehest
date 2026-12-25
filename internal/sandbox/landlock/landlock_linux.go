// Package landlock is the sandbox enforcer for Linux. Landlock restricts the process that asks for it, and the restriction passes to its children, so beehest
// starts a copy of itself as a small helper. The helper applies the rules of the plan to itself and then replaces itself with the command.
//
// The kernel must report Landlock ABI 4 or later (Linux 6.7). Below ABI 4 the kernel cannot limit TCP connect, and a plan could not keep the network closed,
// so the enforcer says it cannot run and the gate is refused as before. The enforcer limits TCP connect to the port of the proxy and the loopback ports of the plan, and TCP bind to the port that the plan lets the command listen on.
// It does not limit UDP, so a command can still send datagrams, for example to a DNS server. TCP is limited by port only, not by address. So a command whose
// plan has a loopback port runs in a new network namespace that holds only the loopback device, and a helper there carries the ports of the plan to 127.0.0.1 of the host.
//
// Landlock's TCP rules see only a plain TCP socket, so at every ABI the helper first installs a seccomp filter that refuses the other stream and packet
// sockets of the internet families (MPTCP, SCTP, SMC, DCCP), AF_SMC and AF_RDS, io_uring_setup, and every call of another interface than the native one.
// Unix sockets are closed in one of two ways. From ABI 9 the kernel governs connect to a pathname socket and, with the abstract socket scope, to an
// abstract socket: the helper handles both, grants no socket, and a socket that the command makes itself stays usable. Below ABI 9 the kernel does not,
// so the filter also refuses socket(2) for AF_UNIX, and the command makes no unix socket at all. A machine where the filter cannot load makes Check
// fail, so the gate is refused and never runs unconfined.
//
// A Landlock rule only adds access to a folder, so no rule can close a file inside a folder that the plan grants. A plan with DenyRead patterns instead
// makes Start look for matching files before the helper starts, and Start refuses when one exists. A file that the command makes later stays open.
//
// The helper opens each write path with no symbolic link followed, and the rule names the open file. A write path that is a link stops the command.
//
// Check runs a command that does nothing under the whole confinement in a throw-away child: the child loads the filter and applies the
// Landlock configuration of the kernel, exactly as the helper does for a gate. A kernel or a container that refuses either makes Check fail, so the
// gate is refused. At run time the helper gives these exit codes before the command runs: 127 for a program that is not found, and 125 for a plan that it cannot
// read, a plan with no command, a confinement that fails, and an exec that fails (for example EAGAIN or ENOMEM under a process or memory limit). After the exec
// the exit code is the one of the command, or 128 plus the signal number when a signal ended it.
//
// ABI 9 is not verified on a real kernel. The build host runs Linux 7.0.0-1014-gcp, and its kernel reports ABI 8 (the raw answer of the
// landlock_create_ruleset call, logged by the contract test), so the contract suite passes there on the path below ABI 9: the seccomp filter and the
// ABI 8 rules. The ABI 9 configuration is the one that go-landlock ships, and Check proves on each machine that the kernel accepts it.
package landlock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	ll "github.com/landlock-lsm/go-landlock/landlock"
	llsys "github.com/landlock-lsm/go-landlock/landlock/syscall"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// Name is the name of this enforcer in sandbox_enforcer.
const Name = "landlock"

// helperArg is the one argument that makes beehest act as the helper.
const helperArg = "--beehest-landlock-helper"

// specFD is the descriptor on which the helper reads its spec: the first extra file of the helper process.
const specFD = 3

// minABI is the first Landlock ABI that limits TCP connect.
const minABI = 4

// unixABI is the first Landlock ABI that limits connect to a pathname unix socket. Below it the seccomp filter also refuses unix sockets.
const unixABI = 9

// helperFailed is the exit code of the helper when it cannot apply the plan. The command then ran no code.
const helperFailed = 125

// signalBase is added to the signal number for the exit code of a command that a signal ended.
const signalBase = 128

// notFound is the exit code of a shell for a program that is not found.
const notFound = 127

// Enforcer runs a command under Landlock. The functions are the kernel report, the path of this program, the writer of the plan text, the maker of
// the pipe that carries it, the search for the program that makes a network namespace, the maker of the socket pair of its bridge and the bind of the
// host port of the command, which a test replaces.
type Enforcer struct {
	abi        func() (int, error)
	executable func() (string, error)
	marshal    func(any) ([]byte, error)
	pipe       func() (*os.File, *os.File, error)
	lookPath   func(name string) (string, error)
	socketpair func(domain, kind, protocol int) ([2]int, error)
	bind       func(port int) (*net.TCPListener, error)
}

// New returns the Landlock enforcer.
func New() Enforcer {
	return Enforcer{abi: ABI, executable: os.Executable, marshal: json.Marshal, pipe: os.Pipe, lookPath: exec.LookPath, socketpair: syscall.Socketpair, bind: bindLoopback}
}

// Name returns Name.
func (Enforcer) Name() string { return Name }

// ABI returns the Landlock ABI version that the kernel reports.
func ABI() (int, error) { return llsys.LandlockGetABIVersion() }

// probeLimit is the time that the probe child may run.
const probeLimit = 30 * time.Second

// Check says whether the kernel runs Landlock at ABI 4 or later, and whether a child can apply the confinement of this kernel: the seccomp filter and
// the Landlock rules.
func (e Enforcer) Check() error {
	abi, err := e.abi()
	if err != nil {
		return fmt.Errorf("%w: this kernel does not run Landlock (%w). Landlock needs Linux 6.7 or later", sandbox.ErrUnavailable, err)
	}

	if abi < minABI {
		return fmt.Errorf("%w: this kernel reports Landlock ABI %d, and beehest needs ABI %d (Linux 6.7) to limit TCP connect", sandbox.ErrUnavailable, abi, minABI)
	}

	if err := e.probe(); err != nil {
		return fmt.Errorf("%w: this kernel reports Landlock ABI %d, and %w", sandbox.ErrUnavailable, abi, err)
	}

	return nil
}

// probe starts the helper on a plan that runs a command that does nothing, and reports why the helper could not confine it.
func (e Enforcer) probe() error {
	ctx, cancel := context.WithTimeout(context.Background(), probeLimit)
	defer cancel()

	var out bytes.Buffer

	child, raw, err := e.helperCommand(ctx, spec{Plan: sandbox.Plan{Read: sandbox.SystemRead()}, Argv: []string{"true"}, Env: []string{"PATH=/usr/bin:/bin"}}, sandbox.Command{Stdout: &out, Stderr: &out})
	if err != nil {
		return err
	}

	if err := e.runHelper(child, raw); err != nil {
		return fmt.Errorf("a child cannot apply the confinement here (%w): %s", err, strings.TrimSpace(out.String()))
	}

	return nil
}

// spec is what the parent writes to the helper on descriptor specFD.
type spec struct {
	Plan sandbox.Plan `json:"plan"`
	Port int          `json:"port"`
	Argv []string     `json:"argv"`
	Env  []string     `json:"env"`
}

// Run starts the helper in its own process group and waits for it. The helper becomes the command, so the exit code is the one of the command.
func (e Enforcer) Run(ctx context.Context, plan sandbox.Plan, proxyPort int, cmd sandbox.Command) (int, error) {
	child, err := e.Start(ctx, plan, proxyPort, cmd)
	if err != nil {
		return 0, err
	}

	proc.NoteStarted(ctx, child, cmd.Scope)

	err = child.Wait()
	if err == nil {
		return 0, nil
	}

	var exited *exec.ExitError
	if !errors.As(err, &exited) {
		return 0, fmt.Errorf("wait for the sandbox helper: %w", err)
	}

	return codeOf(exited), nil
}

// refusedPart names the part of the plan that an error of its check refuses: a loopback port, or else a deny pattern.
func refusedPart(err error) string {
	if errors.Is(err, sandbox.ErrLoopbackPort) {
		return "port"
	}

	return "pattern"
}

// Start starts the helper in its own process group and returns it without waiting. The helper becomes the command, so Wait gives the exit code of the command.
// It refuses to start when a pattern of DenyRead is not one that the plan accepts, or when a file that matches one exists, because a Landlock rule cannot close it.
// A regular file whose whole name is in DenyReadExcept does not count. It also refuses to start when a loopback port of the plan is outside 1 to 65535.
func (e Enforcer) Start(ctx context.Context, plan sandbox.Plan, proxyPort int, cmd sandbox.Command) (*exec.Cmd, error) {
	if err := plan.Check(); err != nil {
		return nil, note("The step did not start. " + err.Error() + ". Correct the " + refusedPart(err) + ", then run the step again.")
	}

	if err := refuseDenied(plan.DenyRead, plan.DenyReadExcept); err != nil {
		return nil, err
	}

	s := spec{Plan: plan, Port: proxyPort, Argv: cmd.Argv, Env: cmd.Env}
	if namespaced(plan) {
		return e.startNamespaced(ctx, s, cmd)
	}

	return e.startDirect(ctx, s, cmd)
}

// startDirect starts the helper with the spec and no network namespace. A plan with a closed path inside a write folder starts it under bubblewrap, which mounts
// that path read only, because a Landlock rule cannot take a path away from a folder that it opens. Each folder between the two is a mount of its own, which the
// command cannot move.
func (e Enforcer) startDirect(ctx context.Context, s spec, cmd sandbox.Command) (*exec.Cmd, error) {
	child, raw, err := e.helperCommand(ctx, s, cmd)
	if err != nil {
		return nil, err
	}

	defer func() { closeAll(child.ExtraFiles) }()

	if len(s.Plan.ClosedWrites()) > 0 {
		if err := e.mountClosed(ctx, child, s.Plan); err != nil {
			return nil, err
		}
	}

	if err := e.startInScope(ctx, child, raw, cmd.Scope); err != nil {
		return nil, err
	}

	return child, nil
}

// mountClosed makes child start under bubblewrap with the mounts of the plan.
func (e Enforcer) mountClosed(ctx context.Context, child *exec.Cmd, plan sandbox.Plan) error {
	program, err := e.lookPath(namespaceProgram)
	if err != nil {
		return note("The step did not start. Its sandbox plan closes a path inside a folder that the step may write, and Landlock needs bubblewrap for that (" + err.Error() + "). Install bubblewrap, then run the step again.")
	}

	args, err := mounts(ctx, child, program, plan, specFD+1)
	child.Args, child.Path = slices.Concat(args, []string{"--"}, child.Args), program

	return err
}

// startInScope starts child as startHelper does, inside the scope when scope names one.
func (e Enforcer) startInScope(ctx context.Context, child *exec.Cmd, raw []byte, scope string) error {
	if err := proc.Scope(ctx, child, scope); err != nil {
		return err
	}

	if err := e.startHelper(child, raw); err != nil {
		return fmt.Errorf("start the sandbox helper: %w", err)
	}

	return nil
}

// helperCommand makes the process that runs this program as the helper, in its own process group, and the spec text that it reads. The helper gets the
// environment of the command in its spec and starts with none of its own, so no variable of beehest reaches the command.
func (e Enforcer) helperCommand(ctx context.Context, s spec, cmd sandbox.Command) (*exec.Cmd, []byte, error) {
	self, err := e.executable()
	if err != nil {
		return nil, nil, fmt.Errorf("find the beehest program to start the sandbox helper: %w", err)
	}

	raw, err := e.marshal(s)
	if err != nil {
		return nil, nil, fmt.Errorf("write the sandbox plan: %w", err)
	}

	child := proc.GroupCommand(ctx, self, []string{helperArg}, cmd.Dir)
	child.Env = []string{}
	child.Stdin, child.Stdout, child.Stderr = cmd.Stdin, sandbox.OrDiscard(cmd.Stdout), sandbox.OrDiscard(cmd.Stderr)

	return child, raw, nil
}

// runHelper starts child as startHelper does and waits for it.
func (e Enforcer) runHelper(child *exec.Cmd, raw []byte) error {
	if err := e.startHelper(child, raw); err != nil {
		return err
	}

	return child.Wait()
}

// startHelper starts child with the read end of a pipe as its descriptor specFD, and writes raw to the pipe while the helper reads it.
func (e Enforcer) startHelper(child *exec.Cmd, raw []byte) error {
	read, write, err := e.pipe()
	if err != nil {
		return fmt.Errorf("open the pipe for the sandbox plan: %w", err)
	}

	child.ExtraFiles = append([]*os.File{read}, child.ExtraFiles...)

	go writeSpec(write, raw)

	err = child.Start()
	_ = read.Close() // the helper holds its own copy; with this one closed, a write to a helper that exited fails at once

	return err
}

// writeSpec writes raw to the pipe and closes it, so the helper reads to the end of the spec.
func writeSpec(pipe *os.File, raw []byte) {
	_, _ = pipe.Write(raw) //nolint:errcheck // a helper that gets part of the spec cannot read it and exits 125
	_ = pipe.Close()       // the close only ends the pipe; the helper reports a spec that did not arrive whole
}

// codeOf returns the exit code, or 128 plus the signal number for a command that a signal ended.
func codeOf(exited *exec.ExitError) int {
	if status, ok := exited.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return signalBase + int(status.Signal())
	}

	return exited.ExitCode()
}

// RunHelper is called first in main of beehest, and in TestMain of a package that runs the contract suite. When the program was started as the helper,
// it applies the plan and replaces itself with the command: on success it never returns. When it cannot start the command, it writes the reason to stderr
// and returns the exit code to use and true: 127 for a program that is not found, and 125 (helperFailed) for a plan that it cannot read, a plan with no command,
// a confinement that fails, and an exec that fails. When the program was not started as the helper, it returns 0 and false at once.
func RunHelper(args []string, stderr io.Writer) (int, bool) {
	return runIfHelper(args, specFD, bridgeFD, stderr)
}

// runIfHelper runs the helper with its spec on the descriptor specIn when args start it as the helper, and the namespace helper with its socket pair on
// the descriptor bridgeIn when args start it as that.
// A descriptor becomes an os.File only in the helper: an os.File closes its descriptor when the garbage collector frees it.
func runIfHelper(args []string, specIn, bridgeIn uintptr, stderr io.Writer) (int, bool) {
	if len(args) == 2 && args[1] == netnsArg {
		return runNamespace(os.NewFile(specIn, "sandbox plan"), os.NewFile(bridgeIn, "namespace bridge"), args[0], stderr), true
	}

	if len(args) != 2 || args[1] != helperArg {
		return 0, false
	}

	code, err := becomeCommand(os.NewFile(specIn, "sandbox plan"), system{abi: ABI, filter: newKernel().install, restrict: ll.Config.Restrict, execve: syscall.Exec})
	fmt.Fprintf(stderr, "beehest sandbox: %v. The command did not start.\n", err)

	return code, true
}

// system is what the helper asks of the kernel: its Landlock ABI, the socket filter for that ABI, a lock on this process with rules, and the replacement
// of this process by the command. A test replaces them, because a filter and a lock cannot be undone in a test process and the replacement does not return.
type system struct {
	abi      func() (int, error)
	filter   func(abi int) error
	restrict func(cfg ll.Config, rules ...ll.Rule) error
	execve   func(program string, argv, env []string) error
}

// configFor returns the Landlock configuration for the ABI of the kernel: from ABI 9 it handles pathname unix sockets and the abstract socket scope, and
// no rule grants a socket; below that, TCP and the file system.
func configFor(abi int) ll.Config {
	if abi >= unixABI {
		return ll.V9
	}

	return ll.V4
}

// becomeCommand returns only when the command could not start. The code is the exit code of the helper then.
func becomeCommand(plan io.ReadCloser, sys system) (int, error) {
	s, err := readSpec(plan)
	if err != nil {
		return helperFailed, err
	}

	if len(s.Argv) == 0 {
		return helperFailed, errors.New("the sandbox plan has no command")
	}

	program, err := findProgram(s.Argv[0], s.Env)
	if err != nil {
		// A shell gives 127 for a missing program as well, and the command ran no code.
		return notFound, err
	}

	if err := confine(s, sys); err != nil {
		return helperFailed, err
	}

	return helperFailed, sys.execve(program, s.Argv, s.Env)
}

// readSpec reads the spec from plan and closes it, so the command holds no descriptor of the pipe.
func readSpec(plan io.ReadCloser) (spec, error) {
	var s spec

	if err := errors.Join(json.NewDecoder(plan).Decode(&s), plan.Close()); err != nil {
		return s, fmt.Errorf("read the sandbox plan: %w", err)
	}

	return s, nil
}

// confine locks this process. The socket filter for the ABI loads first, at every ABI, and a failure stops the command.
func confine(s spec, sys system) error {
	abi, err := sys.abi()
	if err != nil {
		return fmt.Errorf("read the Landlock ABI: %w", err)
	}

	if err := sys.filter(abi); err != nil {
		return err
	}

	return restrict(s, func(rules ...ll.Rule) error { return sys.restrict(configFor(abi), rules...) })
}

// findProgram looks for name in the PATH of env, the way a shell does for the command. A name with a slash is taken as it is.
func findProgram(name string, env []string) (string, error) {
	if strings.Contains(name, "/") {
		return exec.LookPath(name)
	}

	for _, pair := range env {
		// An empty PATH finds nothing: proc.LookPath would take the PATH of beehest for it.
		if paths, ok := strings.CutPrefix(pair, "PATH="); ok && paths != "" {
			if found, err := proc.LookPath(name, paths); err == nil {
				return found, nil
			}
		}
	}

	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// restrict applies the plan to this process: read and write by path, TCP connect to the proxy port and to each loopback port of the plan, and TCP bind and
// connect on the port that the plan lets the command listen on.
// It fails, and does not fall back, when the kernel cannot apply a part of it.
func restrict(s spec, apply func(rules ...ll.Rule) error) error {
	writes, err := openWrites(s.Plan.Write)
	defer closeAll(writes)

	if err != nil {
		return err
	}

	if err := apply(slices.Concat(readRules(s.Plan.Read), writeRules(writes), portRules(s))...); err != nil {
		return fmt.Errorf("apply the Landlock rules: %w", err)
	}

	return nil
}

// portRules returns the rules of the proxy port, of each loopback port of the plan, and of the port that the command listens on.
func portRules(s spec) []ll.Rule {
	var rules []ll.Rule

	if s.Port > 0 {
		rules = append(rules, ll.ConnectTCP(uint16(s.Port))) //nolint:gosec // a port is below 65536
	}

	for _, port := range s.Plan.Loopback {
		rules = append(rules, ll.ConnectTCP(uint16(port))) //nolint:gosec // Start refuses a plan with a port outside 1 to 65535
	}

	if s.Plan.Listen != 0 {
		rules = append(rules, ll.BindTCP(uint16(s.Plan.Listen)), ll.ConnectTCP(uint16(s.Plan.Listen))) //nolint:gosec // Start refuses a plan with a port outside 1 to 65535
	}

	return rules
}

// readRules returns the read rule of every read path.
func readRules(paths []string) []ll.Rule {
	rules := make([]ll.Rule, 0, len(paths)+1)

	for _, path := range paths {
		rules = append(rules, readRule(path))
	}

	return rules
}

func isFolder(path string) bool {
	info, err := os.Stat(path)

	return err != nil || info.IsDir()
}

func readRule(path string) ll.FSRule {
	if isFolder(path) {
		return ll.RODirs(path).IgnoreIfMissing()
	}

	return ll.ROFiles(path).IgnoreIfMissing()
}

// openWrites opens each write path that exists and follows no link. The caller closes the files, also after an error.
func openWrites(paths []string) ([]*os.File, error) {
	var files []*os.File

	for _, path := range paths {
		file, err := sandbox.OpenExact(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return files, fmt.Errorf("open a write path of the sandbox plan: %w", err)
		}

		files = append(files, file)
	}

	return files, nil
}

// closeAll closes the files, which only name a path.
func closeAll(files []*os.File) {
	for _, file := range files {
		_ = file.Close() // a file that only names a path loses no data
	}
}

// writeRules returns the write rule of each open file.
func writeRules(files []*os.File) []ll.Rule {
	rules := make([]ll.Rule, 0, len(files))

	for _, file := range files {
		rules = append(rules, writeRule(file))
	}

	return rules
}

// writeRule returns the rule that opens the file or folder that file holds, whatever its path names later.
func writeRule(file *os.File) ll.FSRule {
	held := fmt.Sprintf("/proc/self/fd/%d", file.Fd())
	if info, err := file.Stat(); err == nil && !info.IsDir() {
		return ll.RWFiles(held)
	}

	return ll.RWDirs(held)
}
