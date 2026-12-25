package claude_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

func TestUsageReader_TheCLIGetsATemporaryFolderOfItsOwnThatThePlanMayWriteAndThatIsGoneAfterTheRead(t *testing.T) {
	t.Parallel()

	cli := fake(t, "[ -d \"$CLAUDE_CODE_TMPDIR\" ] && echo present > \"$d/present\"\n"+answer)
	base := maps.Clone(cli.base)
	base["CLAUDE_CODE_TMPDIR"] = "/elsewhere"
	root := t.TempDir()
	outer := &recordingOuter{}
	runner := login(t)

	usageOf(t, claude.UsageReader{Base: base, Outer: outer, Temp: root}.Read(t.Context(), runner))

	require.Len(t, outer.plans, 1)

	temp := cli.environment(t)["CLAUDE_CODE_TMPDIR"]
	assert.Equal(t, agent.UsageTempRoot(root), filepath.Dir(temp), "the folder is the read's own, and not the one of the caller")
	assert.Equal(t, planned(t, temp), outer.plans[0].Write[len(outer.plans[0].Write)-1], "the plan may write the folder that the CLI gets")
	assert.FileExists(t, filepath.Join(cli.dir, "present"), "the folder existed while the CLI ran")
	assert.NoDirExists(t, temp, "the folder is removed when the read ends")
}

func TestUsageReader_ARootThatCannotHoldTheTemporaryFolderEndsTheReadAndTheCLINeverStarts(t *testing.T) {
	t.Parallel()

	cli := fake(t, answer)
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, fileMode))

	outer := &recordingOuter{}

	reading := claude.UsageReader{Base: cli.base, Outer: outer, Temp: file}.Read(t.Context(), login(t))

	wantUnknown(t, reading, "cannot make the temporary folder for claude in "+agent.UsageTempRoot(file))
	assert.Empty(t, outer.cmds, "the CLI never started")
	assert.NoFileExists(t, filepath.Join(cli.dir, "log"), "the CLI never ran, also not outside the enforcer")
}

func TestUsageReader_TheTemporaryFolderIsGoneAfterATimeoutACanceledContextAndAReadWithNoAnswer(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		body    string
		timeout time.Duration
		cancel  bool
	}{
		"timeout":   {body: "sleep 5\n" + answer, timeout: 300 * time.Millisecond},
		"canceled":  {body: "sleep 5\n" + answer, cancel: true},
		"no answer": {body: "exit 0\n"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cli := fake(t, tc.body)
			ctx, cancel := context.WithCancel(t.Context())

			t.Cleanup(cancel)

			if tc.cancel {
				time.AfterFunc(500*time.Millisecond, cancel)
			}

			reading := claude.UsageReader{Base: cli.base, Outer: passThrough{}, Temp: t.TempDir(), Timeout: tc.timeout}.Read(ctx, login(t))

			_, known := reading.Usage()
			assert.False(t, known, "the read ended with no usage")
			assert.NoDirExists(t, cli.environment(t)["CLAUDE_CODE_TMPDIR"], "the folder is removed when the read ends without usage")
		})
	}
}
