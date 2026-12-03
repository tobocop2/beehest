package flow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	engineDigest = "digest-of-the-engine"
	otherDigest  = "digest-of-the-folder-after-an-edit"
)

// clientOfConfig opens a client whose config has the given digest, over the state folder of the harness.
func clientOfConfig(t *testing.T, harness *harness, digest string) *Client {
	t.Helper()

	harness.opts.ConfigDigest = digest

	return harness.client(t, testVersion)
}

func TestJoinRun_ANewAttemptIsRefusedWhenTheEngineRunsAnotherConfig(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.ConfigDigest = engineDigest
	harness.engine(t)
	client := clientOfConfig(t, harness, otherDigest)

	joined := 0

	_, err := client.JoinRun(t.Context(), testItem, testProject, writeFlow(t, bodyFlow(joinFlow)), modeOff(), RunOnJoined(func() { joined++ }))

	require.ErrorIs(t, err, errOtherConfig)
	require.ErrorContains(t, err, "Restart beehest serve")
	require.ErrorContains(t, err, "the config folder or the BEEHEST_ environment differs", "the text names both causes")
	assert.NotContains(t, err.Error(), "BEEHEST_AGENTS", "the text names the whole overlay, not one family of it")
	assert.Empty(t, rowsOf(t, client, testItem), "the refusal comes before any run exists")
	assert.Zero(t, joined, "a refused start never says that it joined")
}

func TestJoinRun_ASameDigestEnqueuesAsBefore(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.ConfigDigest = engineDigest
	harness.engine(t)
	client := clientOfConfig(t, harness, engineDigest)

	joined := 0

	result, err := client.JoinRun(t.Context(), testItem, testProject, writeFlow(t, bodyFlow(joinFlow)), modeOff(), RunOnJoined(func() { joined++ }))

	require.NoError(t, err)
	assert.Equal(t, testItem, result.Item)
	assert.Len(t, rowsOf(t, client, testItem), 1)
	assert.Equal(t, 1, joined, "an accepted start says once that it joined")
}

func TestJoinRun_AnOpenRunIsJoinedWhenTheDigestsDiffer(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.ConfigDigest = engineDigest
	engine := harness.engine(t)
	client := clientOfConfig(t, harness, otherDigest)
	file := writeFlow(t, bodyFlow("wait(name = \"ask\", question = \"What now?\")\n"))

	started := make(chan error, 1)

	go func() {
		_, err := engine.RunFile(testItem, testProject, file, modeOff())
		started <- err
	}()

	waitOn(t, conditionOf(runOfClient(t, client), func() bool { return len(rowsOf(t, client, testItem)) == 1 }))

	joined := make(chan error, 1)

	go func() {
		_, err := client.JoinRun(t.Context(), testItem, testProject, file, modeOff())
		joined <- err
	}()

	waitOn(t, waiting[struct{}]{what: "the open run to show a question", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		infos, err := client.Status()

		return struct{}{}, err == nil && len(infos) == 1 && infos[0].Question != "", nil
	}})
	require.NoError(t, client.Reply(testItem, Reply{Text: "go on"}))

	require.NoError(t, receive(t, started))
	require.NoError(t, receive(t, joined), "an open run keeps its config and joins")
	assert.Len(t, rowsOf(t, client, testItem), 1)
}

func TestEngineInfo_TheEngineWritesTheDigestOfItsConfig(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.ConfigDigest = engineDigest
	harness.engine(t)

	same := clientOfConfig(t, harness, engineDigest)
	info, running, err := same.Engine()
	require.NoError(t, err)
	require.True(t, running)
	assert.Equal(t, engineDigest, info.Config)
}

func TestClientEngine_MarksAConfigThatDiffersFromTheEngineAndOnlyThat(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.ConfigDigest = engineDigest
	harness.engine(t)

	info, _, err := clientOfConfig(t, harness, engineDigest).Engine()
	require.NoError(t, err)
	assert.False(t, info.OtherConfig, "the same digest is no difference")

	info, _, err = clientOfConfig(t, harness, otherDigest).Engine()
	require.NoError(t, err)
	assert.Equal(t, engineDigest, info.Config, "the client reads the digest of the engine, not its own")
	assert.True(t, info.OtherConfig)
}

func TestSameConfigAsEngine_AnInfoFileThatCannotBeReadIsReported(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.engine(t)
	client := clientOfConfig(t, harness, otherDigest)
	require.NoError(t, os.WriteFile(filepath.Join(client.dir, engineInfoName), []byte("{"), 0o600))

	require.ErrorContains(t, client.sameConfigAsEngine(ItemInput{}), engineInfoName)
}

func TestSameConfigAsEngine_AClientWithNoDigestNeverReadsTheInfoFile(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.engine(t)
	client := clientOfConfig(t, harness, "")
	require.NoError(t, os.WriteFile(filepath.Join(client.dir, engineInfoName), []byte("{"), 0o600))

	require.NoError(t, client.sameConfigAsEngine(ItemInput{}), "an unreadable info file would fail a read")
}

func TestJoinRun_AStartThatReplacesIsCheckedUnderTheLockItHolds(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.ConfigDigest = engineDigest
	harness.engine(t)
	file := writeFlow(t, bodyFlow(joinFlow))

	other := clientOfConfig(t, harness, otherDigest)
	_, err := other.JoinRun(t.Context(), testItem, testProject, file, modeOff(), RunOnOpen(workflow.OnOpenReplace))

	require.ErrorIs(t, err, errOtherConfig)
	assert.Empty(t, rowsOf(t, other, testItem))

	same := clientOfConfig(t, harness, engineDigest)
	result, err := same.JoinRun(t.Context(), testItem, testProject, file, modeOff(), RunOnOpen(workflow.OnOpenReplace))

	require.NoError(t, err)
	assert.Equal(t, testItem, result.Item)
}

func TestJoinRun_ARefusedReplaceLeavesTheOpenRunAlone(t *testing.T) {
	t.Parallel()

	harness := newHarness(t)
	harness.opts.ConfigDigest = engineDigest
	engine := harness.engine(t)
	client := clientOfConfig(t, harness, otherDigest)
	file := writeFlow(t, bodyFlow("wait(name = \"ask\", question = \"What now?\")\n"))

	started := make(chan error, 1)

	go func() {
		_, err := engine.RunFile(testItem, testProject, file, modeOff())
		started <- err
	}()

	waitOn(t, waiting[struct{}]{what: "the open run to show a question", run: runOfClient(t, client), read: func() (struct{}, bool, error) {
		infos, err := client.Status()

		return struct{}{}, err == nil && len(infos) == 1 && infos[0].Question != "", nil
	}})

	_, err := client.JoinRun(t.Context(), testItem, testProject, file, modeOff(), RunOnOpen(workflow.OnOpenReplace))

	require.ErrorIs(t, err, errOtherConfig)

	rows := rowsOf(t, client, testItem)
	require.Len(t, rows, 1)
	require.NotEqual(t, dbos.WorkflowStatusCancelled, rows[0].Status, "a refused start changes nothing, so it leaves the open run open")

	require.NoError(t, client.Reply(testItem, Reply{Text: "go on"}))
	require.NoError(t, receive(t, started))
}

func TestConfigDiffers_OnlyTwoKnownDigestsThatDifferDiffer(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		mine, engine string
		want         bool
	}{
		"two_equal_digests":         {mine: "a", engine: "a", want: false},
		"two_other_digests":         {mine: "a", engine: "b", want: true},
		"a_client_with_no_digest":   {mine: "", engine: "b", want: false},
		"an_engine_with_no_digest":  {mine: "a", engine: "", want: false},
		"neither_has_a_digest":      {mine: "", engine: "", want: false},
		"a_digest_and_its_new_look": {mine: "a", engine: "a2", want: true},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, configDiffers(tc.mine, tc.engine))
		})
	}
}
