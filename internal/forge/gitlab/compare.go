package gitlab

import (
	"context"
	"net/url"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// comparison is the answer of the compare read: the commits that the second ref holds and the first lacks.
type comparison struct {
	Commits        []struct{} `json:"commits"`
	CompareTimeout bool       `json:"compare_timeout"`
}

// Compare reads how a commit stands to a branch. AheadBy counts the commits of the branch that the commit lacks, and BehindBy the commits of the commit that the branch lacks.
// A comparison that timed out is an error.
func (f *Forge) Compare(ctx context.Context, commit, base string) (model.Comparison, error) {
	ahead, err := f.commitsBetween(ctx, commit, base)
	if err != nil {
		return model.Comparison{}, err
	}

	behind, err := f.commitsBetween(ctx, base, commit)
	if err != nil {
		return model.Comparison{}, err
	}

	return model.Comparison{Status: statusOf(ahead, behind), AheadBy: ahead, BehindBy: behind}, nil
}

// commitsBetween counts the commits that "to" holds and "from" lacks.
func (f *Forge) commitsBetween(ctx context.Context, from, to string) (int, error) {
	query := url.Values{"from": {from}, "to": {to}}

	answer, err := read[comparison](ctx, f, f.projectPath("/repository/compare?"+query.Encode()))
	if err != nil {
		return 0, refuse(err, "cannot compare %s with %s", from, to)
	}

	if answer.CompareTimeout {
		return 0, forge.Refuse("the comparison of %s with %s timed out, so it says nothing", from, to)
	}

	return len(answer.Commits), nil
}

// statusOf names the comparison as the engine reads it.
func statusOf(ahead, behind int) string {
	switch {
	case ahead == 0 && behind == 0:
		return "identical"
	case behind == 0:
		return "ahead"
	case ahead == 0:
		return "behind"
	}

	return "diverged"
}
