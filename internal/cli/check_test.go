package cli_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/agent/opencode"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/host/skypilot"
	"github.com/tobocop2/beehest/internal/host/slurm"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store/beads"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
	"github.com/tobocop2/beehest/internal/store/local"
)

// registry is the adapter registry of the cli tests: the names that the adapters declare, with the keys and tools that the real adapters register.
func registry() config.Adapters {
	beadsEntry := func() *config.Entry {
		block := beads.Block()

		return &config.Entry{Block: &block, Tools: []string{"bd"}}
	}
	githubEntry := func() *config.Entry { return &config.Entry{Keys: []string{"repo"}, Tools: []string{"gh"}} }

	return config.Adapters{
		Trackers: map[model.TrackerName]*config.Entry{local.Tracker: {}, beads.Tracker: beadsEntry(), storegithub.Tracker: githubEntry()},
		Claims:   map[model.ClaimsName]*config.Entry{local.Claims: {}, beads.Claims: beadsEntry()},
		Forges:   map[model.ForgeName]*config.Entry{forgegithub.Name: githubEntry()},
		Hosts: map[model.HostProvider]*config.Entry{
			skypilot.Name: {Idle: true, StartsWithOwnerCredentials: true, Block: hostBlock(skypilot.Block())},
			ssh.Name:      {Admission: true, WholeHost: true, Block: hostBlock(ssh.Block())},
			slurm.Name:    {Block: hostBlock(slurm.Block())},
		},
		Agents: map[model.Agent]*config.Entry{claude.Name: {Windows: []model.WindowSpec{{Name: "five_hour", DefaultMax: 90}, {Name: "seven_day", DefaultMax: 90}}}, opencode.Name: {}},
	}
}

// hostBlock returns the address of a declared host block, for the registry entry that holds it.
func hostBlock(declared config.Block) *config.Block { return &declared }

func writeConfig(t *testing.T, dir, name, content string) {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600)) //nolint:gosec // G703: only the content comes from a file, the path is in the temporary folder of the test
}

func runCheckConfig(t *testing.T, env map[string]string, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), append([]string{"check", "config"}, args...), cli.BuildInfo{Registry: registry(), Version: "x"}, env, &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

// offProject is a valid project with the sandbox off, which gets no note from check config.
const offProject = "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"make check\", test_report = \"r.xml\", sandbox = \"off\")\n"

func TestCheckConfig_ExitsZeroForAValidFolder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/p.star", offProject)

	code, stdout, stderr := runCheckConfig(t, map[string]string{}, "--config", dir)

	require.Equal(t, 0, code)
	require.Empty(t, stdout)
	require.Empty(t, stderr)
}

func TestCheckConfig_AProjectWithNoSandboxKeyGetsOneNoteThatItsStepsRunInTheSandbox(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/unset.star", validProject)
	writeConfig(t, dir, "projects/off.star", offProject)
	writeConfig(t, dir, "projects/on.star", strings.Replace(offProject, `sandbox = "off"`, `sandbox = "on"`, 1))

	code, _, stderr := runCheckConfig(t, map[string]string{}, "--config", dir)

	require.Equal(t, 0, code, "a note changes no exit code")
	require.Equal(t, 1, strings.Count(stderr, "sets no sandbox key"), stderr)
	require.Contains(t, stderr, "note: project unset sets no sandbox key, so its agent steps run in the sandbox. To run them with no sandbox, write sandbox = \"off\" in "+filepath.Join(dir, "projects", "unset.star")+".\n")
}

// runCheckConfigWhereTheGateRuns runs check config on a machine where the given refusal decides whether a gate runs here.
func runCheckConfigWhereTheGateRuns(t *testing.T, refusal cli.GateRefusal, dir string) (int, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(t.Context(), []string{"check", "config", "--config", dir}, cli.BuildInfo{Registry: registry(), Version: "x", GateRefusal: refusal}, map[string]string{}, &stdout, &stderr)

	return code, stderr.String()
}

func TestCheckConfig_TheSandboxReadPathsGiveAProblemThatFailsTheCheckOrAWarningThatDoesNot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/p.star", validProject)

	for _, c := range []struct {
		refused config.Problems
		code    int
		want    string
	}{
		{nil, 0, "warning: project p: a file\n"},
		{config.Problems{errors.New("project p: a folder")}, 2, "project p: a folder\n"},
	} {
		var stdout, stderr bytes.Buffer

		read := func(cfg config.Config) (config.Problems, []string) {
			require.Contains(t, cfg.Projects, "p")

			return c.refused, []string{"project p: a file"}
		}
		info := cli.BuildInfo{Registry: registry(), Version: "x", SandboxRead: read}
		code := cli.Execute(t.Context(), []string{"check", "config", "--config", dir}, info, map[string]string{}, &stdout, &stderr)

		require.Equal(t, c.code, code, stderr.String())
		require.Contains(t, stderr.String(), c.want)
		require.Equal(t, c.code == 0, strings.Contains(stderr.String(), "warning: "), stderr.String())
	}
}

const gateHomeNote = "its gate runs in the sandbox on this machine"

func TestCheckConfig_AProjectWithNoSandboxKeyWhoseGateRunsHereGetsOneNoteThatTheGateCannotReadTheHomeFolder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/unset.star", validProject)
	writeConfig(t, dir, "projects/on.star", strings.NewReplacer(`sandbox = "off"`, `sandbox = "on"`, `"o/n"`, `"o/on"`).Replace(offProject))
	writeConfig(t, dir, "projects/off.star", strings.Replace(offProject, `"o/n"`, `"o/off"`, 1))

	code, stderr := runCheckConfigWhereTheGateRuns(t, func(config.Project, bool) string { return "" }, dir)

	require.Equal(t, 0, code, stderr)
	require.Equal(t, 1, strings.Count(stderr, gateHomeNote), "one note, for the project with no key: "+stderr)
	require.Contains(t, stderr, "note: project unset sets no sandbox key, so "+gateHomeNote+". The gate cannot read the home folder there, "+
		"so a gate tool under it, such as a mise or asdf shim or ~/go/bin, fails. Add the folders of those tools to sandbox_read, or write sandbox = \"off\" in "+
		filepath.Join(dir, "projects", "unset.star")+".\n")
}

func TestCheckConfig_AProjectWithNoSandboxKeyWhoseGateIsRefusedGetsTheRefusalNoteOnly(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/unset.star", validProject)

	code, stderr := runCheckConfigWhereTheGateRuns(t, func(config.Project, bool) string { return "no enforcer" }, dir)

	require.Equal(t, 0, code, "a note changes no exit code")
	require.Contains(t, stderr, "note: project unset has the sandbox on, but no enforcer\n")
	require.NotContains(t, stderr, gateHomeNote, "a gate that does not run here gets no note about what it reads")
}

func TestCheckConfig_AProjectOnABuildHostGetsANoteThatItsGateRunsWithNoSandbox(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	remote := "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"make check\", test_report = \"r.xml\", " +
		"sandbox = \"on\", build_host = \"gpu\", host = host(provider = \"skypilot\", disk_floor_gb = 50))\n"
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/far.star", remote)
	writeConfig(t, dir, "projects/near.star", offProject)

	code, _, stderr := runCheckConfig(t, map[string]string{}, "--config", dir)

	require.Equal(t, 0, code, "a note changes no exit code")
	require.Equal(t, "note: project far builds on the host gpu, so its gate runs there with no sandbox. The sandbox covers only a gate that runs on this machine.\n", stderr)
}

func TestCheckConfig_ASkyPilotHostDeclaredCredentialsNoneExitsTwoWithTheReasonAndASshHostDoesNot(t *testing.T) {
	t.Parallel()

	for provider, want := range map[string]int{"skypilot": 2, "ssh": 0} {
		dir := t.TempDir()
		project := "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"make check\", test_report = \"r.xml\", " +
			"build_host = \"gpu\", host = host(provider = \"" + provider + "\", disk_floor_gb = 50, credentials = \"none\"))\n"
		writeConfig(t, dir, "runners.star", validRunners)
		writeConfig(t, dir, "projects/far.star", project)

		code, _, stderr := runCheckConfig(t, map[string]string{}, "--config", dir)

		require.Equal(t, want, code, provider)

		if want == 2 {
			require.Contains(t, stderr, "forward your SSH agent and copies your cloud credentials", provider)
		}
	}
}

func TestCheckConfig_ALocalProjectWithTheSandboxOnGetsANoteThatNoSandboxCanEnforceItsGate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	boxed := "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"make check\", test_report = \"r.xml\", " +
		"sandbox = \"on\", gate_network = [\"proxy.golang.org\"])\n"
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/near.star", boxed)

	code, _, stderr := runCheckConfig(t, map[string]string{}, "--config", dir)

	require.Equal(t, 0, code, "a note changes no exit code")
	require.Equal(t, "note: project near has the sandbox on, but "+config.GateSandboxRefusal+"\n", stderr)
}

func runWithAdapters(t *testing.T, adapters func(context.Context, model.Project) error, dir string) (int, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "config", "--config", dir}, cli.BuildInfo{Registry: registry(), Version: "x", Adapters: adapters},
		map[string]string{}, &stdout, &stderr)

	return code, stderr.String()
}

func TestCheckConfig_ReportsAProjectWhoseAdaptersCannotBeBuilt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	text := "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"g\", test_report = \"r.xml\")\n"
	writeConfig(t, dir, "projects/a.star", text)
	writeConfig(t, dir, "projects/b.star", text)

	var built []string

	code, stderr := runWithAdapters(t, func(_ context.Context, project model.Project) error {
		built = append(built, project.Name)
		if project.Name == "b" {
			return errors.New("no gh on the path")
		}

		return nil
	}, dir)

	require.Equal(t, 2, code)
	require.Equal(t, []string{"a", "b"}, built)
	require.Equal(t, filepath.Join(dir, "projects", "b.star")+": no gh on the path\n", stderr)
}

func TestCheckConfig_ShowsTheFilePositionOfAnAdapterRefusalOnce(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	text := "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"g\", test_report = \"r.xml\")\n"
	writeConfig(t, dir, "projects/a.star", text)

	file := filepath.Join(dir, "projects", "a.star")

	code, stderr := runWithAdapters(t, func(context.Context, model.Project) error {
		return errors.New("invalid ssh host setting: " + file + ":11:18: `host.ssh.port` must be from 1 to 65535")
	}, dir)

	require.Equal(t, 2, code)
	require.Equal(t, "invalid ssh host setting: "+file+":11:18: `host.ssh.port` must be from 1 to 65535\n", stderr)
}

func TestCheckConfig_RefusesABeadsClaimsProjectWithoutABeadsBlock(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "projects/p.star", "project(repo = \"o/n\", tracker = \"github\", forge = \"github\", claims = \"beads\", base_branch = \"main\", gate = \"g\")\n")

	code, _, stderr := runCheckConfig(t, map[string]string{}, "--config", dir)

	require.Equal(t, 2, code)
	require.Contains(t, stderr, "the claims `beads` needs the `beads` block. Write beads(prefix = ...).")
}

func TestCheckConfig_RefusesAnUnknownIssueStoreAndNamesTheKnownOnes(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "projects/p.star", "project(repo = \"o/n\", tracker = \"jira\", forge = \"github\", base_branch = \"main\", gate = \"g\")\n")

	code, _, stderr := runCheckConfig(t, map[string]string{}, "--config", dir)

	require.Equal(t, 2, code)
	require.Contains(t, stderr, `unknown tracker "jira": use one of beads, github, local`)
}

func TestCheckConfig_PrintsOneLineForEachProblemAndExitsTwo(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "runners.star", "agents(bogus = 1)\n")
	writeConfig(t, dir, "projects/a.star", "project(repo = \"justname\", tracker = \"github\", forge = \"github\", claims = \"beads\", beads = beads(prefix = \"p\"), base_branch = \"main\", gate = \"g\")\n")
	writeConfig(t, dir, "projects/b.star", validProject)

	code, stdout, stderr := runCheckConfig(t, map[string]string{}, "--config", dir)

	require.Equal(t, 2, code)
	require.Empty(t, stdout)
	require.Equal(t,
		filepath.Join(dir, "runners.star")+":1:7: agents: unexpected keyword argument \"bogus\". Fix the call.\n"+
			filepath.Join(dir, "projects", "a.star")+":1:8: `repo` must be written owner/name. Fix the value.\n",
		stderr)
}

func TestCheckConfig_ReportsAnOverlayProblem(t *testing.T) {
	t.Parallel()

	code, _, stderr := runCheckConfig(t, map[string]string{"BEEHEST_AGENTS_MAX_CONCURRENT": "0"}, "--config", t.TempDir())

	require.Equal(t, 2, code)
	require.Contains(t, stderr, "agents.max_concurrent must be 1 or more")
}

func TestCheckConfig_ReportsAMissingFolder(t *testing.T) {
	t.Parallel()

	code, _, stderr := runCheckConfig(t, map[string]string{}, "--config", filepath.Join(t.TempDir(), "none"))

	require.Equal(t, 2, code)
	require.Contains(t, stderr, "does not exist")
}

func TestCheckConfig_TakesTheFolderFromTheEnvironment(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "projects/p.star", "shade()\n")

	code, _, stderr := runCheckConfig(t, map[string]string{"BEEHEST_CONFIG": dir})

	require.Equal(t, 2, code)
	require.Contains(t, stderr, filepath.Join(dir, "projects", "p.star"))
}

func TestCheckConfig_TheFlagBeatsTheEnvironment(t *testing.T) {
	t.Parallel()

	bad := t.TempDir()
	writeConfig(t, bad, "projects/p.star", "shade()\n")

	code, _, _ := runCheckConfig(t, map[string]string{"BEEHEST_CONFIG": bad}, "--config", t.TempDir())

	require.Equal(t, 0, code)
}

func TestCheckConfig_UsesTheHomeFolderByDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeConfig(t, home, ".config/beehest/projects/p.star", "shade()\n")

	code, _, stderr := runCheckConfig(t, map[string]string{})

	require.Equal(t, 2, code)
	require.Contains(t, stderr, filepath.Join(home, ".config", "beehest", "projects", "p.star"))
}

func TestCheckConfig_FailsWithExitOneWhenThereIsNoHomeFolder(t *testing.T) {
	t.Setenv("HOME", "")

	code, _, stderr := runCheckConfig(t, map[string]string{})

	require.Equal(t, 1, code)
	require.Contains(t, stderr, "beehest: cannot find the home folder")
}

func TestCheckConfig_RejectsAnArgument(t *testing.T) {
	t.Parallel()

	code, _, stderr := runCheckConfig(t, map[string]string{}, "extra")

	require.Equal(t, 1, code)
	require.Contains(t, stderr, "unknown command")
}

func TestExitError_Message(t *testing.T) {
	t.Parallel()

	require.EqualError(t, &cli.ExitError{Code: 2}, "exit code 2")
}

func localSourceProject(source string) string {
	return "project(source = \"" + source + "\", base_branch = \"main\", gate = \"make check\", test_report = \"r.xml\", sandbox = \"off\")\n"
}

func TestCheckConfig_RefusesAStateFolderInsideTheSourceFolderOfAProject(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	source := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/p.star", localSourceProject(source))
	state := filepath.Join(source, "state")

	code, _, stderr := runCheckConfig(t, map[string]string{"BEEHEST_STATE_DIR": state}, "--config", dir)

	require.Equal(t, 2, code)
	require.Equal(t, "the state folder "+state+" is inside the source folder "+source+" of project p. Set BEEHEST_STATE_DIR to a folder outside the source folder.\n", stderr)
}

func TestCheckConfig_AcceptsAStateFolderOutsideTheSourceFolderAndOneWithTheSameNamePrefix(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	parent := t.TempDir()
	source := filepath.Join(parent, "src")
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/p.star", localSourceProject(source))

	for _, state := range []string{filepath.Join(parent, "state"), filepath.Join(parent, "src-x-state")} {
		code, _, stderr := runCheckConfig(t, map[string]string{"BEEHEST_STATE_DIR": state}, "--config", dir)

		require.Equal(t, 0, code, stderr)
		require.Empty(t, stderr)
	}
}

func TestCheckConfig_LeavesARelativeStateFolderToTheCommandsThatOpenIt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/p.star", localSourceProject(t.TempDir()))

	code, _, stderr := runCheckConfig(t, map[string]string{"BEEHEST_STATE_DIR": "relative/state"}, "--config", dir)

	require.Equal(t, 0, code, stderr)
}

func TestCheckConfig_ReportsATempFolderInsideTheSourceFolderAfterTheStateFolder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	source := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/p.star", localSourceProject(source))
	state := filepath.Join(source, "state")
	temp := filepath.Join(source, "tmp")

	code, _, stderr := runCheckConfig(t, map[string]string{"BEEHEST_STATE_DIR": state, "TMPDIR": temp}, "--config", dir)

	require.Equal(t, 2, code)
	require.Equal(t, "the state folder "+state+" is inside the source folder "+source+" of project p. Set BEEHEST_STATE_DIR to a folder outside the source folder.\n"+
		"the temporary folder "+temp+" is inside the source folder "+source+" of project p. Set TMPDIR to a folder outside the source folder.\n", stderr)
}

func TestCheckConfig_ReportsATempFolderInsideTheSourceFolder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	source := t.TempDir()
	writeConfig(t, dir, "runners.star", validRunners)
	writeConfig(t, dir, "projects/p.star", localSourceProject(source))
	temp := filepath.Join(source, "tmp")

	code, _, stderr := runCheckConfig(t, map[string]string{"BEEHEST_STATE_DIR": t.TempDir() + "/state", "TMPDIR": temp}, "--config", dir)

	require.Equal(t, 2, code)
	require.Equal(t, "the temporary folder "+temp+" is inside the source folder "+source+" of project p. Set TMPDIR to a folder outside the source folder.\n", stderr)
}
