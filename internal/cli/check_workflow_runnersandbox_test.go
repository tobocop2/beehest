package cli_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

func TestCheckWorkflow_TheHelpSaysThatTheDryRunJudgesTheSandbox(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "workflow", "--help"}, cli.BuildInfo{Version: "x"}, map[string]string{}, &stdout, &stderr)

	require.Equal(t, 0, code, stderr.String())
	assert.Contains(t, stdout.String(), "The dry run also refuses a step whose sandbox stops its runner or its fallback runner on this machine")
}

func TestCheckWorkflow_TheDryRunAsksTheSandboxCheckForTheRunnersOfTheConfig(t *testing.T) {
	t.Parallel()

	const (
		both  = "runner(name = \"ok\", agent = \"claude\")\nrunner(name = \"bad\", agent = \"claude\")\n"
		bad   = "runner(name = \"bad\", agent = \"claude\")\n"
		named = `runner = "bad"`
	)

	cases := map[string]struct {
		runners, call, want string
	}{
		"a named runner":                        {both, named, "the runner bad cannot run this step: refused bad in near"},
		"a runner that the config lacks":        {both, `runner = "gone"`, ""},
		"no runner, and one that can":           {both, "", ""},
		"no runner, and none that can":          {bad, "", "no runner of the config can run this step: refused bad in near"},
		"the fallback":                          {both, `runner = "ok", fallback = {"model": "f", "runner": "bad", "free": True}`, "the fallback runner bad cannot run this step: refused bad"},
		"no runner in a config with no runners": {"", "", ""},
	}

	refuse := func(project config.Project, runner model.Runner, boxed bool) string {
		if boxed && runner.Name == "bad" {
			return "refused bad in " + project.Name
		}

		return ""
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			writeConfig(t, dir, "runners.star", c.runners)
			writeConfig(t, dir, "projects/near.star", boxedLocalProject)
			writeConfig(t, dir, "a.md", "hello\n")
			writeConfig(t, dir, "workflow.star", "def main(item):\n    agent(model = \"m\", prompt = \"a.md\", name = \"a\", "+c.call+")\n")

			var stdout, stderr bytes.Buffer

			args := []string{"check", "workflow", "--dry-run", "--config", dir, "--project", "near", filepath.Join(dir, "workflow.star")}
			info := cli.BuildInfo{Modules: modules(), Registry: registry(), RunnerSandbox: refuse, Version: "x"}
			code := cli.Execute(context.Background(), args, info, map[string]string{}, &stdout, &stderr)

			if c.want == "" {
				require.Equal(t, 0, code, "%s%s", stdout.String(), stderr.String())

				return
			}

			require.Equal(t, 1, code, "%s%s", stdout.String(), stderr.String())
			assert.Contains(t, stdout.String(), c.want)
		})
	}
}
