package gitlab_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/gitlab"
	"github.com/tobocop2/beehest/internal/model"
)

func TestNew_AcceptsGroupsAndSubgroupsAndRefusesOneWord(t *testing.T) {
	t.Parallel()

	for _, good := range []string{"group/project", "group/sub/project", "a/b/c/d"} {
		_, err := gitlab.New(good, "", &fakeGlab{})
		require.NoError(t, err, good)
	}

	for _, bad := range []string{"", "project", "group//project", "group/pro ject", "/project"} {
		_, err := gitlab.New(bad, "", &fakeGlab{})
		require.Error(t, err, bad)

		var refused *forge.Error

		require.ErrorAs(t, err, &refused, bad)
	}
}

func TestCloneURL_NamesTheHostAndTheWholePath(t *testing.T) {
	t.Parallel()

	f, err := gitlab.New(repo, "git.example.com", &fakeGlab{})
	require.NoError(t, err)
	assert.Equal(t, "https://git.example.com/group/sub/project.git", f.CloneURL())
	assert.Equal(t, "https://gitlab.com/group/sub/project.git", newForge(t, &fakeGlab{}).CloneURL())
}

func TestDoesNotDeclareTheAbilitiesGitLabLacks(t *testing.T) {
	t.Parallel()

	f := newForge(t, &fakeGlab{})

	for _, missing := range []forge.Ability{forge.AbilityStacks, forge.AbilityBoards, forge.AbilityQueue} {
		assert.False(t, forge.Has(f, missing), string(missing))
	}
}

func TestPostStatus_RefusesBeforeGlabRunsWhenTheCommitIsShort(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	err := newForge(t, run).PostStatus(t.Context(), model.CommitStatus{SHA: "abc123", Context: "beehest/gate", State: model.StatusSuccess})
	require.Error(t, err)
	assert.Empty(t, run.Calls)
	assert.False(t, strings.Contains(err.Error(), "dispatch"))
}
