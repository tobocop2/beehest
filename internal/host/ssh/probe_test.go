package ssh_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/host/link"
	"github.com/tobocop2/beehest/internal/host/ssh"
	"github.com/tobocop2/beehest/internal/host/sshtest"
)

func TestProbe_RunsTheScriptAsAUnitThatItWaitsForAndKeepsNothing(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Say = map[string]string{"systemd-run --user --wait": "beehest-checked\n"}
	h, _, _ := newHost(t, m, config())

	out, err := h.Probe(t.Context(), "command -v yq")

	require.NoError(t, err)
	assert.Equal(t, "beehest-checked\n", out)

	words := strings.Join(m.Calls[len(m.Calls)-1], " ")
	assert.Contains(t, words, "--wait --pipe --quiet --collect")
	assert.Contains(t, words, "printf %s "+base64.StdEncoding.EncodeToString([]byte("command -v yq"))+" | base64 -d")
	assert.NotContains(t, words, "--remain-after-exit")
	assert.Empty(t, m.Units, "a probe is no job")

	for _, call := range m.Calls {
		assert.NotEqual(t, "mkdir", call[0], "a probe makes no folder on the host")
	}
}

func TestProbe_AHostThatDoesNotAnswerIsNotReached(t *testing.T) {
	t.Parallel()

	offline := sshtest.New(hosttest.Unreachable)
	drops := sshtest.New(hosttest.Working)
	drops.DropAll = "systemd-run"

	for name, m := range map[string]*sshtest.Machine{"no route": offline, "dropped at the run": drops} {
		h, _, _ := newHost(t, m, config())

		_, err := h.Probe(t.Context(), "true")

		require.ErrorIs(t, err, link.ErrDropped, name)
		require.ErrorContains(t, err, "was not reached", name)
	}
}

func TestProbe_AScriptThatFailsIsAFailureAndNotAnAnswer(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	m.Fail = map[string]int{"systemd-run": 1}
	h, _, _ := newHost(t, m, config())

	_, err := h.Probe(t.Context(), "false")

	require.ErrorIs(t, err, link.ErrCommand)
}

func TestProbe_AHostDeclaredCredentialsNoneThatGetsTheAgentIsRefusedBeforeAnyCallReachesIt(t *testing.T) {
	t.Parallel()

	m := sshtest.New(hosttest.Working)
	h, err := ssh.New("gates", declaredNone(), &hosttest.SSHConfig{Answer: "forwardagent yes\nforwardx11 no\n", Next: m.SSH()})
	require.NoError(t, err)

	_, err = h.Probe(t.Context(), "true")

	require.ErrorIs(t, err, link.ErrConfig)
	assert.Empty(t, m.Calls, "no call reaches the machine")
}
