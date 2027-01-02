package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/pool"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/readiness"
)

// ErrDoctorIncomplete is the cause when the Doctor has no value for a field. Every field is required.
var ErrDoctorIncomplete = errors.New("the doctor is missing a reader")

// Doctor holds the checks that need a program outside the process. Every field is required: a check that is left out would read as a pass.
// A map that is not nil is the declaration of the adapter table. An empty map says that no tool or agent has a check of that kind. A nil map is a reader that was never given.
type Doctor struct {
	// TokenReadable says whether the Keychain entry holds a token. It never returns the token.
	TokenReadable func(ctx context.Context, entry string) bool
	// Starts starts the program at path with a call that changes nothing, and returns why it did not run.
	Starts func(ctx context.Context, path string) error
	// ToolVersions returns why an installed tool is too old to use, by tool name.
	ToolVersions map[string]func(ctx context.Context) error
	// Logins reads the usage of a runner, by agent. Its reading says whether the login of the runner has plan limits.
	Logins map[model.Agent]func(ctx context.Context, runner model.Runner) model.Reading
	// ConfigDirFixes gives the text that tells a person to log in, for an agent whose config folder is missing, by agent.
	ConfigDirFixes map[model.Agent]func(dir string) string
	// TokenFixes gives the text that tells a person to store the token, for an agent whose Keychain entry is missing, by agent.
	TokenFixes map[model.Agent]func(entry string) string
	// Readiness finds what each project needs before a run: the programs of its gate on each of its hosts, and a git that starts in the sandbox.
	Readiness func(ctx context.Context, cfg config.Config) []readiness.Finding
	// Writers makes the checks of the writer and tracker tokens and of the forge abilities that the start of a run makes. It leaves no file behind.
	Writers func(ctx context.Context, cfg config.Config, env map[string]string) error
	// UserScope starts a test scope of the systemd user session and returns why none starts. It returns nil on a system with no such scope.
	UserScope func() error
}

// complete returns an error that names each field that has no value.
func (d Doctor) complete() error {
	given := []bool{d.TokenReadable != nil, d.Starts != nil, d.ToolVersions != nil, d.Logins != nil, d.ConfigDirFixes != nil, d.TokenFixes != nil, d.Readiness != nil, d.Writers != nil, d.UserScope != nil}

	var missing []string

	for i, name := range []string{"TokenReadable", "Starts", "ToolVersions", "Logins", "ConfigDirFixes", "TokenFixes", "Readiness", "Writers", "UserScope"} {
		if !given[i] {
			missing = append(missing, name)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	return fmt.Errorf("%w: %s", ErrDoctorIncomplete, strings.Join(missing, ", "))
}

// fix is the text that tells the user how to make a failed check pass. It is the error of the check.
type fix string

func (f fix) Error() string { return string(f) }

// warning is the error of a check that found an effect to know of, and nothing that stops a run. The report prints it, and the exit code stays.
type warning string

func (w warning) Error() string { return string(w) }

// notMade is the error of a line that names checks of a run that doctor does not make. The report prints it as a skip.
type notMade string

func (n notMade) Error() string { return string(n) }

// Is makes the report print the line as the skip of a check that cannot be made.
func (notMade) Is(target error) bool { return target == readiness.ErrUnsupported }

// checksOfARunOnly names what the start of a run checks and doctor does not.
const checksOfARunOnly notMade = "doctor does not check the item or the workflow file, does not take the lock of an engine, does not read what the database holds, and does not check the rights of the database role. A run checks these."

// The checks that ask a server can wait long, so the report names each before it runs.
const (
	databaseName = "database"
	tokensName   = "tokens and forge abilities"
)

// check is one line of the report: a name and a run that returns nil when the check passes, and the fix when it fails.
type check struct {
	name string
	run  func() error
}

func newDoctorCommand(ctx context.Context, env map[string]string, doctor Doctor, registry config.Adapters) *cobra.Command {
	var flag string

	command := &cobra.Command{
		Use:   "doctor",
		Short: "Check that this machine can run beehest, and name the fix for each failure",
		Long:  "Check the config folder, the state folder, the login folder and the token of each runner, and the programs that the projects need: git always, bd for a project with beads, gh for a project with GitHub, that each of them starts, and that bd and gh are new enough. Check also the programs that a project names in needs, on each of its hosts, and that git starts in the sandbox of each project that has it on. Check the database, the log file, the writer and tracker tokens and the forge abilities as the start of a run does, without a write to the state folder or the database. Warn when no systemd user scope starts for the steps. Exit 0 when no check fails, 1 when one fails.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDoctor(ctx, cmd.OutOrStdout(), env, doctor, registry, flag)
		},
	}
	addConfigFlag(command, &flag)

	return command
}

func runDoctor(ctx context.Context, stdout io.Writer, env map[string]string, doctor Doctor, registry config.Adapters, flag string) error {
	if err := doctor.complete(); err != nil {
		return err
	}

	dir, err := config.FolderPath(env, flag)
	if err != nil {
		return err
	}

	if printReport(stdout, doctorChecks(notingLeft(ctx, stdout, "WARN "), env, doctor, registry, dir)) {
		return &ExitError{Code: exitError}
	}

	return nil
}

// printReport runs each check, prints its lines and says whether one failed. It names a check that can wait before that check runs.
func printReport(stdout io.Writer, checks []check) bool {
	failed := false

	for _, item := range checks {
		if item.name == databaseName || item.name == tokensName {
			_, _ = fmt.Fprintf(stdout, "wait %s\n", item.name)
		}

		failed = report(stdout, item) || failed
	}

	return failed
}

// report prints the line of one check and says whether it failed.
func report(stdout io.Writer, item check) bool {
	err := item.run()

	var known warning

	// A failed write to stdout has no recovery.
	switch {
	case err == nil:
		_, _ = fmt.Fprintf(stdout, "ok   %s\n", item.name)
	case errors.As(err, &known):
		_, _ = fmt.Fprintf(stdout, "WARN %s\n     %s\n", item.name, known)
	case errors.Is(err, readiness.ErrUnread):
		_, _ = fmt.Fprintf(stdout, "WARN %s\n     %s\n", item.name, err)
	case errors.Is(err, readiness.ErrUnsupported):
		_, _ = fmt.Fprintf(stdout, "skip %s\n     %s\n", item.name, err)
	default:
		_, _ = fmt.Fprintf(stdout, "FAIL %s\n     fix: %s\n", item.name, strings.TrimSpace(err.Error()))

		return true
	}

	return false
}

// doctorChecks returns the checks in the order of the report: the config, the folders and the database of a run, the programs, the runners, then the tokens and the projects.
// The checks that a run makes too stand in the order of the run. The runners come from the config folder, so a folder that does not load has none.
func doctorChecks(ctx context.Context, env map[string]string, doctor Doctor, registry config.Adapters, dir string) []check {
	cfg, problems := config.LoadFolder(dir, env, registry)

	checks := []check{configCheck(problems)}
	folders := folderChecks(cfg.Projects, env)
	checks = append(checks, folders...)
	checks = append(checks, stateChecks(ctx, env)...)
	checks = append(checks, toolChecks(ctx, env, doctor, requiredTools(cfg))...)
	checks = append(checks, scopeChecks(cfg, doctor.UserScope)...)

	for _, runner := range cfg.Runners {
		checks = append(checks, runnerChecks(ctx, doctor, cfg, runner)...)
	}

	// A run refuses a config with a problem, and a folder inside a source, before it reads a token.
	// The check of the tokens makes a temporary folder, so it must not run with one inside a source.
	if len(problems) == 0 && pass(folders) {
		checks = append(checks, check{tokensName, func() error { return doctor.Writers(ctx, cfg, env) }})
	}

	return append(checks, lastChecks(ctx, doctor, cfg)...)
}

// pass says whether no check of checks fails.
func pass(checks []check) bool {
	return !slices.ContainsFunc(checks, func(item check) bool { return item.run() != nil })
}

// lastChecks returns the readiness checks of the projects and the line that names what only a run checks.
func lastChecks(ctx context.Context, doctor Doctor, cfg config.Config) []check {
	var checks []check

	for _, finding := range doctor.Readiness(ctx, cfg) {
		checks = append(checks, check{finding.Name, func() error { return finding.Err }})
	}

	return append(checks, check{"checks that only a run makes", func() error { return checksOfARunOnly }})
}

// configCheck returns the check that the config loads.
func configCheck(problems config.Problems) check {
	return check{"config readable", func() error {
		if len(problems) == 0 {
			return nil
		}

		return fix(problems.Error() + " Fix the file, or create it.")
	}}
}

// stateChecks returns the checks of the address of the database, of the state folder, of the log file and of the database, in the order of a run.
func stateChecks(ctx context.Context, env map[string]string) []check {
	database, badAddress := config.DatabaseOf(env)
	state, badState := config.StateDir(env)

	checks := []check{
		{"database address", func() error { return badAddress }},
		{"state folder", func() error { return checkStateMode(state, badState) }},
	}

	if badState != nil {
		return checks
	}

	checks = append(checks, check{"log file", func() error { return flow.CheckLogFile(state) }})

	if badAddress != nil {
		return checks
	}

	return append(checks, databaseCheck(ctx, database, state))
}

// checkStateMode refuses a state folder that has no path, or whose mode or owner a run refuses.
func checkStateMode(state string, noPath error) error {
	if noPath != nil {
		return noPath
	}

	return config.CheckStateDir(state)
}

// databaseCheck returns the check of the database. It closes the connections that it opens.
func databaseCheck(ctx context.Context, database config.Database, state string) check {
	return check{databaseName, func() error {
		defer closeDatabase(database)

		return flow.CheckDatabase(ctx, database, state)
	}}
}

// scopeChecks returns one warning when agents.reap_leftovers is on and no systemd user scope starts, and nothing otherwise: a system with no such scope has no line to print.
func scopeChecks(cfg config.Config, start func() error) []check {
	if !cfg.Agents.ReapLeftovers {
		return nil
	}

	err := start()
	if err == nil {
		return nil
	}

	return []check{{"systemd user session: no scope starts", func() error {
		return warning("Agent steps, command steps and gates still run, but beehest stops only the process group of a step. A process that leaves the process group of its step with setsid can live on. " +
			"A command step with max_new_processes does not start. Cause: " + strings.TrimSpace(err.Error()))
	}}}
}

// runnerChecks returns the checks of the login of one runner.
func runnerChecks(ctx context.Context, doctor Doctor, cfg config.Config, runner model.Runner) []check {
	var checks []check

	if runner.ConfigDir != "" {
		checks = append(checks, configDirCheck(runner, doctor.ConfigDirFixes[runner.Agent]))
	}

	checks = append(checks, usageChecks(ctx, doctor.Logins[runner.Agent], cfg, runner)...)

	if runner.Keychain != "" {
		checks = append(checks, tokenCheck(ctx, doctor.TokenReadable, runner, doctor.TokenFixes[runner.Agent]))
	}

	return checks
}

func configDirCheck(runner model.Runner, fixText func(string) string) check {
	return check{"config_dir of " + runner.Name + " exists", func() error {
		if info, err := os.Stat(runner.ConfigDir); err == nil && info.IsDir() {
			return nil
		}

		if fixText == nil {
			return fix("Log in to the " + string(runner.Agent) + " CLI in " + runner.ConfigDir + ".")
		}

		return fix(fixText(runner.ConfigDir))
	}}
}

// usageChecks returns the check of the usage of one runner, or none. read is nil for an agent that reports no usage.
func usageChecks(ctx context.Context, read func(context.Context, model.Runner) model.Reading, cfg config.Config, runner model.Runner) []check {
	caps, name := cfg.Pools[runner.Agent], "usage limits of "+runner.Name

	switch {
	case read != nil && runner.ConfigDir != "":
		return []check{loginCheck(ctx, read, runner, caps)}
	case read != nil && len(caps) > 0:
		return []check{{name, func() error { return warned(pool.Warning(runner.Name, read(ctx, runner), caps)) }}}
	case read == nil && countsUsage(cfg, runner.Agent):
		return []check{{name, func() error { return warned(countedWarning(runner.Name)) }}}
	}

	return nil
}

// loginCheck fails when the usage of the runner cannot be read, and the reason of the reading is the fix. It warns when the login is at or over a limit.
func loginCheck(ctx context.Context, read func(context.Context, model.Runner) model.Reading, runner model.Runner, caps config.Pool) check {
	return check{"login of " + runner.Name + " has plan limits", func() error {
		reading := read(ctx, runner)
		if _, known := reading.Usage(); !known {
			return fix(reading.Reason())
		}

		return warned(pool.Warning(runner.Name, reading, caps))
	}}
}

func tokenCheck(ctx context.Context, readable func(context.Context, string) bool, runner model.Runner, fixText func(string) string) check {
	return check{"token of " + runner.Name + " readable", func() error {
		if readable(ctx, runner.Keychain) {
			return nil
		}

		if fixText == nil {
			return fix("Store the token of the " + string(runner.Agent) + " CLI in the Keychain entry " + runner.Keychain + ".")
		}

		return fix(fixText(runner.Keychain))
	}}
}

// requiredTools returns the programs that the projects of the config need, in the order of the report: git always, then each adapter tool once in name order.
func requiredTools(cfg config.Config) []string {
	needed := map[string]bool{}

	for _, project := range cfg.Projects {
		for _, tool := range project.Tools {
			needed[tool] = true
		}
	}

	delete(needed, model.ToolGit)

	return append([]string{model.ToolGit}, slices.Sorted(maps.Keys(needed))...)
}

// toolChecks returns the checks that each program is on the path and starts, and of the version of each program that has a version check and starts.
func toolChecks(ctx context.Context, env map[string]string, doctor Doctor, tools []string) []check {
	var checks []check

	started := map[string]bool{}

	for _, tool := range tools {
		err := checkStart(ctx, env, doctor, tool)
		started[tool] = err == nil
		checks = append(checks, check{tool + " on the path", func() error { return err }})
	}

	for _, tool := range tools {
		if versionCheck := doctor.ToolVersions[tool]; started[tool] && versionCheck != nil {
			checks = append(checks, check{tool + " version", func() error { return versionCheck(ctx) }})
		}
	}

	return checks
}

// checkStart returns nil when the program is on the path and starts, and the fix when it does not.
func checkStart(ctx context.Context, env map[string]string, doctor Doctor, tool string) error {
	path, err := proc.LookPath(tool, env["PATH"])
	if err != nil {
		return fix("Install " + tool + ".")
	}

	if err = doctor.Starts(ctx, path); err != nil {
		return fix(path + " does not run: " + strings.TrimSuffix(err.Error(), ".") + ". Repair or reinstall " + tool + ", or put another " + tool + " first on the PATH.")
	}

	return nil
}
