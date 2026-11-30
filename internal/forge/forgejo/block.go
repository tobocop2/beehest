package forgejo

import (
	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// The block of the project file that holds the address of the instance, and its one key.
const (
	BlockName = "forgejo"
	BlockURL  = "url"
)

// Block returns the schema of the forgejo block: the https address of the instance, which the project must give.
func Block() config.Block {
	return config.Block{Name: BlockName, Args: []config.Arg{{Key: BlockURL}}}
}

// WorkflowDirs returns the folders of CI files that the instance reads. A token that changes a file in one of them can change CI.
func WorkflowDirs() []string {
	return []string{".forgejo/workflows/", ".gitea/workflows/", ".github/workflows/"}
}

// FromBlock returns the forge of repo on the instance that the block names, with the token of the writer role.
func FromBlock(block *model.Block, repo, token string) (*Forge, error) {
	address, given := block.Text(BlockURL)
	if !given {
		return nil, forge.Refuse("The project must name the instance: forgejo(url = \"https://git.example\").")
	}

	return New(address, repo, token, nil)
}
