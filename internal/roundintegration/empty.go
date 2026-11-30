package roundintegration

import (
	"context"

	"github.com/tobocop2/beehest/internal/forge"
)

// emptyBranch reports whether the round branch holds no commit that the trunk lacks; a missing branch is a refusal, a failed read an error.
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
