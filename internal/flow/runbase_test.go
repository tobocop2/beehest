package flow

import (
	"errors"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunBase_EachRunRefreshesTheBaseOnceAndAResumeKeepsIt(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	refreshed := &ensureLog{}
	h.trees.refreshed = refreshed
	h.flowIs(t, bodyFlow(`command(run = ["x"])`))
	h.commands.reply = func(CommandRequest) (CommandOutput, error) { return CommandOutput{}, errors.New("the step broke") }
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "the step broke")
	require.Equal(t, []string{testItem + " "}, refreshed.all())

	h.commands.reply = nil

	_, err = resumeAndJoin(t, engine, client)
	require.NoError(t, err)
	assert.Equal(t, []string{testItem + " "}, refreshed.all(), "the resume replays the first step")

	_, err = engine.Run(testItem, testProject)
	require.NoError(t, err)
	assert.Equal(t, []string{testItem + " ", testItem + " "}, refreshed.all())
}

func TestRunBase_ARunRefreshesTheBaseThatTheLastRunOfTheItemNamed(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	refreshed := &ensureLog{}
	h.trees.refreshed = refreshed
	h.flowIs(t, bodyFlow(`command(run = ["x"])`))
	engine := h.engine(t)
	client := h.client(t, testVersion)
	earlier := runID(testItem, 1)
	enqueueRun(t, client, earlier, ItemInput{Item: testItem, Project: testProject, Base: "integration/s1"}, testVersion)
	require.NoError(t, dbos.CancelWorkflow(engine.ctx, earlier))

	_, err := engine.Run(testItem, testProject)

	require.NoError(t, err)
	assert.Equal(t, []string{testItem + " integration/s1"}, refreshed.all())
}

func TestRunBase_ABaseThatCannotBeFetchedStopsTheRunBeforeAnyStepAndAResumeFetchesAgain(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	refreshed := &ensureLog{}
	h.trees.refreshed, h.trees.refreshErr = refreshed, errFake
	h.flowIs(t, bodyFlow(`command(run = ["x"])`))
	engine := h.engine(t)
	client := h.client(t, testVersion)

	_, err := engine.Run(testItem, testProject)
	require.ErrorContains(t, err, "start item "+testItem)
	require.ErrorContains(t, err, errFake.Error())
	assert.Empty(t, h.commands.ran())

	h.trees.refreshErr = nil

	_, err = resumeAndJoin(t, engine, client)
	require.NoError(t, err)
	assert.Len(t, refreshed.all(), 2)
	assert.Len(t, h.commands.ran(), 1)
}
