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

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// starter starts the command of a run with its output going to stdout and stderr. It returns the process that runs, which is the command or the process
// of an enforcer that runs it, and the function to call after the run: it stops what the start made, the scope included, and returns the note for a scope
// that did not stop, or "". A start that fails returns the command as it was and an error, and a function that does nothing.
type starter func(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func() string, error)

// noStop is the stop of a start that made nothing.
func noStop() string { return "" }

// startPlain returns the starter of a command that no enforcer confines. It starts the command in the scope when scope names one, else as it is.
func startPlain(scope string) starter {
	return func(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func() string, error) {
		cmd.Stdout, cmd.Stderr = stdout, stderr

		if err := proc.Scope(ctx, cmd, scope); err != nil {
			return cmd, noStop, err
		}

		if err := cmd.Start(); err != nil {
			return cmd, noStop, err
		}

		return cmd, func() string { return stopScope(ctx, scope) }, nil
	}
}

// confinedBy returns the confinement under which the whole CLI of the run starts, and false when the CLI starts as it is. The CLI runs under the enforcer of the spec
// when the spec has a sandbox and the profile has no sandbox of its own, or has one that needs an outer layer and the spec names the enforcer of that layer.
// The step and the read of the version of the CLI both start through it, so the two cannot run under different enforcers.
// Every start of the CLI goes through it, so each one can run the git of Apple when the plan names a developer folder. The cache of xcrun lies in runDir, which each plan writes.
func confinedBy(spec Spec, p Profile, program, runDir string) (confinement, bool) {
	var plan sandbox.Plan

	switch {
	case spec.Sandbox != nil && p.Confine:
		plan = confinePlan(spec, program, runDir)
	case spec.Sandbox != nil && p.OuterOS != "" && spec.Enforcer != nil:
		plan = outerPlan(spec, program, runDir)
	default:
		return confinement{}, false
	}

	plan, developer := plan.WithDeveloper(spec.Sandbox.Developer, runDir)

	return confinement{enforcer: spec.Enforcer, plan: plan, developer: developer}, true
}

// startOf returns the function that starts the command of the run: under the confinement of confinedBy when the run has one, else as it is.
// A run that the profile confines gets its login folder filled before the start, and the port of a provider on this machine (Profile.Provider). words start the CLI.
func startOf(spec Spec, p Profile, cmd *exec.Cmd, runDir string, words []string) starter {
	c, confined := confinedBy(spec, p, cmd.Path, runDir)

	c.scope = spec.Scope

	switch {
	case confined && p.Confine:
		c.login = loginFill{folder: loginFolder(spec), shared: spec.ConfigFolder, seed: p.Seed}
		c = withModelServer(c, spec.Runner.BaseURL)

		if p.Provider != nil {
			return providerAsk{query: *p.Provider, words: words, model: spec.Model, temp: spec.Sandbox.Temp, root: runDir}.starter(c)
		}

		return c.start
	case confined:
		return c.start
	}

	return startPlain(spec.Scope)
}

// loginFolder returns the config folder that the CLI of a confined run gets: the folder of the run in its temporary folder. A confined run cannot
// read or write the shared folder of the runner, so a shell of the run cannot read the session stores of earlier steps, change the login or plant a plugin that later steps load.
func loginFolder(spec Spec) string {
	return spec.Sandbox.LoginFolder()
}

// loginOf returns the config folder that the CLI of a run gets, or "" when the runner has none. A confined run with a config folder gets its own folder in the temporary folder.
func loginOf(spec Spec, p Profile) string {
	if spec.Sandbox != nil && p.Confine && spec.Runner.ConfigDir != "" {
		return loginFolder(spec)
	}

	return spec.Runner.ConfigDir
}

// loginFill is the private login folder of one run: the folder, the shared login folder of the runner and the files of the shared folder that the run copies.
type loginFill struct {
	folder, shared string
	seed           []string
}

// fill copies the seed files that the runner holds into the folder.
func (l loginFill) fill() error {
	return copyLogin(l.folder, l.shared, l.seed)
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
	// developer holds the variables of the developer folder of the plan. They come after the environment of the command, so no other value wins.
	developer []string
	// login is the private login folder that the run fills before the start. The zero value fills nothing.
	login loginFill
	// scope is the systemd user scope that the enforcer and the command run in. The zero value means none.
	scope string
}

// start starts the command under the enforcer, with the allow-list proxy of the plan when the plan has network. It is a starter.
func (c confinement) start(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (*exec.Cmd, func() string, error) {
	argv := append([]string{cmd.Path}, cmd.Args[1:]...)

	if err := c.login.fill(); err != nil {
		return cmd, noStop, err
	}

	child, stop, err := sandbox.Launch(ctx, c.enforcer, c.plan, sandbox.Command{Argv: argv, Dir: cmd.Dir, Env: append(slices.Clip(cmd.Env), c.developer...), Stdin: cmd.Stdin, Stdout: stdout, Stderr: stderr, Scope: c.scope})
	if err != nil {
		return cmd, noStop, err
	}

	return child, func() string {
		note := stopScope(ctx, c.scope)
		stop()

		return note
	}, nil
}

// confinePlan maps the sandbox plan of a run to the plan of the enforcer that confines the whole CLI. The CLI and its shell may read the system folders, the work folder,
// the shared git folders, the read paths of the run, the Go module cache and the folders of the CLI program. They may write the
// work folder unless the run has no edits, the shared git folders, the temporary folder of the run, which holds the login folder of the run where the CLI keeps its session,
// the run folder, and the folder of each output file. They reach the domains of the plan through the allow-list proxy and no other address. Every other path is closed, so the credential paths of the plan need no rule.
// The patterns of DenyPatterns, the .env files of the work folder, go to the enforcer as its deny list: the enforcer cannot close a file inside a folder that the plan opens, so it closes the file or refuses to start.
// The paths of DenyWrite, such as the .git folder of a plain checkout, go to the enforcer too: they stay readable, and no command of the run can write them.
func confinePlan(spec Spec, program, runDir string) sandbox.Plan {
	box := spec.Sandbox

	read := slices.Concat(sandbox.SystemRead(), box.Opened(), box.ReadDirs, ProgramFolders(program))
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

	return sandbox.Plan{Read: read, Write: write, Network: len(box.Network) > 0, Domains: slices.Clone(box.Network), DenyRead: slices.Clone(box.DenyPatterns), DenyReadExcept: slices.Clone(box.DenyPatternsExcept), DenyWrite: slices.Clone(box.DenyWrite)}
}

// outerPlan is the plan of the outer layer of a CLI with a sandbox of its own: the paths of confinePlan and the config folder of the runner, which the CLI
// writes its session to. The plan has no network: the CLI reaches its own servers, and its own sandbox limits the network of its shell. It has no deny list,
// no exception list and no closed write path: the CLI applies them itself, as rules of its own sandbox and of its file tools.
func outerPlan(spec Spec, program, runDir string) sandbox.Plan {
	plan := confinePlan(spec, program, runDir)
	plan.Write = append(plan.Write, sandbox.RealPath(spec.ConfigFolder))
	plan.Network, plan.Domains, plan.DenyRead, plan.DenyReadExcept, plan.DenyWrite = false, nil, nil, nil, nil

	return plan
}

// ProgramFolders returns the folder of the program and the folder of the file that the program is a link to, once each. The CLI reads files next to itself.
func ProgramFolders(program string) []string {
	target, err := filepath.EvalSymlinks(program)
	if err != nil {
		target = program
	}

	return slices.Compact([]string{filepath.Dir(program), filepath.Dir(target)})
}
