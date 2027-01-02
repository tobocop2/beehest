package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

// securityTimeout is the longest one call of `security` may run. A locked Keychain can wait for a prompt with no end.
const securityTimeout = 10 * time.Second

// newSecurityRunner returns the runner of the `security` program.
func newSecurityRunner() proc.ExecRunner {
	runner := proc.NewExecRunner("security", "")
	runner.Timeout = securityTimeout

	return runner
}

// startLimit is the longest one program may take to print its version.
const startLimit = 10 * time.Second

// startOutputLimit is the most that is kept and printed of what a program says when it does not start.
const startOutputLimit = 1024

// startsWithin returns the check that the program at path runs: it prints its version within limit, and with DO_NOT_TRACK gh and bd write no ID file in this call.
func startsWithin(limit time.Duration) func(ctx context.Context, path string) error {
	return func(ctx context.Context, path string) error {
		runner := proc.NewExecRunner(path, "")
		runner.Timeout = limit
		runner.Env = []string{"DO_NOT_TRACK=1"}
		runner.KeepBytes = startOutputLimit

		done := runner.Run(ctx, []string{"--version"})

		switch {
		// An open output is that of a program that ended well and left a child behind.
		case done.ExitCode == 0 || done.OutputOpen:
			return nil
		case done.TimedOut:
			return fmt.Errorf("it gave no answer within %s", limit)
		}

		line := cmp.Or(model.FirstLine(done.Stderr), model.FirstLine(done.Stdout), "it ended with exit code "+strconv.Itoa(done.ExitCode))

		// The fix line names the path already, and a program that cannot be executed gives a line that names it twice more.
		return errors.New(strings.TrimPrefix(strings.TrimPrefix(line, path+": "), "fork/exec "+path+": "))
	}
}

// quietGh keeps gh from writing its ID file in a call of doctor.
const quietGh = "DO_NOT_TRACK=1"

// doctorWriters runs the start of the writers of an engine on a table of its own. The gh config folder that the start makes for each writer
// goes into a temporary folder, which is removed, so the state folder stays as it is.
func doctorWriters(ctx context.Context, cfg config.Config, env map[string]string) (err error) {
	var folder string

	if slices.ContainsFunc(slices.Collect(maps.Values(cfg.Projects)), config.Project.HasWriter) {
		if folder, err = os.MkdirTemp("", "beehest-doctor-"); err != nil {
			return fmt.Errorf("make a temporary folder for the gh config of a writer: %w. Make the folder that TMPDIR names, or set TMPDIR to a folder that you can write", err)
		}

		defer func() { err = errors.Join(err, os.RemoveAll(folder)) }()
	}

	// The start of the writers asks for no state folder, so the table gets none.
	table := newAdapters(proc.NewExecRunner("bd", ""), nil, env)
	table.writers.owner.quiet = []string{quietGh}

	if err = table.startWriters(ctx, cfg, flow.Options{StateDir: folder, Env: env}); err != nil {
		return err
	}

	return checkRoleFolders(cfg, env)
}

// checkRoleFolders refuses a state folder in which a run cannot make the gh config folder of a writer. The check of the state folder
// names a state folder that has no path.
func checkRoleFolders(cfg config.Config, env map[string]string) error {
	state, err := config.StateDir(env)
	if err != nil {
		return nil //nolint:nilerr // The check of the state folder reports it.
	}

	for _, name := range slices.Sorted(maps.Keys(cfg.Projects)) {
		if project := cfg.Projects[name]; project.HasWriter() {
			if err = checkRoleFolder(roleFolder(state, project.Project)); err != nil {
				return fmt.Errorf("project %s: %w", project.Name, err)
			}
		}
	}

	return nil
}

// nearestName returns path, or the nearest name above it that is there.
func nearestName(path string) string {
	for {
		// A name below a file is not there either.
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return path
		}

		path = filepath.Dir(path)
	}
}

// checkRoleFolder refuses the folder dir when a run cannot make it, or cannot remove it first. It writes nothing.
func checkRoleFolder(dir string) error {
	// The nearest name above dir that is there decides. A run removes dir from its parent and makes each folder that is not there.
	path := nearestName(filepath.Dir(dir))

	info, err := os.Stat(path)
	if err == nil && !info.IsDir() {
		err = &fs.PathError{Op: "mkdir in", Path: path, Err: syscall.ENOTDIR}
	}

	if err != nil {
		return fmt.Errorf("make the gh config folder: %w. Move %s away, and a run makes the folder", err, model.ShellQuote(path))
	}

	if err = unix.Access(path, unix.W_OK|unix.X_OK); err != nil {
		denied := &fs.PathError{Op: "mkdir in", Path: path, Err: err}

		return fmt.Errorf("make the gh config folder: %w. Run `chmod u+wx %s`", denied, model.ShellQuote(path))
	}

	return nil
}

// newDoctor composes the doctor from the adapter table: the Keychain through `security`, the tool versions, the logins and the fix texts that the table declares, and the test scope of the steps.
func newDoctor(table adapters, security proc.Runner) cli.Doctor {
	versions := table.toolVersions()
	// The version of gh is not in the table: check config runs the checks of the table, and it needs no gh.
	versions[forgegithub.Tool] = requireGh

	return cli.Doctor{
		TokenReadable: func(ctx context.Context, entry string) bool {
			// The token is read to prove the entry holds one. It is never kept or printed.
			done := security.Run(ctx, []string{"find-generic-password", "-s", entry, "-w"})

			return done.ExitCode == 0 && strings.TrimSpace(done.Stdout) != ""
		},
		Starts:         startsWithin(startLimit),
		ToolVersions:   versions,
		Logins:         table.logins(),
		ConfigDirFixes: table.configFixes(),
		TokenFixes:     table.tokenFixes(),
		Readiness:      doctorReadiness(table),
		Writers:        doctorWriters,
		UserScope:      proc.ProbeScope,
	}
}
