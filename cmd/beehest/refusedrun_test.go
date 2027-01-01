package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/flow"
)

// These tests run beehest run for one item while another item is open in the same state folder, with a step that does not end.
// The engine of a command that opens one waits for that step to start before it takes its item, so the recovery of the other item is in progress when the command ends.

const (
	otherItem = "api-2"
	// hangFile makes the gate of the scripts block while it exists.
	hangFile = "hang-gate"
	// paidStep is a command step that ends before the step that blocks. The command log holds one line for each time that it ran.
	paidStep = `    command(run = ["git", "rev-parse", "HEAD"])` + "\n"
	doneFlow = "def main(item):\n" + paidStep
)

// otherSteps are the steps that block, by the label that the progress lines give them.
var otherSteps = map[string]string{
	"gate":       "    gate()\n",
	"agent:plan": `    agent(name = "plan", prompt = "plan.md", model = "m")` + "\n",
}

// hangingClaude is a claude that never answers.
const hangingClaude = "#!/bin/sh\nexec /bin/sleep 600\n"

type refusedRig struct {
	*continuedRig
}

func newRefusedRig(t *testing.T, step string) refusedRig {
	t.Helper()

	rig := newContinuedRig(t)
	require.NoError(t, writeE2EFiles(rig.work, map[string]e2eFile{
		"bin/claude":                 {hangingClaude, true},
		"config/projects/depot.star": {e2eProject, false},
		"flow/other.star":            {"def main(item):\n" + paidStep + otherSteps[step], false},
		"flow/plan.md":               {"Plan the work.\n", false},
		"flow/workflow.star":         {continuedFlow, false},
		hangFile:                     {"", false},
	}))
	rig.base = e2eFlow(rig.work, filepath.Join(rig.work, "bin"))

	// The gate reads the commit that it ran on from this git folder.
	tree := filepath.Join(rig.work, "tree")
	require.NoError(t, os.MkdirAll(tree, e2eFolderMode))
	runGit(t, tree, "init", "-q")
	runGit(t, tree, "-c", "user.name=e2e", "-c", "user.email=e2e@example.com", "commit", "-q", "--allow-empty", "-m", "start")

	return refusedRig{rig}
}

// beehest runs one command of the build with this version to its end.
func (r refusedRig) beehest(ctx context.Context, version string, flows cli.Flow, stderr *lockedBuffer, args ...string) (int, string) {
	var stdout lockedBuffer

	info := cli.BuildInfo{Version: version, Modules: stepModules(), Registry: newAdapters(nil, nil, nil).registry(), Flow: flows}
	code := cli.Execute(ctx, args, info, r.env, &stdout, stderr)

	return code, stdout.String()
}

func (r refusedRig) runArgs(item, project, file string, more ...string) []string {
	return append([]string{"run", item, project, "--workflow", filepath.Join(r.work, "flow", file)}, more...)
}

// leaveOpen runs the command until it wrote the text to stderr, then stops it as Ctrl-C does: the run stays open.
// With an empty text it waits until the store holds an open run of the item, for a start that writes nothing.
func (r refusedRig) leaveOpen(version, text string, args []string) {
	r.t.Helper()

	ctx, stop := context.WithCancel(r.t.Context())
	defer stop()

	var (
		stderr lockedBuffer
		engine atomic.Pointer[flow.Options]
	)

	flows := r.factory()
	open := flows.Engine
	flows.Engine = func(ctx context.Context, cfg config.Config, opts flow.Options) (cli.Runner, error) {
		made, err := open(ctx, cfg, opts)
		engine.Store(&opts)

		return made, err
	}
	code := make(chan int, 1)

	go func() {
		got, _ := r.beehest(ctx, version, flows, &stderr, args...)
		code <- got
	}()

	require.NoError(r.t, until(r.t, func() (bool, error) {
		switch opts := engine.Load(); {
		case len(code) == 1:
			return true, nil
		case text != "":
			return strings.Contains(stderr.String(), text), nil
		case opts == nil:
			return false, nil
		default:
			return r.holdsOpen(*opts, args[1])
		}
	}), stderr.String())
	require.Empty(r.t, code, stderr.String())
	stop()
	<-code
}

// holdsOpen reports whether the store holds an open run of the item.
func (r refusedRig) holdsOpen(opts flow.Options, item string) (bool, error) {
	opts.Progress = nil

	client, err := r.client(r.t.Context(), opts)
	if err != nil {
		return false, err
	}

	open, err := client.OpenRun(item)

	return open.Open, errJoin(err, client.Close())
}

// heldEngine takes its item only after the other item reached the step that blocks.
type heldEngine struct {
	cli.Runner

	t     *testing.T
	other func() (bool, error)
}

func (e heldEngine) RunFile(item, project, file string, options ...flow.RunOption) (flow.ItemResult, error) {
	if err := until(e.t, e.other); err != nil {
		return flow.ItemResult{}, err
	}

	return e.Runner.RunFile(item, project, file, options...)
}

// besideOther runs the command for the refused item, and returns its end and the engines that it opened.
func (r refusedRig) besideOther(step string, args []string) (code int, stderr string, engines int32) {
	var (
		errout lockedBuffer
		opened atomic.Int32
	)

	flows := r.factory()
	open := flows.Engine
	started := "item-" + otherItem + "-r1 step " + step + " started"
	flows.Engine = func(ctx context.Context, cfg config.Config, opts flow.Options) (cli.Runner, error) {
		opened.Add(1)

		engine, err := open(ctx, cfg, opts)

		return heldEngine{Runner: engine, t: r.t, other: func() (bool, error) { return strings.Contains(errout.String(), started), nil }}, err
	}
	code, _ = r.beehest(r.t.Context(), e2eVersion, flows, &errout, args...)

	return code, errout.String(), opened.Load()
}

func (r refusedRig) openOther(step string) {
	r.t.Helper()
	r.leaveOpen(e2eVersion, "step "+step+" started", r.runArgs(otherItem, "shop", "other.star"))
}

func (r refusedRig) write(name, text string) {
	r.t.Helper()
	require.NoError(r.t, os.WriteFile(filepath.Join(r.work, filepath.FromSlash(name)), []byte(text), e2eFileMode))
}

// paid counts the times that the finished command step of the items ran.
func (r refusedRig) paid() int {
	r.t.Helper()

	text, err := os.ReadFile(filepath.Join(r.work, "mutation.log"))
	require.NoError(r.t, err)

	return strings.Count(string(text), "rev-parse")
}

// finishOther lets the gate of the other item end, and runs that item to its end.
func (r refusedRig) finishOther() {
	r.t.Helper()

	before := r.paid()
	require.NoError(r.t, os.Remove(filepath.Join(r.work, hangFile)))

	var stderr lockedBuffer

	code, stdout := r.beehest(r.t.Context(), e2eVersion, r.factory(), &stderr, r.runArgs(otherItem, "shop", "other.star")...)

	require.Zero(r.t, code, stderr.String())
	assert.Contains(r.t, stdout, "item "+otherItem+" finished")
	assert.Equal(r.t, before, r.paid(), "a finished step of the other item ran again")
}

// refusal is a state of the item api-1 in which beehest run refuses it, and the command that it refuses.
type refusal struct {
	// prepare makes the state, before the other item exists.
	prepare func(refusedRig)
	project string
	flags   []string
	says    string
}

// failedRun leaves api-1 with a failed run.
func failedRun(r refusedRig) {
	r.write("flow/workflow.star", "def main(item):\n    fail(\"the work is bad\")\n")

	var stderr lockedBuffer

	code, _ := r.beehest(r.t.Context(), e2eVersion, r.factory(), &stderr, r.runArgs(continuedItem, "shop", "workflow.star")...)
	require.Equal(r.t, 1, code, stderr.String())
}

// openRun leaves api-1 with an open run of the project shop.
func openRun(r refusedRig) {
	r.leaveOpen(e2eVersion, "step wait:close started", r.runArgs(continuedItem, "shop", "workflow.star"))
}

var refusals = map[string]refusal{
	"a failed run":                                {failedRun, "shop", nil, "the last run of the item failed"},
	"a failed run with on-open replace":           {failedRun, "shop", []string{"--on-open", "replace"}, "the last run of the item failed"},
	"an open run of another project":              {openRun, "depot", nil, "open run under another project"},
	"an open run of another project with replace": {openRun, "depot", []string{"--on-open", "replace"}, "open run under another project"},
	"a run of an older build whose file changed since": {func(r refusedRig) {
		r.leaveOpen("older", "step wait:close started", r.runArgs(continuedItem, "shop", "workflow.star"))
		r.write("flow/workflow.star", continuedFlow+"# changed\n")
	}, "shop", nil, "was not moved to this build"},
	"a delayed run of an older build": {func(r refusedRig) {
		r.leaveOpen("older", "", r.runArgs(continuedItem, "shop", "workflow.star", "--debounce", "1h"))
	}, "shop", []string{"--debounce", "1h"}, "waits for its debounce window"},
}

func TestRun_ARefusedCommandLeavesTheOtherOpenItemsAlone(t *testing.T) {
	t.Parallel()

	for name, refused := range refusals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRefusedRig(t, "gate")
			refused.prepare(rig)
			rig.openOther("gate")

			code, stderr, engines := rig.besideOther("gate", rig.runArgs(continuedItem, refused.project, "workflow.star", refused.flags...))

			t.Log(stderr)
			assert.Equal(t, 1, code)
			assert.Contains(t, stderr, refused.says)
			assert.NotContains(t, stderr, "item-"+otherItem, "the command says something of the other item")
			assert.Zero(t, engines, "a refused command opens no engine")
			rig.finishOther()
		})
	}
}

func TestRun_ARefusedCommandPrintsNoFailureForTheAgentStepOfAnOtherItem(t *testing.T) {
	t.Parallel()

	rig := newRefusedRig(t, "agent:plan")
	failedRun(rig)
	rig.openOther("agent:plan")

	code, stderr, engines := rig.besideOther("agent:plan", rig.runArgs(continuedItem, "shop", "workflow.star"))

	t.Log(stderr)
	assert.Equal(t, 1, code)
	assert.NotContains(t, stderr, "item-"+otherItem)
	assert.Zero(t, engines)
}

// A command that is not refused recovers the other items, and its exit cancels their steps. Such a step did not fail.
func TestRun_TheExitOfACommandIsNoFailureOfTheStepOfAnOtherItem(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		prepare func(refusedRig)
		code    int
		says    string
	}{
		"the item finishes": {func(r refusedRig) { r.write("flow/workflow.star", doneFlow) }, 0, "step command done"},
		"the file of the open run changed": {func(r refusedRig) {
			openRun(r)
			r.write("flow/workflow.star", continuedFlow+"# changed\n")
		}, 1, "--on-this-file"},
	}

	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRefusedRig(t, "gate")
			one.prepare(rig)
			rig.openOther("gate")

			code, stderr, _ := rig.besideOther("gate", rig.runArgs(continuedItem, "shop", "workflow.star"))

			t.Log(stderr)
			assert.Equal(t, one.code, code)
			assert.Contains(t, stderr, one.says)
			assert.NotContains(t, stderr, "item-"+otherItem+"-r1 step gate failed")
			rig.finishOther()
		})
	}
}
