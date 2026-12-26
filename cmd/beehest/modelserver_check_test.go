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
