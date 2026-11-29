package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

const gitlabTail = `tracker = "local", forge = "gitlab", base_branch = "main", gate = "g", test_report = "r.xml"`

func TestLoadFolder_AGitlabProjectKeepsSubgroupsAndTheHost(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(`repo = "group/sub/project", forge_host = "git.example.com:8443", `+gitlabTail))

	require.Empty(t, problems)
	require.Equal(t, "group/sub/project", project.Repo)
	require.Equal(t, "git.example.com:8443", project.ForgeHost)
	require.Contains(t, project.Tools, "glab")
}

func TestLoadFolder_AGitlabProjectWithNoHostKeepsNone(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(`repo = "group/project", `+gitlabTail))

	require.Empty(t, problems)
	require.Empty(t, project.ForgeHost)
}

func TestLoadFolder_ABadGitlabProjectIsRefused(t *testing.T) {
	t.Parallel()

	const github = `tracker = "github", forge = "github", base_branch = "main", gate = "g", test_report = "r.xml"`

	tests := []struct {
		name  string
		text  string
		words string
	}{
		{"one_word_repo", call(`repo = "project", ` + gitlabTail), "`repo` must be written owner/name"},
		{"empty_subgroup", call(`repo = "group//project", ` + gitlabTail), "no empty part"},
		{"host_with_a_scheme", call(`repo = "g/p", forge_host = "https://git.example.com", ` + gitlabTail), "`forge_host` must be a host name"},
		{"host_with_a_path", call(`repo = "g/p", forge_host = "git.example.com/x", ` + gitlabTail), "`forge_host` must be a host name"},
		{"host_on_a_forge_that_has_none", call(`repo = "o/n", forge_host = "git.example.com", ` + github), "does not take it"},
		{"subgroups_on_github", call(`repo = "a/b/c", ` + github), "`repo` must be written owner/name"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, tc.text)

			require.Len(t, problems, 1)
			require.ErrorIs(t, problems[0], config.ErrRefused)
			require.ErrorContains(t, problems[0], tc.words)
		})
	}
}
