package model_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestParseSandboxMode_NamesOnAndOffAndRefusesTheRest(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"on", "off"} {
		mode, err := model.ParseSandboxMode(name)
		require.NoError(t, err)
		assert.Equal(t, model.SandboxMode(name), mode)
	}

	_, err := model.ParseSandboxMode("yes")
	require.ErrorIs(t, err, model.ErrUnknownSandboxMode)
}

func TestProject_OnlyAProjectThatSaysOnRunsTheSandboxByDefault(t *testing.T) {
	t.Parallel()

	assert.True(t, model.Project{Sandbox: model.SandboxOn}.SandboxByDefault())
	assert.False(t, model.Project{Sandbox: model.SandboxOff}.SandboxByDefault())
	assert.False(t, model.Project{}.SandboxByDefault())
}

func TestProject_ARunStoresOnOrOffAndAnUnsetKeyStoresOff(t *testing.T) {
	t.Parallel()

	assert.Equal(t, model.SandboxOn, model.Project{Sandbox: model.SandboxOn}.RunSandboxMode())
	assert.Equal(t, model.SandboxOff, model.Project{Sandbox: model.SandboxOff}.RunSandboxMode())
	assert.Equal(t, model.SandboxOff, model.Project{}.RunSandboxMode())
}

func TestCheckNetwork_AcceptsDomainNamesAndRefusesEverythingElse(t *testing.T) {
	t.Parallel()

	require.NoError(t, model.CheckNetwork([]string{"api.example.org", "*.example.org", "a-b.example.co.uk"}))

	for _, bad := range []string{"", "*", "localhost", "https://example.org", "example.org/path", "example.org:443", "exa mple.org", "-a.example.org"} {
		require.Error(t, model.CheckNetwork([]string{bad}), bad)
	}
}

func TestCheckSkill_AcceptsAFolderNameAndRefusesAPath(t *testing.T) {
	t.Parallel()

	for _, good := range []string{"your-review-skill", "review_2", "v1.2"} {
		require.NoError(t, model.CheckSkill(good), good)
	}

	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "/abs", ".hidden", "-dash", "has space", "beehest-skills:review"} {
		require.ErrorContains(t, model.CheckSkill(bad), "is not the name of a skill", bad)
	}
}

func TestCheckAllowWrite_RefusesAnEmptyPathAndAParentReference(t *testing.T) {
	t.Parallel()

	require.NoError(t, model.CheckAllowWrite([]string{"out", "/abs/path", "~/cache"}))
	require.Error(t, model.CheckAllowWrite([]string{""}))
	require.Error(t, model.CheckAllowWrite([]string{"  "}))
	require.Error(t, model.CheckAllowWrite([]string{"../up"}))
}

func TestCheckAllowWrite_RefusesWhatTheDesignKeepsClosedAtAnyDepth(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{
		".git", ".git/hooks", "app/.git/hooks", ".claude", "sub/.claude/settings.json", ".husky", ".githooks/pre-commit",
		".env", "app/.env", "config/.env.production", ".envrc", "/work/tree/.git", "~/.ssh", "~/.ssh/keys", "~/.claude.json", "~/.cargo/credentials.toml",
		"~/.config/beehest/state", "~/Library/Keychains", "~", "~/",
	} {
		require.Error(t, model.CheckAllowWrite([]string{bad}), bad)
	}

	for _, good := range []string{"out", "app/.github", "environment", "~/.config/other", "~/cache", "/var/data", ".gitignore", ".cargo/registry"} {
		require.NoError(t, model.CheckAllowWrite([]string{good}), good)
	}
}

func TestCheckAllowWrite_ComparesNamesWithoutCase(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{".Git/hooks", ".GIT", ".CLAUDE", ".Husky", "sub/.GitHooks", ".ENV", "app/.Env.local", "~/.SSH", "~/.Config/Beehest/x", "~/.CLAUDE.json"} {
		require.Error(t, model.CheckAllowWrite([]string{bad}), bad)
	}

	for _, bad := range []string{".Env", "app/.ENV", "~/.SSH", "~/.Claude.json"} {
		require.Error(t, model.CheckSandboxRead([]string{bad}), bad)
	}

	assert.Equal(t, ".Git", model.ClosedPart("x/.Git/hooks"))
}

func TestCheckSandboxRead_RefusesTheFileSystemTheHomeFolderAndCredentials(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"/", "~", "~/", "~/.ssh", "~/.ssh/id_ed25519", "~/.config", "~/.claude.json", "/opt/app/.env", "~/Library"} {
		require.Error(t, model.CheckSandboxRead([]string{bad}), bad)
	}

	require.NoError(t, model.CheckSandboxRead([]string{"/opt/tools", "~/sdk", "~/.config/other", "/srv/environment"}))
	require.NoError(t, model.CheckSandboxRead(nil))
}

func TestEnvOpenNames_AreEnvNamesAndPlainNames(t *testing.T) {
	t.Parallel()

	names := model.EnvOpenNames()
	require.NotEmpty(t, names)

	for _, name := range names {
		assert.Equal(t, name, strings.ToLower(name), "a name is written in lower case, and the match ignores case")
		assert.Equal(t, name, model.EnvPart(name), "the name starts with the credential file prefix, so a deny pattern names it")
		assert.NotEqual(t, model.EnvPrefix, name, "the secret file .env is never open")
		assert.NotContains(t, name, "/")
		assert.False(t, strings.ContainsAny(name, `\*?[]{}`), "the name holds no glob character")
	}
}

func TestEnvOpenNames_ListTheNamesTheOwnerChose(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{".env.example", ".env.sample", ".env.template", ".env.dist"}, model.EnvOpenNames())
}

func TestCheckGateEnv_AcceptsNamesAndRefusesAPairAndANameThatNoGateGets(t *testing.T) {
	t.Parallel()

	logins := []string{"AGENT_LOGIN"}
	require.NoError(t, model.CheckGateEnv([]string{"JAVA_HOME", "_x", "DATABASE_URL", "SONAR_TOKEN"}, logins))

	for _, bad := range []string{"", "JAVA_HOME=/opt/secret-value", "A B", "1A", "A-B", "A\nB"} {
		err := model.CheckGateEnv([]string{"JAVA_HOME", bad}, logins)
		require.ErrorContains(t, err, "entry 2 of gate_env is not the name of a variable", bad)
		require.NotContains(t, err.Error(), "secret-value", "a value never reaches the message")
	}

	for _, name := range append(model.StepDeniedEnv(), "GITHUB_ENTERPRISE_TOKEN", "AGENT_LOGIN") {
		require.ErrorContains(t, model.CheckGateEnv([]string{name}, logins), "gate_env lists "+name)
	}
}
