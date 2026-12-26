package gemini_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/landlock"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

// TestMain also serves as the helper that Landlock starts inside the sandbox.
func TestMain(m *testing.M) {
	if code, helper := landlock.RunHelper(os.Args, os.Stderr); helper {
		os.Exit(code)
	}

	os.Exit(m.Run())
}

// machineEnforcer returns the enforcer that confines a whole CLI on this machine, and skips on a machine with none.
func machineEnforcer(t *testing.T) sandbox.Enforcer {
	t.Helper()

	var enforcer sandbox.Enforcer

	switch runtime.GOOS {
	case "darwin":
		enforcer = seatbelt.New()
	case "linux":
		enforcer = landlock.New()
	default:
		t.Skip("no enforcer confines a whole CLI on " + runtime.GOOS)
	}

	if err := enforcer.Check(); err != nil {
		t.Skipf("%s cannot run on this machine: %v", enforcer.Name(), err)
	}

	return enforcer
}

// answering starts a server on the loopback address that answers every request with word, and returns its address.
func answering(t *testing.T, word string) string {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(word)) }))
	t.Cleanup(server.Close)

	return server.URL
}

func TestRun_AConfinedStepReachesThePortOfItsModelServerAndNoOtherPort(t *testing.T) {
	t.Parallel()

	for name, network := range map[string][]string{
		"a step with no network":      nil,
		"a step with a network list": {"api.example.org"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			enforcer := machineEnforcer(t)
			served, other := answering(t, "model-server"), answering(t, "other-server")

			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			temp, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)

			script := "#!/bin/sh\n" +
				"if [ \"$1\" = \"--version\" ]; then echo 0.72.0; exit 0; fi\ncat > /dev/null\n" +
				"curl -sS -m 10 \"$GOOGLE_GEMINI_BASE_URL\" >&2; echo >&2\n" +
				"curl -sS -m 10 " + other + " >&2 || echo second-port-closed >&2\n"
			require.NoError(t, exectest.Write(filepath.Join(dir, "gemini"), script))

			result := agent.Runner{}.Run(context.Background(), agent.Spec{
				Adapter: gemini.New(noFile), Runner: model.Runner{Name: "r", Agent: gemini.Name, ConfigDir: dir, BaseURL: served},
				ConfigFolder: dir, Dir: dir, Prompt: "go", Env: map[string]string{"PATH": dir + ":/bin:/usr/bin"},
				Sandbox: &agent.SandboxPlan{Work: dir, Temp: temp, Network: network}, Enforcer: enforcer,
			})

			assert.Contains(t, result.Stderr, "model-server", result.Note)
			assert.Contains(t, result.Stderr, "second-port-closed", result.Note)
			assert.NotContains(t, result.Stderr, "other-server")
		})
	}
}
