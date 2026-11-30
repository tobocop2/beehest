package forgejo

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestBlock_DeclaresTheUrlKeyOfTheForgejoCall(t *testing.T) {
	t.Parallel()

	block := Block()
	assert.Equal(t, "forgejo", block.Name)
	require.Len(t, block.Args, 1)
	assert.Equal(t, "url", block.Args[0].Key)
	assert.False(t, block.Args[0].Optional)
}

func TestWorkflowDirs_NameTheFoldersOfTheInstance(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{".forgejo/workflows/", ".gitea/workflows/", ".github/workflows/"}, WorkflowDirs())
}

func TestFromBlock_BuildsTheForgeOfTheAddressOrRefuses(t *testing.T) {
	t.Parallel()

	block := model.NewBlock("p.toml:1", []model.BlockEntry{model.TextEntry(BlockURL, "https://git.example")})

	built, err := FromBlock(block, "o/n", "tok")
	require.NoError(t, err)
	assert.Equal(t, "https://git.example/o/n.git", built.CloneURL())

	_, err = FromBlock(nil, "o/n", "tok")
	require.ErrorContains(t, err, "must name the instance")

	_, err = FromBlock(block, "bad", "tok")
	require.ErrorContains(t, err, "owner/name")
}
