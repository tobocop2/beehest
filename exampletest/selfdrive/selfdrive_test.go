package selfdrive_test

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/claude"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/mutation"
	"github.com/tobocop2/beehest/internal/step"
	storegithub "github.com/tobocop2/beehest/internal/store/github"
	"github.com/tobocop2/beehest/internal/store/local"
)

// remediation is the workflow that the project runs. The example has no workflow file of its own.
const remediation = "../remediation/workflow.star"

// loadProject copies the two files to a config folder, as the README says, and returns the config.
func loadProject(t *testing.T) config.Config {
	t.Helper()
	t.Setenv("HOME", t.TempDir())

	dir := t.TempDir()
	for from, to := range map[string]string{"config/runners.star": "runners.star", "project.star": "projects/beehest.star"} {
		text, err := os.ReadFile(from) //nolint:gosec // the test names its own files
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, to)), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, to), text, 0o600)) //nolint:gosec // a test writes under its own temporary folder
	}

	github := func() *config.Entry { return &config.Entry{Keys: []string{"repo"}, Tools: []string{"gh"}} }
	block := ssh.Block()
	adapters := config.Adapters{
		Trackers: map[model.TrackerName]*config.Entry{storegithub.Tracker: github()},
		Claims:   map[model.ClaimsName]*config.Entry{local.Claims: {}},
		Forges:   map[model.ForgeName]*config.Entry{forgegithub.Name: github()},
		Hosts:    map[model.HostProvider]*config.Entry{ssh.Name: {Admission: true, WholeHost: true, Block: &block}},
		Agents:   map[model.Agent]*config.Entry{claude.Name: {Windows: claude.New(nil).Profile().Windows}},
	}

	cfg, problems := config.LoadFolder(dir, nil, adapters)
	require.Empty(t, problems)

	return cfg
}

func TestLoadFolder_TheProjectGatesAnItemWithTheScopedScriptAndTheBatchWithTheFullGate(t *testing.T) { //nolint:paralleltest // t.Setenv changes HOME for the process
	cfg := loadProject(t)
	project := cfg.Projects["beehest"]

	const env = "export PATH=$HOME/go/bin:/usr/local/go/bin:$PATH && export GO_TEST_TIMEOUT=180m && "

	assert.Equal(t, env+"sh examples/selfdrive/scripts/item-gate.sh", project.Gate)
	assert.Equal(t, "reports/*.xml", project.TestReport)

	round, ok := project.Vars["round"].(map[string]any)
	require.True(t, ok, "vars.round is a dict")
	assert.Equal(t, []any{"sh", "-c", env + "make check"}, round["union_gate"])
	assert.NotContains(t, round, "label", "a fixed list of items starts no other issue")
	assert.Equal(t, []any{"1722", "1747", "1761"}, round["items"])
	assert.Equal(t, true, round["hand_off"], "a person merges")
	assert.NotEqual(t, project.BaseBranch, round["base"])
}

func TestLoadFolder_TheHostRunsOneGateAtATimeAndGetsNoCredential(t *testing.T) { //nolint:paralleltest // t.Setenv changes HOME for the process
	host := loadProject(t).Projects["beehest"].Host
	require.NotNil(t, host)

	assert.Equal(t, model.HostCredentialsNone, host.Credentials)
	assert.Equal(t, 1, host.GateSlots)
	assert.Equal(t, 1, host.Slots["mutation"])
	assert.Equal(t, 25, host.DiskFloorGB)
	assert.InDelta(t, 1.0, host.TargetLoad, 0)
	assert.Equal(t, 20, host.MaxMemoryPressure)
	assert.Equal(t, 200, host.StaleMinutes, "above the 180 minutes of GO_TEST_TIMEOUT: a test run prints its log when it ends")
}

func TestLoadFolder_AnAgentThatLoopsStops(t *testing.T) { //nolint:paralleltest // t.Setenv changes HOME for the process
	cfg := loadProject(t)
	round, ok := cfg.Projects["beehest"].Vars["round"].(map[string]any)
	require.True(t, ok, "vars.round is a dict")

	assert.Equal(t, 1000, cfg.Agents.MaxTurns)
	assert.InDelta(t, 200, cfg.Agents.MaxRunBudgetUSD, 0)
	assert.InDelta(t, 1000, cfg.Agents.MaxWeekBudgetUSD, 0, "a round does not start without a cap for the week")
	assert.Contains(t, fmt.Sprint(cfg.Pools), "five_hour:85")
	assert.Contains(t, fmt.Sprint(cfg.Pools), "seven_day:90")
	assert.Equal(t, "240", fmt.Sprint(round["requeue_minutes"]), "each read of the queue runs an agent")
}

func TestLoadFolder_TheAgentsOfOneLoginCoverTheLaneCap(t *testing.T) { //nolint:paralleltest // t.Setenv changes HOME for the process
	cfg := loadProject(t)

	require.Len(t, cfg.Runners, 1)
	assert.Equal(t, 3, cfg.Agents.MaxConcurrent)
	assert.Equal(t, 3, cfg.Agents.PerLogin)
}

// dryRun walks the remediation workflow with the vars of the project.
func dryRun(t *testing.T, item string, options ...flow.DryOption) (string, error) {
	t.Helper()

	project := loadProject(t).Projects["beehest"]

	var out bytes.Buffer

	modules := []step.Module{flow.StepModule(), mutation.StepModule()}
	options = append(options, flow.WithVars(project.Vars), flow.WithSpawnDepth(project.MaxSpawnDepth), flow.WithSandbox(project.RunSandboxMode()))
	err := flow.DryRun(t.Context(), modules, remediation, item, nil, &out, options...)

	return out.String(), err
}

func TestDryRun_TheRoundOfTheProjectWalksItsFirstTwoPasses(t *testing.T) { //nolint:paralleltest // t.Setenv changes HOME for the process
	// Pass 0 records the base and asks for pass 1. Pass 1 starts the host and reads the queue.
	for number, step := range []string{"next_pass:round-next-0#1", "item_list:round-queue-1-items#1"} {
		out, err := dryRun(t, "round/integration/self-1", flow.WithPass(number))

		require.NoError(t, err, out)
		assert.Contains(t, out, step, "pass %d", number)
		assert.NotContains(t, out, "FAILED")
	}
}

func TestDryRun_AnItemOfTheProjectRunsItsMutationStepInTheSlotClassOfTheHost(t *testing.T) { //nolint:paralleltest // t.Setenv changes HOME for the process
	project := loadProject(t).Projects["beehest"]
	require.NotNil(t, project.Host)
	assert.Contains(t, project.Host.Slots, "mutation", "the workflow runs the mutation step in the slot class mutation")

	out, err := dryRun(t, "1722")

	require.NoError(t, err, out)
	assert.Contains(t, out, "mutation")
	assert.Contains(t, out, "implement")
}

// tmux is optional. The round runs on a machine that does not have it.
func TestFiles_NothingThatTheRoundRunsNamesTheTmuxView(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"project.star", "config/runners.star", "scripts/item-gate.sh"} {
		text, err := os.ReadFile(path) //nolint:gosec // the test names its own files
		require.NoError(t, err)
		assert.NotContains(t, string(text), "tmux", path)
	}
}

// The files are public. The names of the machines, the users and the folders of an owner belong in the config folder of the owner.
func TestFiles_HoldNoHomeFolderAndNoAddress(t *testing.T) {
	t.Parallel()

	read := 0
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) == ".go" {
			return err
		}

		text, err := os.ReadFile(path) //nolint:gosec // the test walks its own folder
		if err != nil {
			return err
		}

		read++

		assert.NotRegexp(t, `/Users/|/home/[a-z]|\b[0-9]{1,3}(\.[0-9]{1,3}){3}\b`, string(text), path)

		return nil
	})

	require.NoError(t, err)
	assert.GreaterOrEqual(t, read, 5, "the project, the runners, the README and the two scripts")
}
