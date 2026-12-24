package flow

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestPassID_TwoStreamsOfOneBaseHaveTwoPassIDsAndEachKnowsItsOwn(t *testing.T) {
	t.Parallel()

	land, _ := model.RoundKey(model.StreamItem("land", testRoundBase))
	build, _ := model.RoundKey(model.StreamItem("build", testRoundBase))
	plain, _ := model.RoundKey(model.RoundItem(testRoundBase))

	pass := passID(land, 1, 2)

	assert.NotEqual(t, pass, passID(build, 1, 2))
	assert.NotEqual(t, pass, passID(plain, 1, 2))
	assert.True(t, passOfBase(land, pass))
	assert.False(t, passOfBase(build, pass), "a pass of the stream land is no pass of the stream build")
	assert.False(t, passOfBase(plain, pass), "a pass of a stream is no pass of the round of the base")

	assert.Equal(t, []string{runPrefix + "stream/land/integration/s1" + attemptMarker, passPrefix + land + attemptMarker}, runPrefixes(model.StreamItem("land", testRoundBase)))
}

func TestStreamRound_TwoStreamsOfOneBaseOpenTheirOwnPass(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	engine := h.engine(t)
	file := writeFlow(t, updateFlow)

	for _, stream := range []string{"land", "build"} {
		_, err := engine.RunFile(model.StreamItem(stream, testRoundBase), testProject, file, modeOff())
		require.NoError(t, err)

		pass := passID(model.StreamKey(stream, testRoundBase), 1, 1)

		require.True(t, waitUntil(func() bool {
			return slices.ContainsFunc(stepNamesOf(t, engine, pass), func(name string) bool { return strings.HasPrefix(name, roundPassKind) })
		}), "the stream %s opens pass 1 of its own round, and does not join the pass of the stream before it", stream)
	}
}

func TestClientJoin_AClientOnAnotherBuildIsRefusedWithTheStreamRestartText(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	item := model.StreamItem("land", testRoundBase)
	engine := h.engine(t)
	file := writeFlow(t, updateFlow)
	pass := passID(model.StreamKey("land", testRoundBase), 1, 1)

	_, err := engine.RunFile(item, testProject, file, modeOff())
	require.NoError(t, err)
	require.True(t, waitUntil(func() bool {
		return slices.ContainsFunc(stepNamesOf(t, engine, pass), func(name string) bool { return strings.HasPrefix(name, roundPassKind) })
	}), "the pass reads its pass and waits for the owner")

	in, err := pinnedInput(engine.checker, item, testProject, file, modeOff())
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	h.opts.Version = otherVersion
	h.engine(t)

	_, err = h.client(t, otherVersion).planHandle(t.Context(), in)

	require.ErrorIs(t, err, errStranded)
	require.ErrorContains(t, err, "beehest round restart "+testRoundBase+" --stream land")
	require.ErrorContains(t, err, "pass "+pass+" of "+item)
}

func TestClientJoin_AStartThatNamesAnOpenStreamPassOfAStoppedBuildIsRefusedWithTheStreamRestartText(t *testing.T) {
	t.Parallel()

	h := roundOfNoRepository(t)
	item := model.StreamItem("land", testRoundBase)
	engine := h.engine(t)
	file := writeFlow(t, updateFlow)
	pass := passID(model.StreamKey("land", testRoundBase), 1, 1)

	_, err := engine.RunFile(item, testProject, file, modeOff())
	require.NoError(t, err)
	require.True(t, waitUntil(func() bool {
		return slices.ContainsFunc(stepNamesOf(t, engine, pass), func(name string) bool { return strings.HasPrefix(name, roundPassKind) })
	}), "the pass reads its pass and waits for the owner")

	in, err := pinnedInput(engine.checker, item, testProject, file, modeOff(), RunContinues(pass))
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	h.opts.Version = otherVersion
	h.engine(t)

	_, err = h.client(t, otherVersion).planHandle(t.Context(), in)

	require.ErrorIs(t, err, errStranded)
	require.ErrorContains(t, err, "beehest round restart "+testRoundBase+" --stream land")
}

func TestCheckBase_ASpawnOfAnotherBaseNamesTheItemOfItsKindToStart(t *testing.T) {
	t.Parallel()

	stream := &script{in: ItemInput{Item: model.StreamItem("land", testRoundBase)}}

	require.NoError(t, stream.checkBase(testRoundBase))
	require.ErrorContains(t, stream.checkBase("integration/s2"), "Start the round with the item stream/land/integration/s2, or change the round base setting to integration/s1")
	assert.Equal(t, testRoundBase, stream.childBase(""), "the children of a stream are cut at its base")

	round := &script{in: ItemInput{Item: model.RoundItem(testRoundBase)}}

	require.ErrorContains(t, round.checkBase("integration/s2"), "Start the round with the item round/integration/s2, or change")
}

func TestItemFields_AStreamItemCarriesItsStreamAndARoundItemAnEmptyOne(t *testing.T) {
	t.Parallel()

	engine := &Engine{}

	fields, err := engine.itemFields(t.Context(), testProject, model.StreamItem("land", testRoundBase))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"id": "stream/land/integration/s1", "stream": "land"}, fields)

	fields, err = engine.itemFields(t.Context(), testProject, testRound)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"id": testRound, "stream": ""}, fields)
}

func TestCheckDryPass_APassOfAStreamItemIsAPassOfARound(t *testing.T) {
	t.Parallel()

	require.NoError(t, CheckDryPass(model.StreamItem("land", testRoundBase), 2))
	err := CheckDryPass("12", 2)

	require.ErrorIs(t, err, errNoSuchPass)
	require.ErrorContains(t, err, "stream/<name>/<base> with streams")
}

func TestRoundBase_ARoundBuiltinInAnItemThatIsNoRoundNamesTheStreamItemToo(t *testing.T) {
	t.Parallel()

	_, err := (&script{in: ItemInput{Item: "12"}}).roundBase("round_pass")

	require.ErrorIs(t, err, errNotARound)
	require.ErrorContains(t, err, "or of stream/<name>/<base> in a project with streams")

	base, err := (&script{in: ItemInput{Item: model.StreamItem("land", testRoundBase)}}).roundBase("round_pass")

	require.NoError(t, err)
	assert.Equal(t, "land:"+testRoundBase, base, "the round of a stream is keyed by the stream and the base")
}
