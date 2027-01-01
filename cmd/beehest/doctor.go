package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/cli"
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
		UserScope:      proc.ProbeScope,
	}
}
