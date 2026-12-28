package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/gemini"
	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

func TestAdapters_CheckConfigAcceptsAModelServerOnARunnerOfCodexAndOfGemini(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "projects"), 0o700))

	runners := `runner(name = "c", agent = "codex", base_url = "http://127.0.0.1:4000/v1", api_key_env = "LOCAL_MODEL_KEY")
runner(name = "g", agent = "gemini", base_url = "http://127.0.0.1:4000", api_key_env = "LOCAL_MODEL_KEY")
`
	project := `project(source = "~/work/repo", base_branch = "main", gate = "true", test_report = "reports/*.xml", sandbox = "off",vars = {"runner": "c"})
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, config.RunnersFileName), []byte(runners), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "projects", "hello.star"), []byte(project), 0o600))

	env := map[string]string{"HOME": t.TempDir()}

	var out, errOut bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "config", "--config", dir}, buildInfo(env, "dev", flowFactory()), env, &out, &errOut)

	assert.Zero(t, code, "%s%s", out.String(), errOut.String())
}

// The load reads no settings file of Gemini, so a runner with a model server changes no command beside a project with no sandbox.
func TestAdapters_AGeminiModelServerStopsNoCommandThatLoadsTheConfig(t *testing.T) {
	t.Parallel()

	dir, login, state := t.TempDir(), t.TempDir(), t.TempDir()
	putFile(t, login, ".gemini/settings.json", `{"security":{"auth":{"selectedType":"oauth-personal"}}}`)
	putFile(t, dir, "projects/hello.star", `project(source = "~/work/repo", base_branch = "main", gate = "true", test_report = "reports/*.xml", sandbox = "off", vars = {"runner": "c"})`+"\n")

	env := map[string]string{"HOME": t.TempDir(), "BEEHEST_STATE_DIR": state}
	printed := func(server string, args ...string) (int, string) {
		putFile(t, dir, config.RunnersFileName, `runner(name = "c", agent = "codex")`+"\n"+`runner(name = "g", agent = "gemini", config_dir = "`+login+`"`+server+`)`+"\n")

		var out, errOut bytes.Buffer

		code := cli.Execute(context.Background(), append(args, "--config", dir), buildInfo(env, "dev", flowFactory()), env, &out, &errOut)

		return code, out.String() + errOut.String()
	}

	for _, args := range [][]string{{"check", "config"}, {"status"}, {"cancel", "12"}, {"answer", "12", "retry"}, {"resume", "12"}, {"run", "12", "hello"}} {
		wantCode, want := printed("", args...)
		code, got := printed(`, base_url = "http://127.0.0.1:4000"`, args...)

		assert.Equal(t, wantCode, code, "%v: %s", args, got)
		assert.Equal(t, want, got, args)
	}

	code, got := printed(`, base_url = "http://127.0.0.1:4000"`, "check", "config")
	assert.Zero(t, code, got)
}

// The refusal of a step with no sandbox names what to write. Each of the two forms loads word for word.
func TestAdapters_TheAdviceOfTheRefusalOfAGeminiModelServerLoads(t *testing.T) {
	t.Parallel()

	runner := model.Runner{Name: "g", BaseURL: "http://127.0.0.1:4000"}
	refused := agent.Runner{}.Run(context.Background(), agent.Spec{Adapter: gemini.New("/no/settings.json"), Runner: runner, Dir: t.TempDir(), Prompt: "p"})

	_, advice, found := strings.Cut(refused.Note, "Give the step ")
	require.True(t, found, refused.Note)
	step, advice, found := strings.Cut(advice, " in the workflow file, or set ")
	require.True(t, found, refused.Note)
	project, found := strings.CutSuffix(advice, " in the project file. Then start a new run.")
	require.True(t, found, refused.Note)

	dir := t.TempDir()
	putFile(t, dir, "prompts/a.md", "p\n")
	putFile(t, dir, "workflow.star", "def main(item):\n    agent(name = \"a\", prompt = \"prompts/a.md\", model = \"m\", "+step+")\n")
	putFile(t, dir, config.RunnersFileName, `runner(name = "c", agent = "codex")`+"\n")
	putFile(t, dir, "projects/hello.star", `project(source = "~/work/repo", base_branch = "main", gate = "true", test_report = "reports/*.xml", `+project+")\n")

	env := map[string]string{"HOME": t.TempDir(), "BEEHEST_STATE_DIR": t.TempDir()}

	for _, args := range [][]string{{"check", "workflow", filepath.Join(dir, "workflow.star")}, {"check", "config", "--config", dir}} {
		var out, errOut bytes.Buffer

		code := cli.Execute(context.Background(), args, buildInfo(env, "dev", flowFactory()), env, &out, &errOut)

		assert.Zero(t, code, "%v: %s%s", args, out.String(), errOut.String())
	}
}
