package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/store/beads"
)

type versionRunner struct{ stdout string }

func (r versionRunner) Run(context.Context, []string) model.CommandResult {
	return model.CommandResult{Stdout: r.stdout}
}

func TestSecurityRunner_StopsACallThatWaitsOnALockedKeychainAfterTenSeconds(t *testing.T) {
	t.Parallel()

	runner := newSecurityRunner()

	require.Equal(t, "security", runner.Binary)
	require.Equal(t, 10*time.Second, runner.Timeout)
}

func TestDoctor_AProgramRunsWhenItPrintsItsVersionInTime(t *testing.T) {
	t.Parallel()

	// The program of "no answer in time" ends well after 5 seconds, so only a limit that holds makes it fail.
	// The child of "ended well with a child" runs until the test removes the folder of the program. After 400 turns, about 20 seconds, it leaves
	// a file and ends, so that a check that waits for it fails.
	child := "n=0; " + exectest.LoopUntil(`[ ! -e "$0" ] || [ $((n=n+1)) -gt 400 ]`) + `; [ $n -gt 400 ] && touch "$0.outlived"`
	cases := map[string]struct {
		text  string
		limit time.Duration
		want  string
	}{
		"told not to track":             {text: "#!/bin/sh\n[ \"$DO_NOT_TRACK\" = 1 ] || { echo tracked; exit 1; }\n", limit: time.Minute},
		"good":                          {text: "#!/bin/sh\n[ \"$1\" = --version ] && echo 'gh version 2.0.0'\n", limit: time.Minute},
		"ended well with a child":       {text: "#!/bin/sh\n(" + child + ") &\n", limit: time.Minute},
		"error on stderr":               {text: "#!/bin/sh\necho 'no config' >&2; echo more >&2; exit 1\n", limit: time.Minute, want: "no config"},
		"error on stdout":               {text: "#!/bin/sh\necho 'no license'; exit 1\n", limit: time.Minute, want: "no license"},
		"error with no text":            {text: "#!/bin/sh\nexit 3\n", limit: time.Minute, want: "it ended with exit code 3"},
		"no answer in time":             {text: "#!/bin/sh\nexec sleep 5\n", limit: time.Second, want: "it gave no answer within 1s"},
		"not a program of this machine": {text: "\x00\x01\x02", limit: time.Minute, want: "exec format error"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "gh")
			require.NoError(t, exectest.Write(path, tc.text))

			err := startsWithin(tc.limit)(context.Background(), path)
			require.NoFileExists(t, path+".outlived", "the check waited for the child that the program left behind, and not only for the program")

			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), path)
		})
	}
}

func TestDoctor_AProgramThatPrintsMuchGivesACutLine(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "gh")
	require.NoError(t, exectest.Write(path, "#!/bin/sh\nhead -c 100000 /dev/zero | tr '\\0' x >&2; exit 1\n"))

	err := startsWithin(time.Minute)(context.Background(), path)

	require.EqualError(t, err, strings.Repeat("x", startOutputLimit))
}

func TestDoctor_AProgramHasTenSecondsToPrintItsVersion(t *testing.T) {
	t.Parallel()

	require.Equal(t, 10*time.Second, startLimit)
	require.NotNil(t, newDoctor(adapters{}, nil).Starts)
}

func TestDoctor_TheBdVersionCheckAcceptsANewBdAndRefusesAnOldOne(t *testing.T) {
	t.Parallel()

	newBd := newDoctor(newAdapters(versionRunner{stdout: "bd version 1.3.2 (abc)\n"}, nil, nil), nil).ToolVersions[beads.Tool]
	oldBd := newDoctor(newAdapters(versionRunner{stdout: "bd version 0.56.1 (abc)\n"}, nil, nil), nil).ToolVersions[beads.Tool]

	require.NoError(t, newBd(context.Background()))
	require.ErrorContains(t, oldBd(context.Background()), "found 0.56.1")
}

func TestDoctor_BdAndGhHaveAVersionCheck(t *testing.T) {
	t.Parallel()

	versions := newDoctor(newAdapters(nil, nil, nil), nil).ToolVersions

	require.Len(t, versions, 2)
	require.Contains(t, versions, beads.Tool)
	require.Contains(t, versions, forgegithub.Tool)
}

func TestDoctor_ATableWithNoAgentDeclaresEveryReaderEmptyNotMissing(t *testing.T) {
	t.Parallel()

	doctor := newDoctor(adapters{}, nil)

	require.NotNil(t, doctor.Logins)
	require.NotNil(t, doctor.ConfigDirFixes)
	require.NotNil(t, doctor.TokenFixes)
	require.Empty(t, doctor.Logins)
	require.Empty(t, doctor.ConfigDirFixes)
	require.Empty(t, doctor.TokenFixes)
}

func TestDoctor_TheLoginOfAClaudeRunnerIsReadThroughTheAdapter(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "absent")
	read := newDoctor(newAdapters(nil, nil, nil), nil).Logins[claude.Name]
	reading := read(context.Background(), model.Runner{Name: "a", Agent: claude.Name, ConfigDir: missing})

	_, known := reading.Usage()
	require.False(t, known)
	require.Contains(t, reading.Reason(), "does not exist")
}

func TestDoctor_TheLoginsAndTheFixesComeFromTheAgentsOfTheTable(t *testing.T) {
	t.Parallel()

	doctor := newDoctor(newAdapters(nil, nil, nil), nil)

	require.Len(t, doctor.Logins, 1, "the OpenCode agent reports no plan limits, so the doctor reads no login for it")
	require.NotContains(t, doctor.Logins, opencode.Name)
	require.Equal(t, "Log in to it: CLAUDE_CONFIG_DIR=/login claude", doctor.ConfigDirFixes[claude.Name]("/login"))
	require.Equal(t, "Run `claude setup-token`, then: security add-generic-password -s entry -a $USER -w", doctor.TokenFixes[claude.Name]("entry"))
	require.Nil(t, doctor.ConfigDirFixes[opencode.Name])
	require.Nil(t, doctor.TokenFixes[opencode.Name])
}

func TestDoctor_AnAgentEntryWithNoFixTextAddsNoFix(t *testing.T) {
	t.Parallel()

	table := newAdapters(nil, nil, nil)
	table.agents = map[model.Agent]agentAdapter{opencode.Name: {build: table.agents[claude.Name].build, reportsUsage: true}}
	doctor := newDoctor(table, nil)

	require.Empty(t, doctor.ConfigDirFixes)
	require.Empty(t, doctor.TokenFixes)
	require.Contains(t, doctor.Logins, opencode.Name)
}

// fakeSecurity puts a `security` script that prints the value for its entry on a PATH of its own.
func fakeSecurity(t *testing.T, body string) {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(dir, "security"), "#!/bin/sh\n"+body))
	t.Setenv("PATH", dir+":/usr/bin:/bin")
}

func TestDoctor_TokenReadableIsTrueOnlyForAnEntryThatHoldsAToken(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakeSecurity(t, "[ \"$1 $2 $3 $4\" = \"find-generic-password -s beehest-a -w\" ] && echo secret-token\n")

	readable := newDoctor(newAdapters(nil, nil, nil), proc.NewExecRunner("security", "")).TokenReadable

	require.True(t, readable(context.Background(), "beehest-a"))
	require.False(t, readable(context.Background(), "beehest-missing"))
}

func TestDoctor_TokenReadableIsFalseForAnEmptyTokenAndForAFailingSecurity(t *testing.T) { //nolint:paralleltest // t.Setenv changes PATH for the process
	fakeSecurity(t, "echo\n")

	readable := newDoctor(newAdapters(nil, nil, nil), proc.NewExecRunner("security", "")).TokenReadable
	require.False(t, readable(context.Background(), "beehest-a"))

	fakeSecurity(t, "echo secret >&2\nexit 44\n")
	require.False(t, readable(context.Background(), "beehest-a"))
}

func TestBuildInfo_TheDoctorReadsALoginThroughTheClaudeCLIOnThePathOfTheCallerEnvironment(t *testing.T) {
	t.Parallel()

	tools := t.TempDir()
	require.NoError(t, exectest.Write(filepath.Join(tools, "claude"), "#!/bin/sh\necho fake-claude-ran >&2\nexit 7\n"))
	writeBwrapTo(t, tools)

	info := buildInfo(map[string]string{"PATH": tools, "HOME": t.TempDir()}, "dev", cli.Flow{})
	reading := info.Doctor.Logins[claude.Name](t.Context(), model.Runner{Name: "a", Agent: claude.Name, ConfigDir: t.TempDir()})

	require.Equal(t, "claude exited 7: fake-claude-ran", reading.Reason())
}

func TestBuildInfo_PassesTheStepModulesOfTheBinaryToTheCheckAndTheRun(t *testing.T) {
	t.Parallel()

	info := buildInfo(map[string]string{}, "dev", cli.Flow{})

	var names []string
	for _, module := range info.Modules {
		names = append(names, module.Name)
	}

	assert.Equal(t, []string{flow.StepModule().Name, mutation.StepModule().Name}, names)
}
