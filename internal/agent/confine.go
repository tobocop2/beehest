package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/tobocop2/beehest/internal/sandbox"
)

// starter starts the command of a run with its output going to stdout and stderr. It returns the process that runs, which is the command or the process
// of an enforcer that runs it, and the function to call after the run: it stops what the start made. A start that fails returns the command as it was and an
// error, and a function that does nothing.
type starter func(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func(), error)

// startPlain starts the command as it is.
func startPlain(_ context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func(), error) {
	cmd.Stdout, cmd.Stderr = stdout, stderr

	return cmd, func() {}, cmd.Start()
}

// confinedBy returns the confinement under which the whole CLI of the run starts, and false when the CLI starts as it is. The CLI runs under the enforcer of the spec
// when the spec has a sandbox and the profile has no sandbox of its own, or has one that needs an outer layer and the spec names the enforcer of that layer.
// The step and the read of the version of the CLI both start through it, so the two cannot run under different enforcers.
func confinedBy(spec Spec, p Profile, program, runDir string) (confinement, bool) {
	switch {
	case spec.Sandbox != nil && p.Confine:
		return confinement{enforcer: spec.Enforcer, plan: confinePlan(spec, program, runDir)}, true
	case spec.Sandbox != nil && p.Outer && spec.Enforcer != nil:
		return confinement{enforcer: spec.Enforcer, plan: outerPlan(spec, program, runDir)}, true
	}

	return confinement{}, false
}

// startOf returns the function that starts the command of the run: under the confinement of confinedBy when the run has one, else as it is.
// A launch with LoginFiles gets its login folder filled before the start, unless the confined start fills it.
func startOf(spec Spec, p Profile, cmd *exec.Cmd, runDir string, launch Launch) starter {
	c, confined := confinedBy(spec, p, cmd.Path, runDir)

	switch {
	case confined && p.Confine:
		c.login = loginFill{folder: loginFolder(spec), shared: spec.ConfigFolder, seed: p.Seed, files: launch.LoginFiles}

		return c.start
	case confined:
		return withLogin(launch, p, spec, runDir, c.start)
	}

	return withLogin(launch, p, spec, runDir, startPlain)
}

// withLogin returns the starter that fills the login folder of the run, then starts like next. A launch with no LoginFiles has no login folder to fill, so it starts like next.
func withLogin(launch Launch, p Profile, spec Spec, runDir string, next starter) starter {
	if len(launch.LoginFiles) == 0 {
		return next
	}

	fill := loginFill{folder: runLogin(runDir), shared: spec.ConfigFolder, seed: p.Seed, files: launch.LoginFiles}

	return func(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func(), error) {
		if err := fill.fill(); err != nil {
			return cmd, func() {}, err
		}

		return next(ctx, cmd, stdout, stderr)
	}
}

// carriedLogin returns the launch with the LoginFiles that the profile carries from the shared login folder into the private one, or why the run does not start.
// A launch with no LoginFiles has no private folder, so it is returned as it is.
func carriedLogin(p Profile, shared string, launch Launch) (Launch, string) {
	if p.CarryLogin == nil || len(launch.LoginFiles) == 0 {
		return launch, ""
	}

	files, problem := p.CarryLogin(shared, launch.LoginFiles)
	launch.LoginFiles = files

	return launch, problem
}

// loginName is the folder in the run folder that holds the login folder of a run with LoginFiles and no confinement.
const loginName = "login"

// runLogin returns the login folder of a run that is not confined, in its run folder.
func runLogin(runDir string) string {
	return filepath.Join(runDir, loginName)
}

// loginFolder returns the config folder that the CLI of a confined run gets: the folder of the run in its temporary folder. A confined run cannot
// read or write the shared folder of the runner, so a shell of the run cannot read the session stores of earlier steps, change the login or plant a plugin that later steps load.
func loginFolder(spec Spec) string {
	return spec.Sandbox.LoginFolder()
}

// loginOf returns the config folder that the CLI of a run gets, or "" when the runner has none and the run needs none. A launch with LoginFiles always gets a private folder:
// in the temporary folder of a confined run, else in the run folder. A confined run with no LoginFiles gets its folder only when the runner has a config folder.
func loginOf(spec Spec, p Profile, launch Launch, runDir string) string {
	confined := spec.Sandbox != nil && p.Confine

	switch {
	case confined && (len(launch.LoginFiles) > 0 || spec.Runner.ConfigDir != ""):
		return loginFolder(spec)
	case len(launch.LoginFiles) > 0:
		return runLogin(runDir)
	}

	return spec.Runner.ConfigDir
}

// loginFill is the private login folder of one run: the folder, the shared login folder of the runner, the files of the shared folder that the run copies, and the files that the launch writes after the copy.
type loginFill struct {
	folder, shared string
	seed           []string
	files          map[string]string
}

// fill copies the seed files that the runner holds into the folder, then writes the files of the launch, which win over a copy of the same name.
func (l loginFill) fill() error {
	if err := copyLogin(l.folder, l.shared, l.seed); err != nil {
		return err
	}

	if problem := writeFiles(l.folder, l.files); problem != "" {
		return errors.New(problem)
	}

	return nil
}

// copyLogin copies each file of names that the shared login folder holds into the login folder of the run, and makes the folders on the way. A file that does not exist is skipped.
// A file that exists and cannot be read ends the start of the run.
func copyLogin(login, shared string, names []string) error {
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(shared, name)) //nolint:gosec // a file of the login folder of the runner, named by the profile
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return fmt.Errorf("copy %s of the login folder of the runner: %w", name, err)
		}

		to := filepath.Join(login, name)

		if err := os.MkdirAll(filepath.Dir(to), runDirMode); err != nil {
			return fmt.Errorf("copy %s of the login folder of the runner: %w", name, err)
		}

		if err := os.WriteFile(to, data, launchFileMode); err != nil { //nolint:gosec // to lies inside the login folder of the run, and name is a path of the profile
			return fmt.Errorf("copy %s of the login folder of the runner: %w", name, err)
		}
	}

	return nil
}

// confinement is the enforcer and the plan under which the runner starts the whole CLI of one run.
type confinement struct {
	enforcer sandbox.Enforcer
	plan     sandbox.Plan
	// login is the private login folder that the run fills before the start. The zero value fills nothing.
	login loginFill
}

// start starts the command under the enforcer, with the allow-list proxy of the plan when the plan has network.
func (c confinement) start(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func(), error) {
	argv := append([]string{cmd.Path}, cmd.Args[1:]...)

	if err := c.login.fill(); err != nil {
		return cmd, func() {}, err
	}

	child, stop, err := sandbox.Launch(ctx, c.enforcer, c.plan, sandbox.Command{Argv: argv, Dir: cmd.Dir, Env: cmd.Env, Stdin: cmd.Stdin, Stdout: stdout, Stderr: stderr})
	if err != nil {
		return cmd, func() {}, err
	}

	return child, stop, nil
}

// confinePlan maps the sandbox plan of a run to the plan of the enforcer that confines the whole CLI. The CLI and its shell may read the system folders, the work folder,
// the shared git folders, the read paths of the run, the Go module cache and the folders of the CLI program. They may write the
// work folder unless the run has no edits, the shared git folders, the temporary folder of the run, which holds the login folder of the run where the CLI keeps its session,
// the run folder, and the folder of each output file. They reach the domains of the plan through the allow-list proxy and no other address. Every other path is closed, so the credential paths of the plan need no rule.
// The patterns of DenyPatterns, the .env files of the work folder, go to the enforcer as its deny list: the enforcer cannot close a file inside a folder that the plan opens, so it closes the file or refuses to start.
func confinePlan(spec Spec, program, runDir string) sandbox.Plan {
	box := spec.Sandbox

	read := slices.Concat(sandbox.SystemRead(), []string{box.Work}, box.GitDirs, box.Read, box.ReadDirs, programFolders(program))
	if box.ModuleCache != "" {
		read = append(read, box.ModuleCache)
	}

	write := slices.Concat(sandbox.SystemWrite(), []string{box.Temp, runDir}, box.GitDirs)
	if !spec.NoEdits {
		write = append(write, box.Work)
	}

	for _, file := range spec.Write {
		write = append(write, filepath.Dir(file))
	}

	return sandbox.Plan{Read: read, Write: write, Network: len(box.Network) > 0, Domains: slices.Clone(box.Network), DenyRead: slices.Clone(box.DenyPatterns), DenyReadExcept: slices.Clone(box.DenyPatternsExcept)}
}

// outerPlan is the plan of the outer layer of a CLI with a sandbox of its own: the paths of confinePlan and the config folder of the runner, which the CLI
// writes its session to. The plan has no network: the CLI reaches its own servers, and its own sandbox limits the network of its shell. It has no deny list
// and no exception list: the CLI applies the deny patterns itself, as rules of its own sandbox and of its file tools.
func outerPlan(spec Spec, program, runDir string) sandbox.Plan {
	plan := confinePlan(spec, program, runDir)
	plan.Write = append(plan.Write, spec.ConfigFolder)
	plan.Network, plan.Domains, plan.DenyRead, plan.DenyReadExcept = false, nil, nil, nil

	return plan
}

// programFolders returns the folder of the program and the folder of the file that the program is a link to, once each. The CLI reads files next to itself.
func programFolders(program string) []string {
	target, err := filepath.EvalSymlinks(program)
	if err != nil {
		target = program
	}

	return slices.Compact([]string{filepath.Dir(program), filepath.Dir(target)})
}
