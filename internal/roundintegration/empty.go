package roundintegration

import (
	"context"

	"github.com/tobocop2/beehest/internal/forge"
)

// emptyBranch reports whether the round branch holds no commit that the trunk lacks, so no pull request can open.
// A branch that is not on the remote is a refusal that says to push it. A failed read of the branch or of the count is an error with the reason of the forge.
func emptyBranch(ctx context.Context, host Forge, req Request) (bool, error) {
	_, found, err := host.BranchRef(ctx, req.Base)
	if err != nil {
		return false, err
	}

	if !found {
		return false, forge.Refuse("cannot open the integration pull request: the branch %s is not on the remote. Push the branch first", req.Base)
	}

	ahead, err := host.CommitsAhead(ctx, req.Into, req.Base)

	return ahead == 0 && err == nil, err
}
