package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/credential"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/proc/gitexec/reach"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
)

const (
	writerToken = "writer-token-value"
	// testPath holds git and env on every machine that runs the tests.
	testPath = "/usr/bin:/bin"
)

// loosen gives the token file of the home folder the mode 0644, which the loader refuses.
func loosen(t *testing.T, home string) {
	t.Helper()

	require.NoError(t, os.Chmod(filepath.Join(home, ".config", "beehest", "credentials", "writer.token"), 0o644)) //nolint:gosec // the test makes a loose file, which the loader refuses
}

// writerHome makes a home folder with the writer token file and returns the options of an engine that runs with it and the config of a project that names the file.
func writerHome(t *testing.T) (config.Config, flow.Options) {
	t.Helper()

	home := evaluated(t, t.TempDir())
	folder := filepath.Join(home, ".config", "beehest", "credentials")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, exectest.ChmodFolder(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "writer.token"), []byte(writerToken+"\n"), 0o600))

	// The project has no forge to ask whether the token can change CI, so the owner states it.
	project := model.Project{Name: "p", Repo: "o/r", Credentials: map[model.Role]model.Credential{model.RoleWriter: {File: "~/.config/beehest/credentials/writer.token", CILocked: true}}}
	opts := flow.Options{StateDir: evaluated(t, t.TempDir()), Env: map[string]string{"HOME": home, "PATH": testPath}}

	return config.Config{Projects: map[string]config.Project{"p": {Project: project}}}, opts
}

func TestWritersStart_ReadsTheWriterTokenOnceAndMakesAnEmptyGhConfigFolder(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	roles := &writers{}

	require.NoError(t, roles.start(t.Context(), cfg, opts))

	role, found := roles.of("p")
	require.True(t, found)
	assert.Equal(t, writerToken, role.token)
	assert.Equal(t, filepath.Join(opts.StateDir, "roles", "p", "gh"), role.configDir)
	assert.NoDirExists(t, filepath.Join(opts.StateDir, "roles", "q"))

	entries, err := os.ReadDir(role.configDir)
	require.NoError(t, err)
	assert.Empty(t, entries)

	require.NoError(t, os.WriteFile(filepath.Join(role.configDir, "hosts.yml"), []byte("x"), 0o600))
	require.NoError(t, roles.start(t.Context(), cfg, opts))
	entries, err = os.ReadDir(role.configDir)
	require.NoError(t, err)
	assert.Empty(t, entries, "a new start empties the folder that a call filled")
}

func TestWritersStart_AProjectWithNoCredentialsLoadsNothingAndNeedsNoProbe(t *testing.T) {
	t.Parallel()

	roles := &writers{}

	require.NoError(t, roles.start(t.Context(), config.Config{Projects: map[string]config.Project{"p": {}}}, flow.Options{Env: map[string]string{"GH_TOKEN": "x"}}))

	_, found := roles.of("p")
	assert.False(t, found)

	var none *writers

	_, found = none.of("p")
	assert.False(t, found, "a table that holds no writers holds no role")
}

func TestWritersStart_ARefusedCredentialStopsTheStartAndNamesTheProject(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	loosen(t, opts.Env["HOME"])

	err := (&writers{}).start(t.Context(), cfg, opts)

	require.ErrorContains(t, err, "project p: the writer credential")
	require.ErrorContains(t, err, "want 600")
}

func TestAdaptersStarted_ARefusedCredentialCarriesTheStopOnlyWhenTheStartWasStopped(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	loosen(t, opts.Env["HOME"])

	stopped, stop := context.WithCancel(t.Context())
	stop()

	_, err := adapters{writers: &writers{}}.started(t.Context(), cfg, opts)
	require.ErrorContains(t, err, "project p: the writer credential")
	require.NotErrorIs(t, err, flow.ErrStartStopped)

	_, err = adapters{writers: &writers{}}.started(stopped, cfg, opts)
	assert.ErrorIs(t, err, flow.ErrStartStopped)
}

func TestWritersStart_AStateFolderThatCannotHoldTheConfigFolderStopsTheStart(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	opts.StateDir = filepath.Join(opts.StateDir, "file")
	require.NoError(t, os.WriteFile(opts.StateDir, []byte("x"), 0o600))

	require.ErrorContains(t, (&writers{}).start(t.Context(), cfg, opts), "project p: make the gh config folder")
}

func TestWritersStart_TheProbeRefusesToStartWhenAnAllowedNameHoldsTheWriterToken(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	opts.Env["TMPDIR"] = "/tmp/" + writerToken

	err := (&writers{}).start(t.Context(), cfg, opts)

	require.ErrorContains(t, err, "holds a credential in TMPDIR")
}

func TestProbe_AChildThatTheEngineStartsDoesNotGetATokenThatThePlantedEnvironmentHolds(t *testing.T) {
	t.Parallel()

	planted := map[string]string{ //nolint:gosec // G101: the values are planted test strings, not credentials
		"PATH": testPath, "GH_TOKEN": "planted-gh-token", "GITHUB_TOKEN": "planted-github-token", "GITLAB_TOKEN": "planted-gitlab-token",
		"GH_ENTERPRISE_TOKEN": "planted-enterprise", "CI_JOB_TOKEN": "planted-ci", "SSH_AUTH_SOCK": "/planted/agent.sock",
	}

	child := exec.CommandContext(t.Context(), "env")
	child.Env = agent.LoginEnv(planted, agent.Profile{}, "")

	out, err := child.Output()

	require.NoError(t, err)
	assert.Contains(t, string(out), "PATH=", "the child runs and prints its environment")
	assert.NotContains(t, string(out), "planted")
	assert.NotContains(t, string(out), "TOKEN")
	assert.NotContains(t, string(out), "SSH_AUTH_SOCK")
}

func TestWriters_AProjectWithNoCredentialsRunsGhWithTheLoginOfTheOwnerAndOneWithUnloadedCredentialsFails(t *testing.T) {
	t.Parallel()

	roles := &writers{}

	runner, err := roles.runner(model.Project{Name: "p"})
	require.NoError(t, err)
	assert.Nil(t, runner.Only, "the owner login keeps the environment of the process")

	_, err = roles.runner(model.Project{Name: "p", Credentials: map[model.Role]model.Credential{model.RoleWriter: {File: "f"}}})
	require.ErrorIs(t, err, reach.ErrNotLoaded)
	require.ErrorContains(t, err, "project p")
	require.ErrorContains(t, err, "Only a running engine loads them, so this command cannot use them")
}

func TestWriters_TheGhRunnerOfAProjectWithCredentialsGetsOnlyItsRoleEnvironment(t *testing.T) {
	t.Setenv("GH_TOKEN", "owner-token")

	cfg, opts := writerHome(t)
	roles := &writers{}
	require.NoError(t, roles.start(t.Context(), cfg, opts))

	runner, err := roles.runner(cfg.Projects["p"].Project)
	require.NoError(t, err)

	runner.Binary = "env"
	done := runner.Run(t.Context(), nil)

	assert.Contains(t, done.Stdout, "GH_TOKEN="+writerToken+"\n")
	assert.Contains(t, done.Stdout, "GH_CONFIG_DIR="+filepath.Join(opts.StateDir, "roles", "p", "gh")+"\n")
	assert.Contains(t, done.Stdout, "GH_PROMPT_DISABLED=1\n")
	assert.NotContains(t, done.Stdout, "owner-token")
}

func TestAdapters_TheForgeAndTheTrackerOfAProjectWithUnloadedCredentialsFailClosed(t *testing.T) {
	t.Parallel()

	project := model.Project{Name: "p", Repo: "o/r", Forge: forgegithub.Name, Tracker: storegithub.Tracker, Credentials: map[model.Role]model.Credential{model.RoleWriter: {File: "f"}}}
	table := newAdapters(nil, nil, nil)

	_, err := table.forge(project)
	require.ErrorIs(t, err, reach.ErrNotLoaded)

	_, err = table.tracker(t.Context(), project)
	require.ErrorIs(t, err, reach.ErrNotLoaded)
}

func TestNewEngine_ARefusedCredentialStopsTheEngineBeforeItStarts(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	loosen(t, opts.Env["HOME"])

	_, err := newEngine(t.Context(), cfg, opts)
	require.ErrorContains(t, err, "project p: the writer credential")

	_, err = newEngineOn(t.Context(), cfg, opts, nil, newAdapters(nil, nil, opts.Env))
	require.ErrorContains(t, err, "project p: the writer credential")
}

// pushAsTheWriter pushes the head of the rig, with the owner credentials in the environment of the test, and checks that git ran the push as the writer only.
func pushAsTheWriter(t *testing.T, rig pushRig) {
	t.Helper()

	seen := filepath.Join(t.TempDir(), "hook-env")
	hook := "#!/bin/sh\nprintf '%s|%s|%s|%s|%s\\n' \"${GIT_CONFIG_GLOBAL:-unset}\" \"${GH_TOKEN:-unset}\" \"${GITHUB_TOKEN:-unset}\" \"${SSH_AUTH_SOCK:-unset}\" \"${BEEHEST_FORGE_TOKEN:-unset}\" >> " + seen + "\nexit 0\n"
	require.NoError(t, exectest.Write(filepath.Join(rig.remote, "hooks", "pre-receive"), hook))

	require.NoError(t, pushing(rig.pulls).Push(t.Context(), "p", pushItem, pushItem, rig.head, ""))

	got, err := os.ReadFile(seen) //nolint:gosec // a path of this test
	require.NoError(t, err)
	assert.Equal(t, "/dev/null|unset|unset|unset|"+writerToken, strings.TrimSpace(string(got)))
	assert.Equal(t, rig.head, rig.remoteHead(t))
}

func TestPulls_PushOfAProjectWithCredentialsRunsGitAsTheWriterAndNoCredentialOfTheOwnerReachesIt(t *testing.T) {
	t.Setenv("GH_TOKEN", "owner-token")
	t.Setenv("GITHUB_TOKEN", "owner-github-token")
	t.Setenv("SSH_AUTH_SOCK", "/owner/agent.sock")

	pushAsTheWriter(t, credentialRig(t))
}

func TestPulls_PushOfAProjectWithASourceAndNoForgeRunsGitAsTheWriter(t *testing.T) {
	t.Setenv("GH_TOKEN", "owner-token")
	t.Setenv("GITHUB_TOKEN", "owner-github-token")
	t.Setenv("SSH_AUTH_SOCK", "/owner/agent.sock")

	rig := credentialRig(t)
	// The project reads no forge: the push goes to the source, and the writer runs it as for a project with a forge.
	rig.pulls.forge = func(model.Project) (forge.Forge, error) { return nil, forge.ErrNoForge }

	pushAsTheWriter(t, rig)
}

func TestWritersStart_ASourceOfAProjectWithCredentialsMustBeAnHTTPSAddress(t *testing.T) {
	t.Parallel()

	for source, accepted := range map[string]bool{
		"https://github.com/o/r.git": true, "": true,
		"git@github.com:o/r.git": false, "ssh://git@github.com/o/r.git": false, "git+ssh://github.com/o/r.git": false, "ssh+git://h/o/r": false,
		"host:path": false, "h.com:o/r.git": false, "git://github.com/o/r.git": false, "http://github.com/o/r.git": false,
		"file:///srv/repo": false, "/srv/repo": false, "./repo": false,
	} {
		cfg, opts := writerHome(t)
		project := cfg.Projects["p"]
		project.Source = source
		cfg.Projects["p"] = project

		err := (&writers{}).start(t.Context(), cfg, opts)

		if accepted {
			require.NoError(t, err, source)
		} else {
			require.ErrorContains(t, err, "project p: the writer credential is a token for https", source)
		}
	}
}

func TestWorktrees_AGitCallToTheRemoteRunsAsTheWriterOnlyForAProjectWithCredentialsAndAnHTTPSAddress(t *testing.T) {
	t.Parallel()

	chosen := 0
	owner := func(string) proc.Runner {
		chosen++

		return (&fakeGit{}).runner("")
	}
	loaded := &writers{byProject: map[string]writerRole{"p": {token: writerToken}}, env: map[string]string{"PATH": testPath, "HOME": "/owner"}}
	trees := worktrees{remote: owner, roles: loaded}

	_ = clonesOf(trees).Reach("p", "/clone", "https://github.com/o/r.git")
	assert.Zero(t, chosen, "a project with credentials reaches its remote through the writer runner, never the runner of the owner")

	out := clonesOf(trees).Reach("p", "/clone", "git@github.com:o/r.git").Run(t.Context(), []string{"fetch"})
	assert.Equal(t, 1, out.ExitCode, "a remote that is not https is refused for the writer")
	assert.Contains(t, out.Stderr, "project p: the writer credential is a token for https")
	assert.Zero(t, chosen, "a refused call never falls back to the runner of the owner")

	_ = clonesOf(trees).Reach("q", "/clone", "https://github.com/o/r.git")
	assert.Equal(t, 1, chosen, "a project with no credentials keeps the runner of the owner")

	_ = clonesOf(worktrees{remote: owner}).Reach("p", "/clone", "/srv/repo")
	assert.Equal(t, 2, chosen, "a table with no writers keeps the runner of the owner for a project with no credentials")
}

func TestWorktrees_AClientThatHoldsNoWriterRefusesTheRemoteCallOfAProjectWithCredentials(t *testing.T) {
	t.Parallel()

	cfg, _ := writerHome(t)
	project := cfg.Projects["p"]
	project.Source = "https://github.com/o/r.git"
	cfg.Projects["p"] = project

	deps := releaseDeps(cfg, flow.Options{StateDir: t.TempDir()}, newAdapters(nil, nil, nil))
	engine, ok := deps.Trees.(engineTrees)
	require.True(t, ok)
	trees := engine.worktrees

	_, err := clonesOf(trees).Heads(t.Context(), "p")
	require.ErrorContains(t, err, "the credentials of the project are not loaded")
}

func TestWorktrees_TheCloneOfAProjectWithCredentialsRunsThroughTheWriterRunnerAndNeverTheOwnerRunner(t *testing.T) {
	t.Parallel()

	rig := newPushRig(t)
	trees := rig.pulls.trees
	trees.roles = &writers{byProject: map[string]writerRole{"p": {token: writerToken}}, env: map[string]string{"PATH": testPath}}
	trees.remote = func(string) proc.Runner { panic("the clone used the runner of the owner") }

	project := rig.pulls.projects["p"]
	project.Source = "https://nothing.test/o/r.git" // the reserved .test domain never resolves, so git fails and no network is reached
	require.NoError(t, os.MkdirAll(trees.repos, 0o700))

	err := clonesOf(trees).Clone(t.Context(), project, filepath.Join(t.TempDir(), "clone"))
	require.ErrorContains(t, err, "git clone in "+trees.repos+" exited with code")
}

func TestWorktrees_TheReadOfTheBranchesOfAProjectWithCredentialsRunsAsTheWriter(t *testing.T) {
	t.Parallel()

	rig := credentialRig(t)
	trees := rig.pulls.trees
	trees.roles = rig.pulls.writers
	trees.remote = func(string) proc.Runner { panic("the read used the runner of the owner") }

	heads, err := clonesOf(trees).Heads(t.Context(), "p")
	require.NoError(t, err)
	assert.Contains(t, heads, "refs/heads/main")
}

// credentialRig is a push rig whose project has an https address, which the push repository maps to the local bare remote with url.insteadOf. The writer is
// loaded for the project, so the calls to the remote run as the writer.
func credentialRig(t *testing.T) pushRig {
	t.Helper()

	const address = "https://example.test/o/r.git"

	rig := newPushRig(t)
	project := rig.pulls.projects["p"]
	project.Source = address
	rig.pulls.projects["p"] = project
	rig.pulls.writers = &writers{byProject: map[string]writerRole{"p": {token: writerToken}}, env: map[string]string{"PATH": testPath}}
	rig.pulls.trees.pushCheck = noPushCheck

	root, dir := worktree.PushRepository(rig.pulls.trees.repos, "p")
	require.NoError(t, worktree.OpenPushRepository(t.Context(), worktree.PushLocal(dir), root, dir))
	runGit(t, dir, "config", "url."+rig.remote+".insteadOf", address)

	return rig
}

// ciForge is a forge that answers only whether the token can change CI.
type ciForge struct {
	forge.Forge
	answer model.CIWrite
	err    error
}

func (f ciForge) CanWriteCI(context.Context) (model.CIWrite, error) { return f.answer, f.err }

func (ciForge) PostStatus(context.Context, model.CommitStatus) error { return nil }

func (ciForge) ReadStatuses(context.Context, string, string) ([]model.PostedStatus, error) {
	return nil, nil
}

func (ciForge) Protection(context.Context, string) (model.Protection, error) {
	return model.Protection{}, nil
}

// alertForge is a ciForge that also reads security alerts.
type alertForge struct{ ciForge }

func (alertForge) OpenAlerts(context.Context, int, string) ([]model.Alert, error) { return nil, nil }

// bareForge is a forge with none of the optional abilities. It leaves CI writes unknown.
type bareForge struct{ forge.Forge }

func (bareForge) CanWriteCI(context.Context) (model.CIWrite, error) {
	return model.CIWriteUnknown, nil
}

func TestStart_RefusesACredentialedProjectWhoseForgeLacksStatuses(t *testing.T) {
	t.Parallel()

	roles, cfg, opts := withForge(t, true, bareForge{}, nil)

	err := roles.start(t.Context(), cfg, opts)

	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, "project p: ")
	require.ErrorContains(t, err, "commit statuses")
}

func TestStart_RefusesSecurityAlertsOnAForgeWithoutAlerts(t *testing.T) {
	t.Parallel()

	roles, cfg, opts := withForge(t, true, ciForge{answer: model.CIWriteNo}, nil)
	project := cfg.Projects["p"]
	project.SecurityAlerts = true
	cfg.Projects["p"] = project

	err := roles.start(t.Context(), cfg, opts)

	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, "security alerts")
	assert.NotContains(t, err.Error(), "commit statuses")

	roles, cfg, opts = withForge(t, true, alertForge{ciForge{answer: model.CIWriteNo}}, nil)
	project = cfg.Projects["p"]
	project.SecurityAlerts = true
	cfg.Projects["p"] = project

	require.NoError(t, roles.start(t.Context(), cfg, opts), "a forge that reads alerts starts")
}

func TestStart_ChecksAProjectWithNoWriterToo(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	project := cfg.Projects["p"]
	project.Forge = forgegithub.Name
	project.Credentials = nil
	project.SecurityAlerts = true
	cfg.Projects["p"] = project
	roles := &writers{forges: func(model.Project) (forge.Forge, error) { return bareForge{}, nil }}

	err := roles.start(t.Context(), cfg, opts)

	require.ErrorIs(t, err, forge.ErrNoCapability)
	require.ErrorContains(t, err, "security alerts")
}

func TestStart_AForgeThatFailsToBuildStopsTheAbilityCheck(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	project := cfg.Projects["p"]
	project.Forge = forgegithub.Name
	project.Credentials = nil
	project.SecurityAlerts = true
	cfg.Projects["p"] = project
	roles := &writers{forges: func(model.Project) (forge.Forge, error) { return nil, reach.ErrNotLoaded }}

	require.ErrorIs(t, roles.start(t.Context(), cfg, opts), reach.ErrNotLoaded)
}

// withForge gives the project of the writer home the forge github and the statement locked, and returns writers whose forge table builds the forge.
func withForge(t *testing.T, locked bool, built forge.Forge, buildErr error) (*writers, config.Config, flow.Options) {
	t.Helper()

	cfg, opts := writerHome(t)
	project := cfg.Projects["p"]
	project.Forge = forgegithub.Name
	project.Credentials = map[model.Role]model.Credential{model.RoleWriter: {File: "~/.config/beehest/credentials/writer.token", CILocked: locked}}
	cfg.Projects["p"] = project

	return &writers{forges: func(model.Project) (forge.Forge, error) { return built, buildErr }}, cfg, opts
}

func TestWritersStart_TheCIAnswerOfTheForgeDecidesTheStartAndCILockedLiftsOnlyUnknown(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		answer model.CIWrite
		locked bool
		want   error
	}{
		"yes":                {model.CIWriteYes, false, credential.ErrCIWritable},
		"yes with ci_locked": {model.CIWriteYes, true, credential.ErrCIWritable},
		"no":                 {model.CIWriteNo, false, nil},
		"no with ci_locked":  {model.CIWriteNo, true, nil},
		"unknown":            {model.CIWriteUnknown, false, credential.ErrCIUnstated},
		"unknown, ci_locked": {model.CIWriteUnknown, true, nil},
	} {
		roles, cfg, opts := withForge(t, test.locked, ciForge{answer: test.answer}, nil)

		err := roles.start(t.Context(), cfg, opts)

		if test.want == nil {
			require.NoError(t, err, name)

			continue
		}

		require.ErrorIs(t, err, test.want, name)
		require.ErrorContains(t, err, "project p: ", name)
	}
}

func TestWritersStart_AFailedCIReadRefusesTheStartWhateverCILockedSays(t *testing.T) {
	t.Parallel()

	down := errors.New("gh auth status exited with code 1")

	for _, locked := range []bool{false, true} {
		roles, cfg, opts := withForge(t, locked, ciForge{err: down}, nil)
		require.ErrorIs(t, roles.start(t.Context(), cfg, opts), down)

		roles, cfg, opts = withForge(t, locked, nil, reach.ErrNotLoaded)
		err := roles.start(t.Context(), cfg, opts)
		require.ErrorIs(t, err, reach.ErrNotLoaded)
		require.ErrorContains(t, err, "project p: cannot read whether the writer token can change workflow files: ")
	}
}

func TestWritersStart_AProjectWithCredentialsAndNoForgeStartsOnlyWhenTheOwnerStatesCILocked(t *testing.T) {
	t.Parallel()

	cfg, opts := writerHome(t)
	project := cfg.Projects["p"]
	project.Credentials = map[model.Role]model.Credential{model.RoleWriter: {File: "~/.config/beehest/credentials/writer.token"}}
	cfg.Projects["p"] = project

	err := (&writers{}).start(t.Context(), cfg, opts)

	require.ErrorIs(t, err, credential.ErrCIUnstated)
	require.ErrorContains(t, err, "project p: beehest cannot read whether the writer token can change workflow files")
}

func TestEngineStart_EveryEntryPointReadsTheCIAnswerAsTheWriterAndRefusesATokenWithTheWorkflowScope(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "gh-calls")
	script := "#!/bin/sh\necho \"$* | GH_TOKEN=${GH_TOKEN:-unset} | GH_CONFIG_DIR=${GH_CONFIG_DIR:-unset}\" >> " + log + "\n" +
		`printf '%s\n' '{"hosts":{"github.com":[{"state":"success","active":true,"host":"github.com","scopes":"repo, workflow"}]}}'` + "\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "gh"), script))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+testPath)
	t.Setenv("GH_TOKEN", "owner-token")

	_, cfg, opts := withForge(t, true, nil, nil)

	_, err := newEngine(t.Context(), cfg, opts)
	require.ErrorIs(t, err, credential.ErrCIWritable, "run")

	_, err = newEngineOn(t.Context(), cfg, opts, nil, newAdapters(nil, nil, opts.Env))
	require.ErrorIs(t, err, credential.ErrCIWritable, "serve and resume")

	_, err = ownProgramFor(t.Context(), cfg, opts, "p")
	require.ErrorIs(t, err, credential.ErrCIWritable, "the owner command")

	want := "auth status --active --hostname github.com --json hosts | GH_TOKEN=" + writerToken + " | GH_CONFIG_DIR=" + filepath.Join(opts.StateDir, "roles", "p", "gh")
	assert.Equal(t, []string{want, want, want}, ghCalls(t, log), "each start reads the answer once, as the writer and never as the owner")
}

func TestPulls_PushOfAProjectWithNoCredentialsKeepsNoTokenOfTheEnvironmentOfTheOwner(t *testing.T) {
	t.Setenv("GH_TOKEN", "owner-token")

	rig := newPushRig(t)
	seen := filepath.Join(t.TempDir(), "hook-env")
	require.NoError(t, exectest.Write(filepath.Join(rig.remote, "hooks", "pre-receive"), "#!/bin/sh\nprintf '%s\\n' \"${GH_TOKEN:-unset}\" >> "+seen+"\nexit 0\n"))

	require.NoError(t, pushing(rig.pulls).Push(t.Context(), "p", pushItem, pushItem, rig.head, ""))

	got, err := os.ReadFile(seen) //nolint:gosec // a path of this test
	require.NoError(t, err)
	assert.Equal(t, "unset", strings.TrimSpace(string(got)), "a hook of the remote sees no token of the process")
}
