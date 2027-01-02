package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/check/shell"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/readiness"
)

// readCase is a config of one sandboxed project on a runner whose CLI makes its own sandbox, with the home folder and the state folder of the case.
func readCase(t *testing.T, adapter agent.Adapter) (agents, config.Config, string) {
	t.Helper()

	home, state := t.TempDir(), t.TempDir()
	table := adapters{
		agents: map[model.Agent]agentAdapter{"own": {build: func() agent.Adapter { return adapter }}},
		state:  func() (string, error) { return state, nil },
	}
	cfg := config.Config{
		Projects: map[string]config.Project{"p": sandboxedProject(model.SandboxOn, config.LocalHost)["p"], "off": sandboxedProject(model.SandboxOff, config.LocalHost)["p"]},
		Runners:  []model.Runner{{Name: "a", Agent: "own", ConfigDir: filepath.Join(home, "login")}, {Name: "b", Agent: "own", ConfigDir: filepath.Join(home, "others", "b")}},
	}

	steps := table.stepsOf(cfg, nil)
	steps.home = func() (string, error) { return home, nil }

	return steps, cfg, state
}

// listing returns the config with the sandbox_read paths in both projects.
func listing(steps agents, cfg config.Config, paths ...string) (agents, config.Config) {
	for name, project := range cfg.Projects {
		project.SandboxRead = paths
		cfg.Projects[name] = project
	}

	steps.projects = cfg.Projects

	return steps, cfg
}

func TestSandboxRead_TheCheckAndTheDoctorWarnOfEachPathThatTheAgentCannotRead(t *testing.T) {
	t.Parallel()

	steps, cfg, _ := readCase(t, ownAdapter{})
	folder := t.TempDir()
	file, absent := filepath.Join(folder, "one.txt"), filepath.Join(folder, "absent")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	steps, cfg = listing(steps, cfg, folder, file, absent)
	home, err := steps.home()
	require.NoError(t, err)

	refused, unread := steps.readReport(cfg, home)

	assert.Empty(t, refused)
	require.Len(t, unread, 2, "the project with the sandbox off has no line, and the folder has none")
	assert.Contains(t, unread[0], "project p: sandbox_read lists the file "+file)
	assert.Contains(t, unread[0], "list its folder "+folder)
	assert.Contains(t, unread[1], "sandbox_read lists "+absent+", which beehest cannot find")

	found := steps.doctorRead("p", cfg.Runners[0])
	require.Len(t, found, 2)
	assert.Equal(t, "sandbox_read of p for the agent own", found[0].Name)

	for i, finding := range found {
		require.ErrorIs(t, finding.Err, readiness.ErrUnread)
		assert.False(t, finding.Stops())
		assert.Equal(t, unread[i], "project p: "+strings.TrimPrefix(finding.Err.Error(), readiness.ErrUnread.Error()+": "), "the check and the doctor say the same")
	}
}

func TestSandboxRead_AFolderBelowALinkOfTheHomeFolderGetsAWarningThatNamesItsRealPath(t *testing.T) {
	t.Parallel()

	steps, cfg, _ := readCase(t, ownAdapter{})
	home, err := steps.home()
	require.NoError(t, err)

	real, outside := filepath.Join(home, "upreal", "in"), t.TempDir()
	require.NoError(t, os.MkdirAll(real, 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(outside, "in"), 0o700))

	up, direct, chain, far := filepath.Join(home, "up"), filepath.Join(home, "direct"), filepath.Join(home, "chain"), filepath.Join(outside, "far")
	for link, target := range map[string]string{up: filepath.Dir(real), direct: real, chain: filepath.Join(up, "in"), far: outside} {
		require.NoError(t, os.Symlink(target, link))
	}

	steps, _ = listing(steps, cfg, real, direct, filepath.Join(far, "in"))
	assert.Empty(t, steps.unread("p", home, cfg.Runners[0]), "the shell reads a folder by its real path, by its own link and outside the home folder")

	steps, _ = listing(steps, cfg, filepath.Join(up, "in"), chain)
	unread := steps.unread("p", home, cfg.Runners[0])

	require.Len(t, unread, 2)

	for i, path := range []string{filepath.Join(up, "in"), chain} {
		assert.Contains(t, unread[i], "sandbox_read lists "+path+", which lies below a link")
		assert.Contains(t, unread[i], "List its real path "+shell.RealPath(real)+".")
	}
}

func TestSandboxRead_AnAgentThatBeehestConfinesGetsNoWarning(t *testing.T) {
	t.Parallel()

	steps, cfg, _ := readCase(t, launchingAdapter{})
	steps, cfg = listing(steps, cfg, filepath.Join(t.TempDir(), "absent"))

	refused, unread := steps.readReport(cfg, t.TempDir())

	assert.Empty(t, refused)
	assert.Empty(t, unread)
	assert.Empty(t, steps.doctorRead("p", cfg.Runners[0]))
}

func TestSandboxRead_TheCheckRefusesThePathsThatStopAStep(t *testing.T) {
	t.Parallel()

	steps, cfg, state := readCase(t, ownAdapter{})
	home, err := steps.home()
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(home, ".ssh"), 0o700))
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(filepath.Join(home, ".ssh"), link))

	ahead := filepath.Join(t.TempDir(), "ahead")
	require.NoError(t, os.Symlink(filepath.Join(state, "trees"), ahead))

	cases := map[string]string{state: "where a step writes", ahead: "where a step writes", link: "overlaps the credential path", filepath.Join(home, "others"): "overlaps the credential path"}
	for _, name := range []string{"trees", "trees/p", "outputs", "repos", "repos/p", "repos/p/.git"} {
		cases[filepath.Join(state, name)] = "where a step writes"
	}

	judge := func(when string) {
		for bad, want := range cases {
			listed, listedCfg := listing(steps, cfg, bad)

			refused, unread := listed.readReport(listedCfg, home)

			require.Len(t, refused, 1, "%s: %s", when, bad)
			require.ErrorContains(t, refused[0], "project p: The project lists the sandbox_read path "+bad)
			require.ErrorContains(t, refused[0], want)
			assert.Empty(t, unread)
			require.ErrorContains(t, listed.gitIn(t.Context(), "p", listedCfg.Runners[0], t.TempDir()), want, "the doctor says the same")
			assert.Empty(t, listed.doctorRead("p", listedCfg.Runners[0]), "the doctor gives no second advice on a path that stops the step")
		}
	}

	judge("before the first step makes the folders")

	for _, name := range []string{"trees/p", "outputs", "repos/p/.git"} {
		require.NoError(t, os.MkdirAll(filepath.Join(state, name), 0o700))
	}

	judge("after the first step")
}

func TestSandboxRead_TheCheckRefusesTheFolderOfTheClonesWhenEachCloneIsALink(t *testing.T) {
	t.Parallel()

	steps, cfg, _ := readCase(t, ownAdapter{})
	home, err := steps.home()
	require.NoError(t, err)

	folder, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(folder, link))

	for name := range cfg.Projects {
		require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(folder, name)))
	}

	steps.clones.Repos = link
	steps, cfg = listing(steps, cfg, folder)

	refused, _ := steps.readReport(cfg, home)

	require.Len(t, refused, 1)
	require.ErrorContains(t, refused[0], "lists the sandbox_read path "+folder+", which is or holds "+link+", where a step writes")
}

func TestSandboxRead_TheCheckOfTheBuildReadsTheConfigAndNeedsAHomeFolder(t *testing.T) {
	table := adapters{
		agents: map[model.Agent]agentAdapter{"own": {build: func() agent.Adapter { return ownAdapter{} }}},
		state:  func() (string, error) { return "", errors.New("no state folder") },
	}
	_, cfg, _ := readCase(t, ownAdapter{})
	_, cfg = listing(agents{}, cfg, "~/absent")

	t.Setenv("HOME", t.TempDir())
	refused, unread := sandboxRead(table, nil)(cfg)
	assert.Empty(t, refused)
	assert.Len(t, unread, 1)

	t.Setenv("HOME", "")
	refused, unread = sandboxRead(table, nil)(cfg)
	assert.Empty(t, refused)
	assert.Empty(t, unread)
	assert.Empty(t, table.stepsOf(cfg, nil).doctorRead("p", cfg.Runners[0]))
}
