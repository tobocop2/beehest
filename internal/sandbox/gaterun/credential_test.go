package gaterun

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestSandbox_ACallWithACredentialGetsItsTokenAndANewConfigFolderAndTheOutputHidesTheToken(t *testing.T) {
	t.Parallel()

	program := &recorder{prints: "I hold step-token-value\n"}
	box := boxOver(t, program)
	box.Credential = func(project, name string) (string, error) {
		assert.Equal(t, []string{"p", "notes"}, []string{project, name})

		return "step-token-value", nil
	}

	out, code := box.Asked("p", &model.Sandbox{Credential: "notes"}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, 0, code)
	assert.NotContains(t, out, "step-token-value")
	assert.Contains(t, out, "I hold ")
	assert.Contains(t, program.cmd.Env, "GH_TOKEN=step-token-value")

	at := slices.IndexFunc(program.cmd.Env, func(pair string) bool { return filepath.Base(pair) == "gh" })
	if assert.GreaterOrEqual(t, at, 0, "the step gets a config folder of gh") {
		assert.Contains(t, program.cmd.Env, "TMPDIR="+filepath.Dir(program.cmd.Env[at][len("GH_CONFIG_DIR="):]), "the folder lies in the temporary folder of the step")
	}
}

func TestSandbox_ACallWithNoCredentialReadsNoToken(t *testing.T) {
	t.Parallel()

	program := &recorder{}
	box := boxOver(t, program)
	box.Credential = func(string, string) (string, error) {
		t.Error("the call asks for no credential")

		return "", nil
	}

	_, code := box.Asked("p", &model.Sandbox{}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

	assert.Equal(t, 0, code)
	assert.NotContains(t, program.cmd.Env, "GH_PROMPT_DISABLED=1")
}

func TestSandbox_ACallWhoseCredentialCannotBeReadStartsNothing(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		read func(project, name string) (string, error)
		want string
	}{
		"a project without it":      {func(string, string) (string, error) { return "", errors.New("no such credential") }, "no such credential"},
		"a build that wires no one": {nil, errNoCredentials.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			program := &recorder{}
			box := boxOver(t, program)
			box.Credential = test.read

			out, code := box.Asked("p", &model.Sandbox{Credential: "notes"}).Run(t.Context(), "p", t.TempDir(), []string{"true"}, nil, 0)

			assert.Equal(t, model.SandboxFailed, code)
			assert.Contains(t, out, test.want)
			assert.False(t, program.ran)
		})
	}
}
