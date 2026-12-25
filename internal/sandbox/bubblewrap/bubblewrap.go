// Package bubblewrap runs a command under one bubblewrap that closes every write outside the write paths of a plan, every socket of the host in /run and /tmp,
// and each older socket elsewhere that the kernel lists by its real path. The plan can open a socket. It is the outer layer of a CLI whose own sandbox closes the
// reads and the network, so it leaves both open, and the table of sandbox_enforcer does not hold it.
package bubblewrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// Name is the name of this enforcer. It is not a value of sandbox_enforcer.
const Name = "bubblewrap"

// Program is the bubblewrap program that the enforcer looks up on the search path.
const Program = "bwrap"

// privateTmp is the folder that the command gets as a new, empty tmpfs, so a write there never reaches the folder of the host.
const privateTmp = "/tmp"

// probeLimit is the time that the probe of Check may run.
const probeLimit = 30 * time.Second

// firstFile is the descriptor of the first extra file of a process.
const firstFile = 3

// signalBase is added to the signal number for the exit code of a command that a signal ended.
const signalBase = 128

// freshMounts are the folders that bubblewrap mounts new, with their own device files and process files, so a write path in them needs no bind.
func freshMounts() []string { return []string{"/dev", "/proc"} }

// Enforcer runs a command under bubblewrap. path is the search path in which it finds Program, sockets is the socket table of the kernel and resolver is the
// file that names the servers of the name lookup.
type Enforcer struct {
	path, sockets, resolver string
}

// New returns the enforcer that finds Program in the colon-separated folders of path.
func New(path string) Enforcer {
	return Enforcer{path: path, sockets: socketTable, resolver: resolverFile}
}

// Name returns Name.
func (Enforcer) Name() string { return Name }

// argsFor returns the options of bubblewrap for a plan: the whole root read only, a new /dev and /proc, a new /tmp and /run that hold only the links of links, each
// read path in these two read only, each write path of files writable, each closed path of the plan read only again, and the null device over each path of hidden. A path inside another one is bound after it. A read path in a write path gets no
// bind, so it is writable. A path that does not exist is skipped. The bind of a write path names the open file of files, so it follows no link. A plan with CloseNetwork gets a new network space, which holds a loopback device and no address, so the command reaches no listener of the host.
func argsFor(plan sandbox.Plan, links map[string]string, hidden []string, files []*os.File) []string {
	args := newMounts(links)
	if plan.CloseNetwork {
		args = append(args, "--unshare-net")
	}

	sources := sourcesOf(plan, files)
	for _, path := range slices.Sorted(maps.Keys(sources)) {
		args = append(args, append(sources[path], path)...)
	}

	return append(args, closedArgs(plan.ClosedWrites(), hidden)...)
}

// sourcesOf maps each path that the command needs bound to the option and the source of its bind.
func sourcesOf(plan sandbox.Plan, files []*os.File) map[string][]string {
	sources := map[string][]string{}

	for path, writable := range binds(plan) {
		if !writable {
			sources[path] = []string{"--ro-bind-try", path}
		}
	}

	for i, file := range files {
		sources[file.Name()] = []string{bindOption, strconv.Itoa(firstFile + i)}
	}

	return sources
}

// closedArgs returns the options that come after the write paths: each path of closed read only, and the null device over each path of hidden.
func closedArgs(closed, hidden []string) []string {
	var args []string
	for _, path := range closed {
		args = append(args, "--ro-bind", path, path)
	}

	for _, path := range hidden {
		args = append(args, "--ro-bind", os.DevNull, path)
	}

	return args
}

// newMounts returns the options that come before each path of the plan: the root read only, a new /dev and /proc, each private folder, and the links in them.
func newMounts(links map[string]string) []string {
	args := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc"}
	for _, folder := range privateFolders() {
		args = append(args, "--tmpfs", folder)
	}

	for _, link := range slices.Sorted(maps.Keys(links)) {
		args = append(args, "--symlink", links[link], link)
	}

	return args
}

// binds maps each path that the command needs bound to true when it may write it: each write path outside the fresh mounts, each folder in one that must stay
// in its place, because the command cannot move a mount, and each read path in a private folder that is in none of those write paths.
// A path that is not absolute names no folder of the plan, and bubblewrap would take it from its own folder, so it gets no bind.
func binds(plan sandbox.Plan) map[string]bool {
	writable := map[string]bool{}

	for _, path := range slices.Concat(plan.Write, sandbox.Plan{Write: plan.Write, DenyWrite: plan.ClosedWrites()}.Holders()) {
		if path = filepath.Clean(path); filepath.IsAbs(path) && !slices.ContainsFunc(freshMounts(), func(dir string) bool { return within(path, dir) }) {
			writable[path] = true
		}
	}

	writes := slices.Collect(maps.Keys(writable))

	for _, path := range plan.Read {
		path = filepath.Clean(path)
		if filepath.IsAbs(path) && inPrivate(path) && !slices.ContainsFunc(writes, func(dir string) bool { return within(path, dir) }) {
			writable[path] = false
		}
	}

	return writable
}

// openWrites opens each path that the command may write and that exists, and follows no link, so the command gets the exact path of the plan. The caller
// closes the files, also after an error.
func openWrites(plan sandbox.Plan) ([]*os.File, error) {
	var files []*os.File

	for path, writable := range binds(plan) {
		if !writable {
			continue
		}

		file, err := sandbox.OpenExact(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return files, fmt.Errorf("%s cannot open a write path, so the step did not start: %w", Program, err)
		}

		files = append(files, file)
	}

	return files, nil
}

// closeAll closes the files, which bubblewrap holds a copy of.
func closeAll(files []*os.File) {
	for _, file := range files {
		_ = file.Close() // the file only names a path, so no data is lost
	}
}

// within reports whether path is dir or lies inside it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// bindOption is the option that binds an open file, so bubblewrap follows no link to it.
const bindOption = "--bind-fd"

// probePath is the write path of the plan that Check runs, a folder that every system has. The command of Check writes nothing.
const probePath = "/usr"

// Check says whether bubblewrap runs here: it starts a command that does nothing under the options of a plan with one write path, so a bubblewrap that cannot
// bind an open file is refused.
func (e Enforcer) Check() error {
	return e.CheckFor(context.Background())
}

// CheckFor is Check for a step that ends with ctx: it stops when ctx ends.
func (e Enforcer) CheckFor(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, probeLimit)
	defer cancel()

	var out bytes.Buffer

	child, err := e.Start(ctx, sandbox.Plan{Write: []string{probePath}}, 0, sandbox.Command{Argv: []string{"true"}, Env: []string{"PATH=/usr/bin:/bin"}, Stdout: &out, Stderr: &out})
	if err == nil {
		err = child.Wait()
	}

	if err != nil {
		return fmt.Errorf("%w: %s cannot start a sandbox (%w): %s%s", sandbox.ErrUnavailable, Program, err, strings.TrimSpace(out.String()), repairOf(out.String()))
	}

	return nil
}

// repairOf returns the repair for a bubblewrap that does not know the option of a write path, as its output says, or "" for any other output.
func repairOf(out string) string {
	if !strings.Contains(out, bindOption) {
		return ""
	}

	return ". Beehest needs a bubblewrap with the option " + bindOption + ". Install bubblewrap 0.10 or later, or a package that has the option, then run the step again."
}

// Run starts the command as Start does and waits for it. It returns the exit code of the command, or 128 plus the signal number when a signal ended it.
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
		return 0, fmt.Errorf("wait for %s: %w", Program, err)
	}

	return codeOf(exited), nil
}

// codeOf returns the exit code of a process that ended, or 128 plus the signal number when a signal ended it.
func codeOf(exited *exec.ExitError) int {
	if status, ok := exited.Sys().(syscall.WaitStatus); ok && status.Signaled() { // Sys holds the wait status of the platform
		return signalBase + int(status.Signal())
	}

	return exited.ExitCode()
}

// Start starts the command under bubblewrap in its own process group, with the environment, folder, input and output of the command, and does not wait.
// The proxy port is not used: the network stays open unless the plan sets CloseNetwork. A plan with DenyRead patterns is refused, because bubblewrap cannot close a file that may not exist yet.
func (e Enforcer) Start(ctx context.Context, plan sandbox.Plan, _ int, cmd sandbox.Command) (*exec.Cmd, error) {
	if len(plan.DenyRead) > 0 {
		return nil, fmt.Errorf("%s cannot close a file that matches a deny pattern, so the step did not start. Run the step under another enforcer", Program)
	}

	files, err := openWrites(plan)
	defer closeAll(files)

	if err != nil {
		return nil, err
	}

	child, err := e.confined(ctx, plan, files, cmd)
	if err != nil {
		return nil, err
	}

	return startInScope(ctx, child, cmd.Scope)
}

// confined returns the process, not yet started, that runs the command under bubblewrap with the options of the plan, whose write paths are open in files.
// Bubblewrap closes each file after its bind, so the command gets none.
func (e Enforcer) confined(ctx context.Context, plan sandbox.Plan, files []*os.File, cmd sandbox.Command) (*exec.Cmd, error) {
	program, err := proc.LookPath(Program, e.path)
	if err != nil {
		return nil, fmt.Errorf("%s is not installed: %w", Program, err)
	}

	args, err := e.options(plan, files, cmd.Env)
	if err != nil {
		return nil, err
	}

	child := proc.GroupCommand(ctx, program, slices.Concat(args, cmd.Argv), cmd.Dir)
	child.Env, child.Stdin, child.ExtraFiles = cmd.Env, cmd.Stdin, files
	child.Stdout, child.Stderr = sandbox.OrDiscard(cmd.Stdout), sandbox.OrDiscard(cmd.Stderr)

	return child, nil
}

// startInScope starts child, inside the scope when scope names one, and returns it.
func startInScope(ctx context.Context, child *exec.Cmd, scope string) (*exec.Cmd, error) {
	if err := proc.Scope(ctx, child, scope); err != nil {
		return nil, err
	}

	if err := child.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", Program, err)
	}

	return child, nil
}
