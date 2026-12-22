package flow

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// A project gives each cluster its own block: own is credentialed and the default, box is credentials = "none". An own run builds on own, and a run
// that holds a foreign item builds on box only.

// ownAndBoxFacts is the project of these tests. Every cluster is ready, so a gate that the engine placed would be free to go to box.
func ownAndBoxFacts(string) model.Project {
	return model.Project{
		Forge: "github", BuildHost: "own", BuildHosts: []string{"own", "box"},
		ClusterHosts: map[string]*model.HostConfig{"own": {}, "box": {Credentials: model.HostCredentialsNone}},
	}
}

// foreignHarness is a harness on ownAndBoxFacts whose forge gives the answers of who wrote the item, in order, and whose host keeper records host_up.
func foreignHarness(t *testing.T, answers ...originAnswer) (*harness, *upHosts) {
	t.Helper()

	h := mergeHarness(t, merge.Result{Stop: merge.Done})
	h.gate.results = []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}
	h.facts = ownAndBoxFacts
	h.preflight = &originReads{fakePreflight: &fakePreflight{}, answers: answers}
	hosts := &upHosts{}
	h.hosts = hosts

	return h, hosts
}

// runInSandbox runs the statements for the test item with the sandbox on, as a run that holds a foreign item must.
func runInSandbox(t *testing.T, h *harness, body string) error {
	t.Helper()

	_, err := h.engine(t).RunFile(testItem, testProject, writeFlow(t, bodyFlow(body)), RunSandbox(model.SandboxOn))

	return err
}

// gateHosts lists the host that each gate job was submitted to and run on.
func (g *fakeGate) gateHosts() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return slices.Clone(g.hosts)
}

// buildHosts lists the build host of each command request.
func buildHosts(h *harness) []string {
	var hosts []string
	for _, request := range h.commands.requests {
		hosts = append(hosts, request.BuildHost)
	}

	return hosts
}

func TestForeignHost_AnOwnGateIsNeverPlacedOnTheCredentialFreeCluster(t *testing.T) {
	t.Parallel()

	h, _ := foreignHarness(t, originOf("issue", "OWNER"))

	require.NoError(t, runInSandbox(t, h, "gate(name = \"g\")\ncommand(name = \"job\", run = [\"x\"], host = \"build\")\n"))

	assert.NotEmpty(t, h.gate.gateHosts(), "the gate ran")
	assert.NotContains(t, h.gate.gateHosts(), "box", "an own gate stays on the default host")
	assert.Equal(t, []string{""}, buildHosts(h), "an own command names no cluster, so it builds on the default host")

	placing, _ := foreignHarness(t)
	engine := placing.opened(t)

	placed, err := engine.placeOnHost(ExclusiveInput{Kind: kindGate, Project: testProject, Item: testItem})
	require.NoError(t, err)
	assert.Empty(t, placed.Hosts, "clusters with their own blocks are no candidates of a placement, though box is ready")
	assert.Equal(t, hostKeyPrefix+"own", placed.HostKey)
}

func TestForeignHost_AForeignRunBuildsOnTheCredentialFreeCluster(t *testing.T) {
	t.Parallel()

	h, hosts := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))

	require.NoError(t, runInSandbox(t, h, "gate(name = \"g\")\ncommand(name = \"job\", run = [\"x\"], host = \"build\")\nhost_up(name = \"up\")\nhost_up(name = \"named\", host = \"box\")\n"))

	assert.NotEmpty(t, h.gate.gateHosts(), "the gate ran")
	for _, host := range h.gate.gateHosts() {
		assert.Equal(t, "box", host, "a foreign gate runs on box only")
	}

	assert.Equal(t, []string{"box"}, buildHosts(h), "a foreign command builds on box")
	assert.Equal(t, []string{"box", "box"}, hosts.asked, "host_up with no host starts box, and box may be named")
}

func TestForeignHost_AForeignRunThatNamesACredentialedClusterIsRefused(t *testing.T) {
	t.Parallel()

	h, hosts := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))

	err := runInSandbox(t, h, "host_up(name = \"up\", host = \"own\")\n")

	require.ErrorContains(t, err, `a run that holds a foreign item builds only on a build host with credentials = "none"`)
	require.ErrorContains(t, err, "the build host own is not declared credentials = \"none\". Name box, or name no build host")
	assert.Empty(t, hosts.asked, "no host starts")
}

func TestForeignHost_AForeignRunNeverBuildsOnThisMachine(t *testing.T) {
	t.Parallel()

	const job = "command(name = \"job\", run = [\"x\"], host = \"build\")\n"

	alone := model.Project{Forge: "github", BuildHost: "local"}
	besideBox := model.Project{
		Forge: "github", BuildHost: "local", BuildHosts: []string{"local", "box"},
		ClusterHosts: map[string]*model.HostConfig{"local": {Local: true}, "box": {Credentials: model.HostCredentialsNone}},
	}

	for name, test := range map[string]struct {
		project model.Project
		check   error
		answers []originAnswer
		body    string
		refusal string
		ran     []string
	}{
		"an own item builds here": {project: alone, check: errUndeclared, answers: []originAnswer{originOf("issue", "OWNER")}, body: job, ran: []string{""}},
		"a foreign item of a project with no cluster does not start": {
			project: alone, check: errUndeclared, answers: []originAnswer{originOf("issue", "CONTRIBUTOR")}, body: job, refusal: "was not started",
		},
		"a pull request that turns foreign stops the run before its job": {
			project: alone, check: errUndeclared, answers: []originAnswer{originOf("pull", "OWNER"), originOf("pull", "CONTRIBUTOR")}, body: "pr_read()\n" + job, refusal: "stopped",
		},
		"a foreign item goes to box and not to the default": {project: besideBox, answers: []originAnswer{originOf("issue", "CONTRIBUTOR")}, body: job, ran: []string{"box"}},
		"a foreign item cannot choose this machine": {
			project: besideBox, answers: []originAnswer{originOf("issue", "CONTRIBUTOR")}, body: "host_up(name = \"up\", host = \"local\")\n" + job, refusal: "the build host local is not declared credentials = \"none\"",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, _ := foreignHarness(t, test.answers...)
			h.facts = func(string) model.Project { return test.project }
			h.hosts = checkedHosts{check: test.check}

			err := runInSandbox(t, h, test.body)

			if test.refusal == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, test.refusal)
			}

			assert.Equal(t, test.ran, buildHosts(h), "the build host of each program that started")
		})
	}
}

func TestForeignHost_AForeignCommandWithNoHostRunsOnTheCredentialFreeCluster(t *testing.T) {
	t.Parallel()

	h, _ := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))

	require.NoError(t, runInSandbox(t, h, "command(name = \"job\", run = [\"x\"])\n"))

	require.Len(t, h.commands.requests, 1)
	assert.Equal(t, buildHostWord, h.commands.requests[0].Host, "the command runs as a host job, not on this machine")
	assert.Equal(t, "box", h.commands.requests[0].BuildHost)
}

func TestForeignHost_AForeignProgramGateWithNoHostRunsOnTheCredentialFreeCluster(t *testing.T) {
	t.Parallel()

	h, _ := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))
	h.refuseGate = func(string, bool) error { return errNoGateHere }

	require.NoError(t, runInSandbox(t, h, "gate(run = [\"true\"], name = \"links\")\n"), "this machine refuses a gate, and the gate does not run here")

	require.Len(t, h.commands.requests, 1)
	assert.Equal(t, buildHostWord, h.commands.requests[0].Host)
	assert.Equal(t, "box", h.commands.requests[0].BuildHost)
}

func TestForeignHost_AnOwnCommandAndProgramGateWithNoHostStayOnThisMachine(t *testing.T) {
	t.Parallel()

	h, _ := foreignHarness(t, originOf("issue", "OWNER"))

	require.NoError(t, runInSandbox(t, h, "command(name = \"job\", run = [\"x\"])\ngate(run = [\"true\"], name = \"links\")\n"))

	require.Len(t, h.commands.requests, 2)
	assert.Empty(t, h.commands.requests[0].Host)
	assert.Empty(t, h.commands.requests[1].Host)
}

func TestForeignHost_AForeignCallThatAHostJobCannotTakeIsRefusedWithThePin(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"command with stdin":              "command(name = \"job\", run = [\"x\"], stdin = \"in\")\n",
		"command with a cap of processes": "command(name = \"job\", run = [\"x\"], max_new_processes = 50)\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, _ := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))

			err := runInSandbox(t, h, body)

			require.ErrorContains(t, err, "a run that holds a foreign item runs a command or a gate with no host on its credential-free build host box")
			assert.Empty(t, h.commands.requests, "nothing runs")
		})
	}
}

func TestForeignHost_ACredentialedClusterThatHostUpChoseBeforeThePinIsRefusedToABuildStep(t *testing.T) {
	t.Parallel()

	h, hosts := foreignHarness(t, originOf("pull", "OWNER"), originOf("pull", "CONTRIBUTOR"))

	err := runInSandbox(t, h, "host_up(name = \"up\", host = \"own\")\npr_read()\ncommand(name = \"job\", run = [\"x\"], host = \"build\")\n")

	require.ErrorContains(t, err, "the build host own is not declared credentials = \"none\"")
	assert.Equal(t, []string{"own"}, hosts.asked, "the own run started own before its pull request turned foreign")
	assert.Empty(t, h.commands.requests, "the command does not run on own")
}

func TestForeignHost_APullRequestThatTurnsForeignPinsTheRestOfTheRun(t *testing.T) {
	t.Parallel()

	for name, read := range map[string]string{
		"pr_read":   "pr_read()\n",
		"preflight": "preflight()\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, _ := foreignHarness(t, originOf("pull", "OWNER"), originOf("pull", "CONTRIBUTOR"))

			require.NoError(t, runInSandbox(t, h, "command(name = \"before\", run = [\"x\"], host = \"build\")\n"+read+"command(name = \"after\", run = [\"x\"], host = \"build\")\n"))

			assert.Equal(t, []string{"", "box"}, buildHosts(h), "the run builds on the default host until a read finds the foreign pull request, then on box")
		})
	}
}

func TestForeignHost_AForeignWriteIsRefusedBeforeItsProgramStartsAndAnOwnWriteRuns(t *testing.T) {
	t.Parallel()

	foreign, _ := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))

	err := runInSandbox(t, foreign, "write(run = [\"make\"], name = \"a\")\n")

	require.ErrorContains(t, err, "a run that holds a foreign item runs no write, read_back or undo: each runs a program on this machine under the credentials of the owner")
	assert.Empty(t, foreign.commands.ran(), "the write program does not start")

	own, _ := foreignHarness(t, originOf("issue", "OWNER"))

	require.NoError(t, runInSandbox(t, own, "write(run = [\"make\"], name = \"a\")\n"))
	assert.Equal(t, []string{"make"}, own.commands.ran(), "an own write runs as before")
}

func TestForeignHost_AForeignReadBackIsRefusedBeforeItsProgramStartsAndAnOwnReadBackRuns(t *testing.T) {
	t.Parallel()

	const body = "write(run = [\"make\"], read_back = [\"check\"], name = \"a\")\n"

	foreign, _ := foreignHarness(t, originOf("issue", "CONTRIBUTOR"))

	err := runInSandbox(t, foreign, body)

	require.ErrorContains(t, err, "a run that holds a foreign item runs no write, read_back or undo")
	assert.Empty(t, foreign.commands.ran(), "the read_back program does not start")

	own, _ := foreignHarness(t, originOf("issue", "OWNER"))

	require.NoError(t, runInSandbox(t, own, body))
	assert.Equal(t, []string{"check"}, own.commands.ran(), "an own read_back runs as before, and its exit code zero says the write is done")
}

func TestForeignHost_TheUndoOfAnOwnWriteIsRefusedOnceThePullRequestTurnsForeignAndRunsOtherwise(t *testing.T) {
	t.Parallel()

	const body = "write(run = [\"make\"], undo = [\"drop\"], name = \"a\")\npr_read()\nfail(\"later step failed\")\n"

	foreign, _ := foreignHarness(t, originOf("pull", "OWNER"), originOf("pull", "CONTRIBUTOR"))

	err := runInSandbox(t, foreign, body)

	require.ErrorContains(t, err, "later step failed")
	require.ErrorContains(t, err, "a run that holds a foreign item runs no write, read_back or undo")
	assert.Equal(t, []string{"make"}, foreign.commands.ran(), "the own write ran before the pin, and its undo does not start after it")

	own, _ := foreignHarness(t, originOf("pull", "OWNER"), originOf("pull", "OWNER"))

	err = runInSandbox(t, own, body)

	require.ErrorContains(t, err, "later step failed")
	assert.Equal(t, []string{"make", "drop"}, own.commands.ran(), "an own run undoes its write as before")
}
