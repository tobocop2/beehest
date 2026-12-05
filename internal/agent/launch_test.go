package agent_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/exectest"
)

// launchScript records, for one run, what it sees of the launch: the arguments, the run folder, its mode, the content of one file and one variable.
const launchScript = `#!/bin/sh
here=$(dirname "$0")
echo "$*" > "$here/args"
cat > /dev/null
echo "$STUB_DIR" > "$here/dir"
ls -ld "$STUB_DIR" | cut -c1-10 > "$here/mode"
cat "$STUB_DIR/conf/hooks.json" > "$here/seen"
echo "$STUB_VALUE" > "$here/value"
echo "$CLAUDE_CONFIG_DIR" > "$here/login"
`

// launchAdapter is an adapter whose guard and sandbox return the launch in the field.
type launchAdapter struct {
	agent.Adapter
	launch func(runDir string) agent.Launch
	resume bool
	seed   []string
	carry  func(shared string, files map[string]string) (map[string]string, string)
}

func (a launchAdapter) Profile() agent.Profile {
	p := a.Adapter.Profile()
	p.Resume, p.ResumeLast = func(id string) []string { return []string{"resume", id, "-"} }, a.resume
	p.Seed, p.CarryLogin = a.seed, a.carry

	return p
}

func (a launchAdapter) Guard(_, runDir string, _, _ []string) agent.Launch { return a.launch(runDir) }

func (a launchAdapter) Sandbox(_ agent.SandboxPlan, _, runDir string, _, _ []string) agent.Launch {
	return a.launch(runDir)
}

func stubLaunch(runDir string) agent.Launch {
	return agent.Launch{
		Args:  []string{"--conf", filepath.Join(runDir, "conf", "hooks.json")},
		Env:   map[string]string{"STUB_DIR": runDir, "STUB_VALUE": "from-launch", "CLAUDE_CONFIG_DIR": "/other/login"},
		Files: map[string]string{"conf/hooks.json": "hook-content"},
	}
}

func launchFixture(t *testing.T, adapter agent.Adapter) (*fixture, string) {
	t.Helper()

	f := newFixture(t, "claude", claude.Name, "")
	require.NoError(t, exectest.Write(filepath.Join(f.records, "claude"), launchScript))

	f.spec.Adapter = adapter
	f.spec.Guard = "beehest check command"
	f.spec.Log = &bytes.Buffer{}

	return f, f.records
}

func TestRunner_ALaunchWritesItsFilesInAPrivateFolderThatIsGoneAfterTheRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, records := launchFixture(t, launchAdapter{Adapter: claude.New(nil), launch: stubLaunch})

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)

	dir := record(t, records, "dir")
	assert.Equal(t, "hook-content", record(t, records, "seen"), "the file was in the run folder while the CLI ran")
	assert.Equal(t, "drwx------", record(t, records, "mode"))
	assert.Contains(t, record(t, records, "args"), "--conf "+filepath.Join(dir, "conf", "hooks.json"))

	_, err := os.Stat(dir)
	assert.ErrorIs(t, err, os.ErrNotExist, "the run folder is removed when the run ends")
}

func TestRunner_ALaunchWhoseMarkerIsMissingAtTheEndOfTheRunIsFlagged(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for marker, missing := range map[string]bool{"conf/hooks.json": false, "conf/never-written": true, "../outside": true, "": false} {
		adapter := launchAdapter{Adapter: claude.New(nil), launch: func(runDir string) agent.Launch {
			launch := stubLaunch(runDir)
			launch.Loaded = marker

			return launch
		}}
		f, _ := launchFixture(t, adapter)

		got := agent.Runner{}.Run(context.Background(), f.spec)

		require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
		assert.Equal(t, missing, got.GuardMissing, marker)
	}
}

func TestRunner_ALaunchWhoseMarkerComesAfterACallPassesThatOnToTheResult(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for _, onCall := range []bool{false, true} {
		adapter := launchAdapter{Adapter: claude.New(nil), launch: func(runDir string) agent.Launch {
			launch := stubLaunch(runDir)
			launch.Loaded, launch.LoadedOnCall = "conf/never-written", onCall

			return launch
		}}
		f, _ := launchFixture(t, adapter)

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.True(t, got.GuardMissing)
		assert.Equal(t, onCall, got.GuardNeedsCall)
	}
}

// ranged is an adapter whose profile supports the versions from 3.0.0 up to but not including 4.0.0, and needs a POSIX shell for a guard.
type ranged struct{ agent.Adapter }

func (a ranged) Profile() agent.Profile {
	profile := a.Adapter.Profile()
	profile.SupportedFrom = "3.0.0"
	profile.SupportedBefore = "4.0.0"
	profile.GuardPosixOnly = true

	return profile
}

func TestRunner_ARunNeedsAVersionInTheSupportedRangeWithOrWithoutAGuard(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	versions := map[string]agent.Outcome{
		"2.9.9": agent.OutcomeNotStarted, "3.0.0": agent.OutcomeExited, "3.0.1": agent.OutcomeExited,
		"3.99.99": agent.OutcomeExited, "4.0.0": agent.OutcomeNotStarted, "4.0.1": agent.OutcomeNotStarted,
	}

	for _, guard := range []string{"", "beehest check command"} {
		for version, outcome := range versions {
			f := newFixture(t, "claude", claude.Name, "")
			f.spec.Adapter, f.spec.Guard = ranged{f.spec.Adapter}, guard

			got := agent.Runner{Version: seen("cli " + version)}.Run(context.Background(), f.spec)

			assert.Equal(t, outcome, got.Outcome, version+" guard="+guard+": "+got.Note)

			if outcome == agent.OutcomeNotStarted {
				assert.Contains(t, got.Note, "It supports 3.0.0 up to but not including 4.0.0", version)
			}
		}
	}
}

func TestRunner_ARunWithAnUnreadableVersionDoesNotStartWhenTheProfileHasARange(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	failing := func(context.Context, []string, []string) (string, error) { return "", errors.New("no such file") }

	for name, reader := range map[string]func(context.Context, []string, []string) (string, error){"no number": seen("cli next"), "no output": failing} {
		f := newFixture(t, "claude", claude.Name, "")
		f.spec.Adapter = ranged{f.spec.Adapter}

		got := agent.Runner{Version: reader}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome, name)
		assert.Contains(t, got.Note, "3.0.0 up to but not including 4.0.0", name)
	}
}

func TestRunner_ARunWithNoSupportedRangeAndNoSandboxNeverReadsTheVersion(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")

	reader := func(context.Context, []string, []string) (string, error) { return "", errors.New("must not run") }

	got := agent.Runner{Version: reader}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
}

func TestRunner_AGuardedRunWhoseHookNeedsPOSIXDoesNotStartOnWindows(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f := newFixture(t, "claude", claude.Name, "")
	f.spec.Adapter, f.spec.Guard = ranged{f.spec.Adapter}, "beehest check command"

	got := agent.Runner{OS: "windows", Version: seen("cli 3.0.0")}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "does not start on Windows")
}

func TestRunner_ALaunchEnvIsAddedButNeverReplacesTheLogin(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, records := launchFixture(t, launchAdapter{Adapter: claude.New(nil), launch: stubLaunch})

	agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, "from-launch", record(t, records, "value"))
	assert.Equal(t, f.config, record(t, records, "login"), "a launch cannot point the CLI at another login")
}

func TestRunner_AResumeSubcommandComesAfterEveryOtherArgument(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, records := launchFixture(t, launchAdapter{Adapter: claude.New(nil), launch: stubLaunch, resume: true})
	f.spec.Model, f.spec.Resume = "opus", "sess-1"

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.True(t, strings.HasSuffix(record(t, records, "args"), " resume sess-1 -"), record(t, records, "args"))
	assert.Contains(t, record(t, records, "args"), "--model opus --conf")
}

func TestRunner_ALaunchFileThatCannotBeWrittenDoesNotStartTheCLI(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	cases := map[string]map[string]string{
		"a_folder_that_is_a_file": {"a": "x", "a/b": "y"},
		"a_file_that_is_a_folder": {"z/f": "x", "z/f/..": "y"},
	}

	for name, files := range cases {
		adapter := launchAdapter{Adapter: claude.New(nil), launch: func(string) agent.Launch { return agent.Launch{Files: files} }}
		f, records := launchFixture(t, adapter)

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome, name)
		assert.Contains(t, got.Note, "launch file", name)
		assert.NoFileExists(t, filepath.Join(records, "args"), name)
	}
}

func TestRunner_ARunFolderThatCannotBeMadeDoesNotStartTheCLI(t *testing.T) {
	f, records := launchFixture(t, launchAdapter{Adapter: claude.New(nil), launch: stubLaunch})
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "cannot make the run folder")
	assert.NoFileExists(t, filepath.Join(records, "args"))
}

// foldersOf returns a launch function that gives files to the run, and the function that lists the run folders it was given.
func foldersOf(files map[string]string) (func(string) agent.Launch, func() []string) {
	var seen []string

	launch := func(runDir string) agent.Launch {
		seen = append(seen, runDir)

		return agent.Launch{Files: files}
	}

	return launch, func() []string { return seen }
}

func TestRunner_TheRunFolderIsGoneAfterARefusalThatCameAfterItWasMade(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, files := range map[string]map[string]string{
		"a_path_outside_the_folder": {"../escape": "x"},
		"a_file_that_cannot_exist":  {"a": "x", "a/b": "y"},
	} {
		launch, folders := foldersOf(files)
		f, _ := launchFixture(t, launchAdapter{Adapter: claude.New(nil), launch: launch})

		got := agent.Runner{}.Run(context.Background(), f.spec)

		require.Equal(t, agent.OutcomeNotStarted, got.Outcome, name)
		require.Len(t, folders(), 1, name)
		assert.NoDirExists(t, folders()[0], name)
	}
}

func TestRunner_TheRunFolderIsGoneAfterACancelledRun(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	launch, folders := foldersOf(map[string]string{"conf/hooks.json": "x"})
	f := newFixture(t, "claude", claude.Name, "holdgrand")
	f.spec.Adapter, f.spec.Guard, f.spec.Log = launchAdapter{Adapter: claude.New(nil), launch: launch}, "beehest check command", &bytes.Buffer{}

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		for !fileExists(filepath.Join(f.records, "grandchild")) {
			time.Sleep(20 * time.Millisecond)
		}

		cancel()
	}()

	got := agent.Runner{}.Run(ctx, f.spec)

	require.Equal(t, agent.OutcomeCancelled, got.Outcome)
	require.Len(t, folders(), 1)
	assert.NoDirExists(t, folders()[0])
}

func TestRunner_ALaunchFileOutsideTheRunFolderDoesNotStartTheCLI(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for _, path := range []string{"../escape", "/abs/path", "a/../../b", ""} {
		adapter := launchAdapter{Adapter: claude.New(nil), launch: func(string) agent.Launch {
			return agent.Launch{Files: map[string]string{path: "x"}}
		}}
		f, records := launchFixture(t, adapter)

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome, path)
		assert.Contains(t, got.Note, "outside its run folder", path)
		assert.NoFileExists(t, filepath.Join(records, "args"), path)
	}
}

// loginScript records, for one run, the login folder that the CLI got, the files in it and the mode of one of them.
const loginScript = `#!/bin/sh
here=$(dirname "$0")
cat > /dev/null
echo "$CLAUDE_CONFIG_DIR" > "$here/login"
ls "$CLAUDE_CONFIG_DIR/.cfg" > "$here/listing"
cat "$CLAUDE_CONFIG_DIR/.cfg/settings.json" > "$here/settings"
cat "$CLAUDE_CONFIG_DIR/.cfg/seeded.json" > "$here/seeded"
ls -l "$CLAUDE_CONFIG_DIR/.cfg/settings.json" | cut -c1-10 > "$here/mode"
`

// loginFixture is a fixture whose runner holds a login file, a file that the profile does not seed and a settings file of the owner, in the config folder .cfg.
func loginFixture(t *testing.T, launch func(runDir string) agent.Launch) (*fixture, string) {
	t.Helper()

	return carryingFixture(t, launch, nil)
}

// carryingFixture is a loginFixture whose profile has the given CarryLogin.
func carryingFixture(t *testing.T, launch func(runDir string) agent.Launch, carry func(string, map[string]string) (map[string]string, string)) (*fixture, string) {
	t.Helper()

	f, records := launchFixture(t, launchAdapter{Adapter: claude.New(nil), launch: launch, carry: carry, seed: []string{".cfg/seeded.json", ".cfg/absent.json"}})
	require.NoError(t, exectest.Write(filepath.Join(records, "claude"), loginScript))
	require.NoError(t, os.MkdirAll(filepath.Join(f.config, ".cfg"), 0o700))

	for name, text := range map[string]string{"seeded.json": "login-text", "other.json": "not-seeded", "settings.json": "owner-settings"} {
		require.NoError(t, os.WriteFile(filepath.Join(f.config, ".cfg", name), []byte(text), 0o600))
	}

	return f, records
}

func TestRunner_ALaunchWithLoginFilesGivesTheCliAPrivateConfigFolderWithTheSeedAndTheLaunchFiles(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, records := loginFixture(t, func(string) agent.Launch {
		return agent.Launch{LoginFiles: map[string]string{".cfg/settings.json": "hook-settings"}}
	})

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.NotEqual(t, f.config, record(t, records, "login"), "the CLI got a folder of its own")
	assert.Equal(t, "login-text", record(t, records, "seeded"), "a file of the profile seed is copied")
	assert.Equal(t, "hook-settings", record(t, records, "settings"), "the settings file of the launch wins over the settings file of the owner")
	assert.Equal(t, "seeded.json\nsettings.json", record(t, records, "listing"), "a file that the profile does not seed is not copied, and a seed file that does not exist is skipped")
	assert.Equal(t, "-rw-------", record(t, records, "mode"))

	owner, err := os.ReadFile(filepath.Join(f.config, ".cfg", "settings.json"))
	require.NoError(t, err)
	assert.Equal(t, "owner-settings", string(owner), "the config folder of the runner is not changed")
	assert.NoDirExists(t, record(t, records, "login"), "the private folder is removed with the run folder")
}

func TestRunner_ALaunchWithLoginFilesAndARunnerWithNoConfigFolderStillGetsThePrivateFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, records := loginFixture(t, func(string) agent.Launch {
		return agent.Launch{LoginFiles: map[string]string{".cfg/settings.json": "hook-settings"}}
	})
	f.spec.Runner.ConfigDir = ""

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.NotEmpty(t, record(t, records, "login"), "the hook needs a folder that the CLI reads, so the launch sets one")
	assert.Equal(t, "login-text", record(t, records, "seeded"), "the login is copied from the resolved config folder of the spec")
	assert.Equal(t, "hook-settings", record(t, records, "settings"))
}

func TestRunner_ALaunchWithLoginFilesOutsideTheLoginFolderOrASeedThatCannotBeReadDoesNotStartTheCLI(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, tc := range map[string]struct {
		files   map[string]string
		seedDir bool
		want    string
	}{
		"escaping_path":   {files: map[string]string{"../escape": "x"}, want: "outside its run folder"},
		"unreadable_seed": {files: map[string]string{".cfg/settings.json": "x"}, seedDir: true, want: "copy .cfg/seeded.json of the login folder of the runner"},
	} {
		f, records := loginFixture(t, func(string) agent.Launch { return agent.Launch{LoginFiles: tc.files} })

		if tc.seedDir {
			require.NoError(t, os.Remove(filepath.Join(f.config, ".cfg", "seeded.json")), name)
			require.NoError(t, os.Mkdir(filepath.Join(f.config, ".cfg", "seeded.json"), 0o700), name)
		}

		got := agent.Runner{}.Run(context.Background(), f.spec)

		assert.Equal(t, agent.OutcomeNotStarted, got.Outcome, name)
		assert.Contains(t, got.Note, tc.want, name)
		assert.NoFileExists(t, filepath.Join(records, "login"), name+": the CLI never started")
	}
}

func TestRunner_ALaunchWithNoLoginFilesKeepsTheConfigFolderOfTheRunner(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, records := loginFixture(t, func(string) agent.Launch { return agent.Launch{} })

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, f.config, record(t, records, "login"))
	assert.Equal(t, "owner-settings", record(t, records, "settings"), "no private folder: the CLI reads the owner file")
}

// carryFixture is a loginFixture whose profile carries from the config folder of the runner: it records the folder that it gets and answers with files and a reason.
func carryFixture(t *testing.T, launch agent.Launch, files map[string]string, problem string) (*fixture, string, *string) {
	t.Helper()

	given := new(string)
	f, records := carryingFixture(t, func(string) agent.Launch { return launch }, func(shared string, _ map[string]string) (map[string]string, string) {
		*given = shared

		return files, problem
	})

	return f, records, given
}

func TestRunner_AProfileThatCarriesFromTheLoginFolderChangesTheFilesThatTheLaunchWrites(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, records, given := carryFixture(t, agent.Launch{LoginFiles: map[string]string{".cfg/settings.json": "hook-settings"}}, map[string]string{".cfg/settings.json": "carried-settings"}, "")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Equal(t, f.config, *given, "the profile reads the config folder of the runner")
	assert.Equal(t, "carried-settings", record(t, records, "settings"))
}

func TestRunner_AProfileThatCannotCarryFromTheLoginFolderDoesNotStartTheCLI(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, records, _ := carryFixture(t, agent.Launch{LoginFiles: map[string]string{".cfg/settings.json": "hook-settings"}}, nil, "the owner file is not readable")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	assert.Equal(t, agent.OutcomeNotStarted, got.Outcome)
	assert.Contains(t, got.Note, "the owner file is not readable")
	assert.NoFileExists(t, filepath.Join(records, "login"), "the CLI never started")
}

func TestRunner_ALaunchWithNoLoginFilesCarriesNothingFromTheLoginFolder(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	f, records, given := carryFixture(t, agent.Launch{}, nil, "never asked")

	got := agent.Runner{}.Run(context.Background(), f.spec)

	require.Equal(t, agent.OutcomeExited, got.Outcome, got.Note)
	assert.Empty(t, *given, "the profile is not asked")
	assert.Equal(t, "owner-settings", record(t, records, "settings"))
}

// ledgerFixture is a fixture whose launch names a ledger in the run folder with the text that a hook left.
func ledgerFixture(t *testing.T, ledger, text string) *fixture {
	t.Helper()

	f, _ := launchFixture(t, launchAdapter{Adapter: claude.New(nil), launch: func(runDir string) agent.Launch {
		if text != "" {
			require.NoError(t, os.WriteFile(filepath.Join(runDir, "ledger-file"), []byte(text), 0o600))
		}

		return agent.Launch{Ledger: ledger}
	}})

	return f
}

func TestRunner_ALaunchWhoseLedgerHoldsMoreStartsThanDecisionsReportsThemAsDroppedHooks(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	for name, tc := range map[string]struct {
		ledger, text string
		dropped      int
		missing      bool
	}{
		"every_start_decided": {ledger: "ledger-file", text: "start\ndecided\nstart\ndecided\n"},
		"one_start_only":      {ledger: "ledger-file", text: "start\ndecided\nstart\n", dropped: 1},
		"two_starts_only":     {ledger: "ledger-file", text: "start\nstart\ndecided\nstart\n", dropped: 2},
		"more_decided":        {ledger: "ledger-file", text: "decided\n"},
		"no_ledger_file":      {ledger: "ledger-file", missing: true},
		"ledger_is_a_folder":  {ledger: ".", dropped: 0},
		"a_path_outside":      {ledger: "../outside", missing: true},
		"no_ledger":           {ledger: ""},
	} {
		f := ledgerFixture(t, tc.ledger, tc.text)

		got := agent.Runner{}.Run(context.Background(), f.spec)

		require.Equal(t, agent.OutcomeExited, got.Outcome, name+got.Note)
		assert.Equal(t, tc.dropped, got.DroppedHooks, name)
		assert.Equal(t, tc.missing, got.GuardMissing, name+": the ledger is the proof of the load")
	}
}
