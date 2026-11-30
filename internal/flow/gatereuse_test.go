package flow

import (
	"errors"
	"log/slog"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

const twoGates = "a = gate(name = \"first\")\nb = gate(name = \"second\")\ncommand(run = [\"show\", b.head, str(b.passed), b.report])\n"

func reuseHarness(t *testing.T, results []GateResult, keys []GateKey) *harness {
	t.Helper()

	h := mergeHarness(t, merge.Result{Stop: merge.Done})
	h.gate.results, h.gate.keys = results, keys

	return h
}

func gateKey(id, head string) GateKey { return GateKey{ID: id, Head: head, Tree: "tree-1"} }

func TestGateReuse_ASecondGateOnTheSameKeyReusesThePassAndRunsNoGate(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	assert.Equal(t, 1, h.gate.calls)
	assert.EqualValues(t, 1, h.gate.submits.Load(), "the reused pass submitted no host job")
	assert.Equal(t, []string{gatedHead + " " + model.GateKeyDigest("k")}, status.posts, "the first gate posted the status that the second gate read")
	require.Len(t, h.commands.ran(), 1)
	assert.Contains(t, h.commands.ran()[0], gatedHead)
	assert.Contains(t, h.commands.ran()[0], "reused the green beehest/gate status of the commit "+gatedHead)
}

func TestGateReuse_AGreenStatusIsReusedWithNoEarlierRunInTheStore(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	status.greenOn(gatedHead, "k")

	h := reuseHarness(t, nil, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	assert.Zero(t, h.gate.calls, "no gate ran: the status stands in for it, and the store holds no run to find")
	assert.Zero(t, h.gate.submits.Load(), "the reused pass submitted no host job")
	assert.Empty(t, status.posts, "a reused pass posts no status")
}

func TestGateReuse_AReusedPassHasAnEmptyHostLossWhateverTheEarlierGateRecorded(t *testing.T) {
	t.Parallel()

	const body = "a = gate(name = \"first\")\nb = gate(name = \"second\")\ncommand(run = [\"show\", b.report, \"loss=%s:%d\" % (type(b.host_loss), len(b.host_loss))])\n"

	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = &fakeGateStatuses{}

	_, err := walkText(t, h, bodyFlow(body))

	require.NoError(t, err)
	assert.Equal(t, 1, h.gate.calls, "the second gate reused the pass")
	require.Len(t, h.commands.ran(), 1)
	assert.Contains(t, h.commands.ran()[0], "reused the green beehest/gate status")
	assert.Contains(t, h.commands.ran()[0], "loss=dict:0")
}

func TestGateReuse_TheResultOfAGateHoldsNoKeyField(t *testing.T) {
	t.Parallel()

	const body = "a = gate(name = \"first\")\ncommand(run = [\"show\", str(hasattr(a, \"gate_key\"))])\n"

	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = &fakeGateStatuses{}

	_, err := walkText(t, h, bodyFlow(body))

	require.NoError(t, err)
	require.Len(t, h.commands.ran(), 1)
	assert.Contains(t, h.commands.ran()[0], "False")
}

func TestGateReuse_AnotherKeyRunsTheGate(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead), gateKey("other", gatedHead)})
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	assert.Equal(t, 2, h.gate.calls, "a changed gate key never reuses the status of the same head")
}

func TestGateReuse_AGreenStatusOnAnotherHeadRunsTheGate(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	status.greenOn(rewrittenHead, "k")

	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow("a = gate(name = \"first\")\ncommand(run = [\"show\", a.head])\n"))

	require.NoError(t, err)
	assert.Equal(t, 1, h.gate.calls)
	assert.Equal(t, []string{gatedHead}, slices.Compact(slices.Clone(status.reads)), "the gate read the status of its own head and no other")
}

func TestGateReuse_ACandidateGateReadsNoStatusAndPostsNone(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	status.greenOn(gatedHead, "k")

	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow("a = gate(name = \"first\", base = \"main\")\ncommand(run = [\"show\", a.head])\n"))

	require.NoError(t, err)
	assert.Equal(t, 1, h.gate.calls, "the candidate gate ran its own job")
	assert.Empty(t, status.reads, "a candidate gate never asks for a pass: a status holds no checks")
	assert.Empty(t, status.posts, "a candidate gate posts no status")
}

func TestEarlierPass_OnlyAStatusOfTheHeadWithTheDigestOfTheKeyStandsInForTheGate(t *testing.T) {
	t.Parallel()

	read := errors.New("the forge is down")
	green := &fakeGateStatuses{}
	green.greenOn(gatedHead, "k")

	check := func(name string, reader gateStatuses, key GateKey, found bool) {
		t.Helper()

		facts := func(string) model.Project {
			return model.Project{GateSteps: []model.GateSpec{{Name: "build"}, {Name: "test"}}}
		}
		engine := &Engine{deps: Deps{GateStatus: reader, Facts: facts}, logger: slog.New(slog.DiscardHandler)}

		steps, ok := engine.earlierPass(t.Context(), key, testProject)

		assert.Equal(t, found, ok, name)

		if found {
			assert.Equal(t, []GateStep{{Name: "build", Status: "pass"}, {Name: "test", Status: "pass"}}, steps, "%s: every step of the gate list is a pass", name)
		} else {
			assert.Empty(t, steps, name)
		}
	}

	check("a green status of the head with the digest of the key", green, gateKey("k", gatedHead), true)
	check("a status with another digest", green, gateKey("changed", gatedHead), false)
	check("a key with no id", green, GateKey{Head: gatedHead}, false)
	check("a key with no head", green, GateKey{ID: "k"}, false)
	check("a head with no status", green, gateKey("k", rewrittenHead), false)
	check("a failed read", &fakeGateStatuses{err: read}, gateKey("k", gatedHead), false)
	check("a build with no reader", nil, gateKey("k", gatedHead), false)
}

func TestPostPassed_AFailedPostKeepsTheResultOfTheGateAndOnlyWarns(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{postErr: errFake}
	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	assert.Equal(t, 2, h.gate.calls, "no status was posted, so the second gate ran")
	assert.Len(t, status.posts, 2)
}

func TestGateReuse_AFailedStatusReadRunsTheGate(t *testing.T) {
	t.Parallel()

	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = &fakeGateStatuses{err: errFake}

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	assert.Equal(t, 2, h.gate.calls)
}

func TestGateReuse_TheJobOfAGateIsSubmittedWithTheBaseCommitThatItsKeyRead(t *testing.T) {
	t.Parallel()

	const read = "1111111111111111111111111111111111111111"

	key := gateKey("k", gatedHead)
	key.BaseSHA = read

	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, []GateKey{key})

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	require.NotEmpty(t, h.gate.baseSHAs)
	assert.Equal(t, read, h.gate.baseSHAs[0], "Submit takes the commit of the key and reads no tip of its own")
}

func TestGateReuse_ARedGateIsNeverReusedSoARedNeverBecomesGreen(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	red := GateResult{Passed: false, Head: gatedHead, Tree: "tree-1", Report: "boom", Steps: []GateStep{{Name: "command", Status: "fail"}}}
	h := reuseHarness(t, []GateResult{red}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	assert.Equal(t, 2, h.gate.calls)
	assert.Empty(t, status.posts, "a red gate posts no green status")
	assert.Contains(t, h.commands.ran()[0], "False")
}

func TestGateReuse_AVoidGateIsNeverReused(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	h := reuseHarness(t, []GateResult{{Passed: false, Head: gatedHead, Tree: "tree-1", Steps: stepsUnknown}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	assert.Equal(t, 2, h.gate.calls)
	assert.Empty(t, status.posts)
}

func TestGateReuse_AGateThatJudgedAnotherTreeThanItsKeyIsNotRecorded(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	h := reuseHarness(t, []GateResult{{Passed: true, Head: rewrittenHead, Tree: "tree-2", Steps: stepsPass}}, []GateKey{gateKey("k", gatedHead)})
	h.gateStatus = status

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	assert.Equal(t, 2, h.gate.calls)
	assert.Empty(t, status.posts, "a gate that judged another tree than its key posts no status")
}

func TestGateReuse_AKeyThatCannotBeReadRunsTheGate(t *testing.T) {
	t.Parallel()

	status := &fakeGateStatuses{}
	status.greenOn(gatedHead, "k")

	h := reuseHarness(t, []GateResult{{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}}, nil)
	h.gateStatus = status
	h.gate.keyErr = errFake

	_, err := walkText(t, h, bodyFlow(twoGates))

	require.NoError(t, err)
	assert.Equal(t, 2, h.gate.calls)
}

func TestRecordedKey_OnlyAPassOnEveryStepThatJudgedTheKeyedTreeKeepsTheKey(t *testing.T) {
	t.Parallel()

	key := gateKey("k", gatedHead)
	pass := GateResult{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}
	red := GateResult{Passed: false, Head: gatedHead, Tree: "tree-1", Steps: []GateStep{{Name: "command", Status: "fail"}}}
	void := GateResult{Passed: false, Head: gatedHead, Tree: "tree-1", Steps: stepsUnknown}
	flagged := GateResult{Passed: true, Head: gatedHead, Tree: "tree-1", Steps: stepsUnknown}
	moved := GateResult{Passed: true, Head: rewrittenHead, Tree: "tree-1", Steps: stepsPass}

	assert.Equal(t, "k", recordedKey(pass, key))
	assert.Empty(t, recordedKey(red, key))
	assert.Empty(t, recordedKey(void, key))
	assert.Empty(t, recordedKey(flagged, key))
	assert.Empty(t, recordedKey(GateResult{Passed: false, Head: gatedHead, Tree: "tree-1", Steps: stepsPass}, key))
	assert.Empty(t, recordedKey(moved, key))
}

const rewrittenHead = "89abcdef0123456789abcdef0123456789abcdef"
