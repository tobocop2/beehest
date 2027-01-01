package merge

import (
	"context"
	"fmt"

	"github.com/tobocop2/beehest/internal/model"
)

// BanReads is what a round reads to learn whether its base accepts a merge commit. MergeBans returns the bans that it read, also beside the error of a read that failed.
type BanReads interface {
	MergeBans(ctx context.Context, branch string) ([]model.MergeBan, error)
}

// RefuseMergeBans is the refusal of a base that does not accept a merge commit. It names each rule and what to change, and again says what to do after that.
// The result is nil for a base with no ban.
func RefuseMergeBans(base string, bans []model.MergeBan, again string) error {
	if len(bans) == 0 {
		return nil
	}

	lines := []string{fmt.Sprintf("REFUSE: the base %s does not accept a merge commit, and beehest merges with a merge commit only.", base)}
	for _, ban := range bans {
		lines = append(lines, banned(ban, base))
	}

	return refuse(lines...).then(again).err()
}

// banned names one rule that keeps a merge commit off the base, and what to change.
func banned(ban model.MergeBan, base string) string {
	switch ban {
	case model.MergeBanRepository:
		return "        The repository does not allow merge commits. Allow them in the settings of the repository."
	case model.MergeBanMethods:
		return fmt.Sprintf("        A ruleset on %s does not list `merge` in its allowed merge methods. Add `merge` to them, or give the round a base that the ruleset does not match.", base)
	case model.MergeBanLinear:
	}

	return fmt.Sprintf("        A rule on %s requires a linear history. Remove it from the branch protection and the rulesets, or give the round a base that the rule does not match.", base)
}
