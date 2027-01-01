package claude_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/agent/claude"
)

// readPlan is the plan of a project that lists two folders, one with a space in its path, and one file.
func readPlan() agent.SandboxPlan {
	p := plan()
	p.Read = []string{"/home/o/sdk", "/srv/my tools", "/home/o/one.txt"}
	p.ReadFolders = []string{"/home/o/sdk", "/srv/my tools"}

	return p
}

func TestSandbox_EachReadFolderIsAWorkingDirectoryThatTheShellAndTheFileToolsReadAndNeverWrite(t *testing.T) {
	t.Parallel()

	for _, edits := range []bool{true, false} {
		launch := claude.New(nil).Sandbox(readPlan(), agent.LaunchInput{RunDir: "/run", Edits: edits})
		got := cacheSettingsOf(t, launch.Args)

		assert.Equal(t, []string{"--add-dir", "/home/o/sdk", "/srv/my tools"}, launch.Args[len(launch.Args)-5:len(launch.Args)-2], "each folder is one argument, and the file is none")

		for _, folder := range []string{"/home/o/sdk", "/srv/my tools"} {
			assert.Contains(t, got.Sandbox.Filesystem.AllowRead, folder)
			assert.Contains(t, got.Sandbox.Filesystem.DenyWrite, folder)
			assert.Contains(t, got.Permissions.Deny, "Edit(/"+folder+"/**)")
			assert.NotContains(t, got.Permissions.Allow, "Edit(/"+folder+"/**)")
		}

		assert.Contains(t, got.Sandbox.Filesystem.AllowRead, "/home/o/one.txt", "a single file stays in the list of the sandbox")
		assert.NotContains(t, launch.Args, "/home/o", "the folder of a single file is never opened")
	}
}

func TestSandbox_ACredentialPathStaysClosedBesideAReadFolder(t *testing.T) {
	t.Parallel()

	const inside = "/home/o/sdk/login"

	p := readPlan()
	p.Deny = append(p.Deny, inside)
	got := cacheSettingsOf(t, claude.New(nil).Sandbox(p, agent.LaunchInput{RunDir: "/run"}).Args)

	assert.Subset(t, got.Sandbox.Filesystem.DenyRead, []string{"~/", "/home/o/.ssh", "/home/o/.aws", inside})
	assert.Subset(t, got.Permissions.Deny, []string{"Read(/" + inside + "/**)", "Edit(/" + inside + "/**)", "Read(//home/o/.ssh/**)", "Edit(//home/o/.ssh/**)"})
}

func TestSandbox_AFolderThatTheRunReadsGivesItNoSettingsAndNoMemoryFile(t *testing.T) {
	t.Parallel()

	launch := claude.New(nil).Sandbox(readPlan(), agent.LaunchInput{RunDir: "/run"})
	flags, _ := settingsOf(t, launch.Args)

	assert.Equal(t, []string{"--setting-sources", "", "--strict-mcp-config"}, flags[:3])
	assert.Equal(t, "0", launch.Env["CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD"])
}
