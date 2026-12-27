package agent

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// planEnforcer starts each command as it is and keeps the plans, in order. A startErr refuses every start.
type planEnforcer struct {
	plans    []sandbox.Plan
	startErr error
}

func (*planEnforcer) Name() string { return "plan" }
func (*planEnforcer) Check() error { return nil }
func (*planEnforcer) Run(context.Context, sandbox.Plan, int, sandbox.Command) (int, error) {
	return 0, errors.ErrUnsupported
}

func (e *planEnforcer) Start(ctx context.Context, plan sandbox.Plan, _ int, cmd sandbox.Command) (*exec.Cmd, error) {
	e.plans = append(e.plans, plan)

	if e.startErr != nil {
		return nil, e.startErr
	}

	child := proc.GroupCommand(ctx, cmd.Argv[0], cmd.Argv[1:], cmd.Dir)
	child.Env, child.Stdin, child.Stdout, child.Stderr = cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr

	return child, child.Start()
}

// startAsked starts a CLI that prints answer for the question, under the confinement c, and returns the note of the run.
func startAsked(t *testing.T, c confinement, answer string) (string, error) {
	t.Helper()

	cli := filepath.Join(t.TempDir(), "cli")
	require.NoError(t, exectest.Write(cli, "#!/bin/sh\nif [ \"$1\" = config ]; then "+answer+"; fi\n"))

	ask := providerAsk{query: ProviderQuery{
		Args:    []string{"config"},
		BaseURL: func(printed, _ string) (string, error) { return printed, nil },
	}, words: []string{cli}, temp: t.TempDir(), root: t.TempDir()}

	child, stop, err := ask.starter(c)(t.Context(), exec.CommandContext(t.Context(), cli), io.Discard, io.Discard) //nolint:gosec // a script of the test
	if err != nil {
		return stop(), err
	}

	require.NoError(t, child.Wait())

	return stop(), nil
}

// The two notes of a step that gets no port of its provider, whole: a note holds no part of the base URL.
const (
	unreadNote = "beehest cannot read the host and the port in the base URL of the provider of the model, so the sandbox opens no port of this machine to the step. " +
		"If the provider is on this machine, write the whole address in the config of the CLI with no variable in it, such as http://127.0.0.1:8080/v1."
	formNote = "The base URL of the provider of the model writes its host in a form for which the sandbox opens no port. " +
		"If the provider is on this machine, write the host as 127.0.0.1 or localhost in the config of the CLI."
)

func TestWithLocalProvider_TheNoteIsTheSameTextForEachBaseURLOfItsKind(t *testing.T) {
	t.Parallel()

	for note, bases := range map[string][]string{
		unreadNote: {
			"http://127.0.0.1:${PORT}/v1", "http://localhost:${PORT}/v1", "http://127.0.0.1:x/v1", "127.0.0.1:4101/v1", "localhost:4101/v1",
			"http://${HOST}:4101/v1", "http://${NAME}.localhost:4101/v1", "${LOCAL_URL}/v1", "http:///v1", "http://user:made/up@127.0.0.1:4101/v1",
		},
		formNote: {
			"http://LOCALHOST:4101/v1", "http://localhost.:4101/v1", "http://made-up.localhost:4101/v1", "http://0.0.0.0:4101/v1", "http://[::]:4101/v1",
			"http://127.1:4101/v1", "http://2130706433:4101/v1", "http://0177.0.0.1:4101/v1", "http://127.0.0.1.:4101/v1",
			"http://10.1:4101/v1", "http://192.168.1:4101/v1", "http://192.168.001.010:4101/v1", "http://167772161:4101/v1", "http://192.168.1.20.:4101/v1",
			"http://918273645546/made-up@127.0.0.1:4101/v1",
		},
		"": {
			"", "http://192.168.1.20:4101/v1", "https://provider.test/v1", "http://localhost.provider.test:4101/v1", "http://0x7f.1:4101/v1",
		},
	} {
		for _, base := range bases {
			c, got, err := withLocalProvider(confinement{plan: sandbox.Plan{Loopback: []int{4100}}}, base)

			require.NoError(t, err, base)
			assert.Equal(t, note, got, base)
			assert.Equal(t, []int{4100}, c.plan.Loopback, base)
		}
	}
}

func TestWithLocalProvider_AVariableInThePathKeepsThePortOpen(t *testing.T) {
	t.Parallel()

	c, note, err := withLocalProvider(confinement{}, "http://127.0.0.1:4101/${NAME}/v1")

	require.NoError(t, err)
	assert.Empty(t, note)
	assert.Equal(t, []int{4101}, c.plan.Loopback)
}

func TestProviderAsk_OnlyThePortOfALocalProviderJoinsThePlanOfTheRun(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		answer string
		want   []int
		note   string
	}{
		"a provider on this machine":  {"printf http://127.0.0.1:4102", []int{4101, 4102}, ""},
		"a provider on another host":  {"printf https://provider.test", []int{4101}, ""},
		"a base URL that is no URL":   {"printf 'http://${NAME}/v1'", []int{4101}, unreadNote},
		"a base URL with no host":     {"printf made-up", []int{4101}, unreadNote},
		"localhost in capitals":       {"printf http://user:made-up@LOCALHOST:4102/v1", []int{4101}, formNote},
		"localhost with a dot":        {"printf http://localhost.:4102", []int{4101}, formNote},
		"a name below localhost":      {"printf http://m.localhost:4102", []int{4101}, formNote},
		"the unspecified address":     {"printf http://0.0.0.0:4102", []int{4101}, formNote},
		"a short address":             {"printf http://127.1:4102", []int{4101}, formNote},
		"an address on another host":  {"printf http://192.0.2.1:4102", []int{4101}, ""},
		"a question that fails":       {"echo key-of-the-owner >&2; exit 3", []int{4101}, "to the step: config: exit status 3. Run the command by hand to see what it prints."},
		"a config with no base URL":   {"exit 0", []int{4101}, ""},
		"a provider with a full path": {"printf http://localhost:4103/api", []int{4101, 4103}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			enforcer := &planEnforcer{}
			note, err := startAsked(t, confinement{enforcer: enforcer, plan: sandbox.Plan{Loopback: []int{4101}, Write: []string{"/work"}}}, tc.answer)

			require.NoError(t, err)
			require.Len(t, enforcer.plans, 2, "the question, then the run")
			assert.NotContains(t, enforcer.plans[0].Write, "/work", "the question cannot write the work folder")
			assert.True(t, enforcer.plans[0].CloseNetwork, "the question has no network")
			assert.Equal(t, tc.want, enforcer.plans[1].Loopback)
			assert.Empty(t, enforcer.plans[1].Domains)
			assert.NotContains(t, note, "made-up")
			assert.NotContains(t, note, "key-of-the-owner", "the note is stored, so it holds no text of the config")

			if tc.note == "" {
				assert.Empty(t, note)
			} else {
				assert.Contains(t, note, tc.note)
			}
		})
	}
}

func TestProviderAsk_ARunThatCannotStartNamesTheReason(t *testing.T) {
	t.Parallel()

	t.Run("a port that is no port", func(t *testing.T) {
		t.Parallel()

		enforcer := &planEnforcer{}
		_, err := startAsked(t, confinement{enforcer: enforcer}, "printf http://127.0.0.1:0")

		require.ErrorContains(t, err, `at "http://127.0.0.1:0",`)
		assert.Len(t, enforcer.plans, 1, "the run does not start")
	})

	t.Run("an enforcer that refuses", func(t *testing.T) {
		t.Parallel()

		refused := errors.New("refused")
		_, err := startAsked(t, confinement{enforcer: &planEnforcer{startErr: refused}}, "exit 0")

		require.ErrorIs(t, err, refused)
		assert.ErrorContains(t, err, "could not read the provider of the model")
	})

	t.Run("a login file that cannot be copied", func(t *testing.T) {
		t.Parallel()

		shared := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(shared, "auth.json"), 0o700))

		enforcer := &planEnforcer{}
		_, err := startAsked(t, confinement{enforcer: enforcer, login: loginFill{folder: t.TempDir(), shared: shared, seed: []string{"auth.json"}}}, "exit 0")

		require.ErrorContains(t, err, "copy auth.json of the login folder of the runner")
		assert.Empty(t, enforcer.plans, "the question does not run")
	})
}
