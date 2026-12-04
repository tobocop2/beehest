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

// startOf returns the function that starts the command of the run: the whole CLI runs under the enforcer of the spec when the spec has a sandbox and the
// profile has no sandbox of its own, or has one that needs an outer layer and the spec names the enforcer of that layer. Every other run starts as it is.
func startOf(spec Spec, p Profile, cmd *exec.Cmd, runDir string) starter {
	switch {
	case spec.Sandbox == nil:
		return startPlain
	case p.Confine:
		return confinement{enforcer: spec.Enforcer, plan: confinePlan(spec, cmd.Path, runDir), login: loginFolder(spec), shared: spec.ConfigFolder, seed: p.Seed}.start
	case p.OuterOS != "" && spec.Enforcer != nil:
		return confinement{enforcer: spec.Enforcer, plan: outerPlan(spec, cmd.Path, runDir)}.start
	}

	return startPlain
}

// loginFolder returns the config folder that the CLI of a run gets: the folder of the runner, or for a confined run the folder of the run in its temporary folder. A confined run cannot
// read or write the shared folder of the runner, so a shell of the run cannot read the session stores of earlier steps, change the login or plant a plugin that later steps load.
func loginFolder(spec Spec) string {
	return spec.Sandbox.LoginFolder()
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
	// login is the folder of the run for the CLI, shared the login folder of the runner, and seed the files that the run copies from the second to the first.
	login, shared string
	seed          []string
}

// start starts the command under the enforcer, with the allow-list proxy of the plan when the plan has network.
func (c confinement) start(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func(), error) {
	argv := append([]string{cmd.Path}, cmd.Args[1:]...)

	if err := copyLogin(c.login, c.shared, c.seed); err != nil {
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

	return sandbox.Plan{Read: read, Write: write, Network: len(box.Network) > 0, Domains: slices.Clone(box.Network)}
}

// outerPlan is the plan of the outer layer of a CLI with a sandbox of its own: the paths of confinePlan and the config folder of the runner, which the CLI
// writes its session to. The plan has no network: the CLI reaches its own servers, and its own sandbox limits the network of its shell.
func outerPlan(spec Spec, program, runDir string) sandbox.Plan {
	plan := confinePlan(spec, program, runDir)
	plan.Write = append(plan.Write, spec.ConfigFolder)
	plan.Network, plan.Domains = false, nil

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
