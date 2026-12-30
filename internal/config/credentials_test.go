package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestLoadFolder_TheWriterCredentialReachesTheProfileAsAFileOrAsACommand(t *testing.T) {
	t.Parallel()

	file, problems := loadProjectText(t, call(localProject+`, credentials = {"writer": credential(file = "~/.config/beehest/credentials/w.token")}`))
	require.Empty(t, problems)
	require.Equal(t, map[model.Role]model.Credential{model.RoleWriter: {File: "~/.config/beehest/credentials/w.token"}}, file.Credentials)

	command, problems := loadProjectText(t, call(localProject+`, credentials = {"writer": credential(command = ["security", "find-generic-password", "-w"])}`))
	require.Empty(t, problems)
	require.Equal(t, map[model.Role]model.Credential{model.RoleWriter: {Command: []string{"security", "find-generic-password", "-w"}}}, command.Credentials)

	none, problems := loadProjectText(t, call(localProject))
	require.Empty(t, problems)
	require.Nil(t, none.Credentials)
}

func TestLoadFolder_ACredentialThatIsNotExactlyOneSourceOrNotInAWriterEntryIsRefused(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ args, want string }{
		"both sources":       {`credentials = {"writer": credential(file = "a", command = ["b"])}`, "exactly one of `file` and `command`"},
		"no source":          {`credentials = {"writer": credential()}`, "exactly one of `file` and `command`"},
		"an empty file":      {`credentials = {"writer": credential(file = " ")}`, "`file` of `credential` is empty"},
		"an empty command":   {`credentials = {"writer": credential(command = [])}`, "holds no program"},
		"an empty word":      {`credentials = {"writer": credential(command = ["a", ""])}`, "holds no program or an empty word"},
		"no ci_locked":       {`credentials = {"notes": credential(file = "a")}`, "set `ci_locked = True`"},
		"a bad step name":    {`credentials = {"a/b": credential(file = "a", ci_locked = True)}`, "is not the name of a credential"},
		"a key that is text": {`credentials = {1: credential(file = "a")}`, "is not a role"},
		"a value not a call": {`credentials = {"writer": "token"}`, "want credential(...)"},
		"not a dict":         {`credentials = ["writer"]`, "want a dict"},
	} {
		_, problems := loadProjectText(t, "\n"+call(localProject+", "+test.args))

		require.NotEmpty(t, problems, name)
		require.Contains(t, problems[0].Error(), test.want, name)
	}
}

func TestLoadFolder_CILockedIsABoolOfTheCredentialThatDefaultsToFalse(t *testing.T) {
	t.Parallel()

	for args, want := range map[string]bool{`, ci_locked = True`: true, `, ci_locked = False`: false, ``: false} {
		file, problems := loadProjectText(t, call(localProject+`, credentials = {"writer": credential(file = "~/.config/beehest/credentials/w.token"`+args+`)}`))
		require.Empty(t, problems, args)
		require.Equal(t, map[model.Role]model.Credential{model.RoleWriter: {File: "~/.config/beehest/credentials/w.token", CILocked: want}}, file.Credentials, args)
	}

	for _, value := range []string{`"yes"`, `None`, `1`} {
		_, problems := loadProjectText(t, "\n"+call(localProject+`, credentials = {"writer": credential(file = "a", ci_locked = `+value+`)}`))

		require.NotEmpty(t, problems, value)
		require.Contains(t, problems[0].Error(), "ci_locked", value)
		require.Contains(t, problems[0].Error(), "want True or False", value)
	}
}

func TestLoadFolder_ACredentialBlockThatNoCredentialsArgumentHoldsIsRefusedAndNamesTheProjectCall(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, "w = credential(file = \"a\")\n"+call(localProject))

	require.NotEmpty(t, problems)
	require.Contains(t, problems[0].Error(), "builds a block that no `project` argument holds")
}

func TestCredentials_AcceptsTheTrackerRole(t *testing.T) {
	t.Parallel()

	file, problems := loadProjectText(t, call(localProject+`, credentials = {"tracker": credential(file = "~/.config/beehest/credentials/jira.token"), "writer": credential(command = ["pass", "gh"])}`))

	require.Empty(t, problems)
	require.Equal(t, map[model.Role]model.Credential{
		model.RoleTracker: {File: "~/.config/beehest/credentials/jira.token"},
		model.RoleWriter:  {Command: []string{"pass", "gh"}},
	}, file.Credentials)
}

func TestCredentials_AcceptsACredentialThatAStepAsksForByName(t *testing.T) {
	t.Parallel()

	file, problems := loadProjectText(t, call(localProject+`, credentials = {"notes": credential(file = "~/.config/beehest/credentials/notes.token", ci_locked = True)}`))

	require.Empty(t, problems)
	require.Equal(t, map[model.Role]model.Credential{"notes": {File: "~/.config/beehest/credentials/notes.token", CILocked: true}}, file.Credentials)
	require.False(t, model.Project{Credentials: file.Credentials}.HasWriter(), "a credential of a step makes no writer")
}

func TestCredentials_RefusesCILockedOnTheTrackerRole(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, "\n"+call(localProject+`, credentials = {"tracker": credential(file = "a", ci_locked = True)}`))

	require.NotEmpty(t, problems)
	require.Contains(t, problems[0].Error(), "takes no `ci_locked`")
}
