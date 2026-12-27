package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/cli"
	"github.com/tobocop2/beehest/internal/config"
)

func TestAdapters_CheckConfigAcceptsAModelServerOnARunnerOfCodexAndOfGemini(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "projects"), 0o700))

	login := t.TempDir()
	putFile(t, login, ".gemini/settings.json", `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`)

	runners := `runner(name = "c", agent = "codex", base_url = "http://127.0.0.1:4000/v1", api_key_env = "LOCAL_MODEL_KEY")
runner(name = "g", agent = "gemini", config_dir = "` + login + `", base_url = "http://127.0.0.1:4000", api_key_env = "LOCAL_MODEL_KEY")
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

func TestAdapters_CheckConfigAndARunRefuseAGeminiModelServerThatAStepWithNoSandboxCannotCall(t *testing.T) {
	t.Parallel()

	dir, login := t.TempDir(), t.TempDir()
	putFile(t, login, ".gemini/settings.json", `{"security":{"auth":{"selectedType":"oauth-personal"}}}`)
	putFile(t, dir, config.RunnersFileName, `runner(name = "g", agent = "gemini", config_dir = "`+login+`", base_url = "http://127.0.0.1:4000")`+"\n")

	project := filepath.Join(dir, "projects", "hello.star")
	sandbox := func(mode string) {
		putFile(t, dir, "projects/hello.star", `project(source = "~/work/repo", base_branch = "main", gate = "true", test_report = "reports/*.xml", sandbox = "`+mode+`", vars = {"runner": "g"})`+"\n")
	}
	env := map[string]string{"HOME": t.TempDir(), "BEEHEST_STATE_DIR": t.TempDir()}
	execute := func(args ...string) (int, string) {
		var out, errOut bytes.Buffer

		code := cli.Execute(context.Background(), append(args, "--config", dir), buildInfo(env, "dev", flowFactory()), env, &out, &errOut)

		return code, out.String() + errOut.String()
	}

	sandbox("off")

	for _, args := range [][]string{{"check", "config"}, {"run", "item", "hello"}} {
		code, printed := execute(args...)

		assert.NotZero(t, code, "%v: %s", args, printed)
		assert.Contains(t, printed, project+` sets sandbox = "off", and runner g: a step with no sandbox does not start.`, args)
		assert.Contains(t, printed, filepath.Join(login, ".gemini", "settings.json"), args)
	}

	sandbox("on")
	code, printed := execute("check", "config")
	assert.Zero(t, code, printed)

	sandbox("off")
	putFile(t, login, ".gemini/settings.json", `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`)
	code, printed = execute("check", "config")
	assert.Zero(t, code, printed)
}

func TestAdapters_CheckConfigReadsTheDefaultConfigFolderOfARunnerOfGemini(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	putFile(t, dir, config.RunnersFileName, `runner(name = "g", agent = "gemini", base_url = "http://127.0.0.1:4000")`+"\n")
	putFile(t, dir, "projects/hello.star", `project(source = "~/work/repo", base_branch = "main", gate = "true", test_report = "reports/*.xml", sandbox = "off", vars = {"runner": "g"})`+"\n")

	env := map[string]string{"HOME": home}

	var out, errOut bytes.Buffer

	code := cli.Execute(context.Background(), []string{"check", "config", "--config", dir}, buildInfo(env, "dev", flowFactory()), env, &out, &errOut)

	assert.NotZero(t, code)
	assert.Contains(t, out.String()+errOut.String(), filepath.Join(home, ".gemini", "settings.json"))
}
