package cli_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
)

const peopleWorkflow = "def main(item):\n    wait(name = \"ask\", question = \"Ship it?\", to = [\"ana\"], via = 7)\n"

func TestCheckWorkflow_AWaitWithPeopleIsRefusedForAProjectWithNoForge(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", peopleWorkflow)
	writeConfig(t, dir, "projects/desk.star", "project()\n")

	code, _, stderr := runCheckWorkflow(t, "--config", dir, "--project", "desk", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 1, code)
	assert.Contains(t, stderr, "workflow.star:2:9: wait names people in `to`")
	assert.Contains(t, stderr, "Project desk has no forge")
}

func TestCheckWorkflow_AWaitWithPeoplePassesForAProjectWithAForge(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeConfig(t, dir, "workflow.star", peopleWorkflow)
	writeConfig(t, dir, "projects/code.star", "project(source = \"/srv/repo\", base_branch = \"main\", gate = \"g\", test_report = \"r.xml\", sandbox = \"off\", repo = \"o/r\", forge = \"github\")\n")

	code, _, stderr := runCheckWorkflow(t, "--config", dir, "--project", "code", filepath.Join(dir, "workflow.star"))

	require.Equal(t, 0, code, stderr)
	require.Empty(t, stderr)
}

func TestRun_AWaitWithPeopleInAProjectWithNoForgeIsRefusedBeforeTheEngineOpens(t *testing.T) {
	t.Parallel()

	rig := newRig(t)
	opened := false
	rig.engineOf = func() error { opened = true; return nil }
	writeConfig(t, rig.dir, "projects/p.star", "project()\n")
	dir := t.TempDir()
	writeConfig(t, dir, "ask.star", peopleWorkflow)

	code, _, stderr := rig.execute(t.Context(), "run", "12", "--workflow", filepath.Join(dir, "ask.star"))

	require.Equal(t, 1, code, stderr)
	assert.Contains(t, stderr, "ask.star:2:9: wait names people in `to`")
	assert.False(t, opened)
}

func TestStatus_AWaitWithViaShowsTheItemWhoseCommentsAnswer(t *testing.T) {
	t.Parallel()

	run := waitingRun()
	run.Asked.Via = 7

	rig := newRig(t)
	rig.steering.infos = []flow.RunInfo{run}

	code, stdout, stderr := rig.execute(t.Context(), "status")
	require.Equal(t, 0, code, stderr)

	assert.Contains(t, stdout, "asks ana, bo, cy by comment on #7, 1 of 2 answered (ana); choices yes, no")
}
