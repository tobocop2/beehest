package flow

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// noSandboxOnX refuses the runner x for a step with a sandbox, and a call that names no runner.
func noSandboxOnX(runner string, boxed bool) string {
	if boxed && (runner == "x" || runner == "") {
		return `x has no sandbox. Set sandbox = "off" in the project.`
	}

	return ""
}

func TestDryRun_ARunnerThatCannotRunTheSandboxOfTheStepFailsTheRun(t *testing.T) {
	t.Parallel()

	const (
		toX      = `fallback = {"model": "free", "runner": "x", "free": True}`
		toY      = `fallback = {"model": "free", "runner": "y", "free": True}`
		toZ      = `fallback = {"model": "free", "runner": "z", "free": True}`
		keyword  = `sandbox = sandbox(network = [])`
		ownStays = "The call sets sandbox itself"
	)

	cases := map[string]struct {
		call string
		mode model.SandboxMode
		want []string
	}{
		"the fallback":                    {`runner = "y", ` + toX, model.SandboxOn, []string{"the fallback runner x cannot run this step: x has no sandbox"}},
		"the fallback with no sandbox":    {`runner = "y", ` + toX, model.SandboxOff, nil},
		"the runner":                      {`runner = "x", ` + toY, model.SandboxOn, []string{"the runner x cannot run this step: x has no sandbox"}},
		"the runner with no sandbox":      {`runner = "x"`, model.SandboxOff, nil},
		"a call with no runner":           {toY, model.SandboxOn, []string{"no runner of the config can run this step: x has no sandbox"}},
		"a runner that the sandbox suits": {`runner = "y", ` + toZ, model.SandboxOn, nil},
		"the sandbox of the call":         {`runner = "x", ` + keyword, model.SandboxOff, []string{"the runner x cannot run this step", ownStays}},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file := dryFile(t, bodyFlow(`agent(model = "m", prompt = "a.md", name = "a", `+c.call+")\n"))
			require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(file), "a.md"), []byte("hello\n"), 0o600))

			var out bytes.Buffer

			err := DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &out, WithSandbox(c.mode), WithSandboxCheck(noSandboxOnX))

			if c.want == nil {
				require.NoError(t, err, out.String())

				return
			}

			require.Error(t, err, out.String())

			for _, want := range c.want {
				assert.Contains(t, out.String(), want)
			}

			if len(c.want) == 1 {
				assert.NotContains(t, out.String(), ownStays)
			}
		})
	}
}
