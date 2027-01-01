package github

import (
	"context"
	"errors"
	"slices"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	ruleTypeLinear = "required_linear_history"
	// methodMerge is the merge method that makes a merge commit, as the pull request rule of a ruleset writes it.
	methodMerge = "merge"

	mergeCommitQuery   = "query($o:String!,$n:String!){repository(owner:$o,name:$n){mergeCommitAllowed}}"
	linearHistoryQuery = "query($o:String!,$n:String!,$r:String!){repository(owner:$o,name:$n){ref(qualifiedName:$r){refUpdateRule{requiresLinearHistory}}}}"
)

// mergeCommitAnswer is the answer of mergeCommitQuery.
type mergeCommitAnswer struct {
	Data struct {
		Repository struct {
			Allowed *bool `json:"mergeCommitAllowed"`
		} `json:"repository"`
	} `json:"data"`
}

// linearHistoryAnswer is the answer of linearHistoryQuery. The ref is null for a branch that does not exist. The rule is null for a branch with no protection, and for one whose protection the token may not read.
type linearHistoryAnswer struct {
	Data struct {
		Repository *struct {
			Ref *struct {
				Rule *struct {
					Linear bool `json:"requiresLinearHistory"`
				} `json:"refUpdateRule"`
			} `json:"ref"`
		} `json:"repository"`
	} `json:"data"`
}

// MergeBans returns each rule that keeps a merge commit off the branch, once each: the merge methods of the repository, the protection of the branch, and the rulesets that match it.
// The reads are independent. The result holds the bans that were read, also beside the error of a read that failed.
// https://docs.github.com/en/rest/repos/rules#get-rules-for-a-branch
func (f *Forge) MergeBans(ctx context.Context, branch string) ([]model.MergeBan, error) {
	repository, err := f.repositoryBans(ctx)
	protection, protectionErr := f.protectionBans(ctx, branch)
	rulesets, rulesetsErr := f.rulesetBans(ctx, branch)

	bans := slices.Concat(repository, protection, rulesets)
	slices.Sort(bans)

	return slices.Compact(bans), errors.Join(err, protectionErr, rulesetsErr)
}

// repositoryBans reads whether the repository allows a merge commit. An answer that does not say it is an error.
func (f *Forge) repositoryBans(ctx context.Context) ([]model.MergeBan, error) {
	const base = "cannot read the merge methods of the repository"

	answer, err := readRepository[mergeCommitAnswer](ctx, f, base, mergeCommitQuery)
	if err != nil {
		return nil, err
	}

	switch allowed := answer.Data.Repository.Allowed; {
	case allowed == nil:
		return nil, forge.Refuse("%s: the answer does not say whether a merge commit is allowed", base)
	case !*allowed:
		return []model.MergeBan{model.MergeBanRepository}, nil
	}

	return nil, nil
}

// protectionBans reads whether the protection of the branch requires a linear history from the account of the token. An answer that shows no protection is an error, because it does not say why.
func (f *Forge) protectionBans(ctx context.Context, branch string) ([]model.MergeBan, error) {
	base := "cannot read the protection of the branch " + branch

	answer, err := readRepository[linearHistoryAnswer](ctx, f, base, linearHistoryQuery, flagRaw, "r=refs/heads/"+branch)
	if err != nil {
		return nil, err
	}

	found := answer.Data.Repository

	switch {
	case found == nil:
		return nil, forge.Refuse("%s: the answer holds no repository", base)
	case found.Ref == nil || found.Ref.Rule == nil:
		return nil, forge.Refuse("GitHub shows no protection of the branch %s: the branch has none, or the token may not read it", branch)
	case found.Ref.Rule.Linear:
		return []model.MergeBan{model.MergeBanLinear}, nil
	}

	return nil, nil
}

// rulesetBans reads the rules of the rulesets that match the branch: a linear history, and a pull request rule whose merge methods lack the merge commit.
func (f *Forge) rulesetBans(ctx context.Context, branch string) ([]model.MergeBan, error) {
	rules, err := f.rulesOf(ctx, branch)
	if err != nil {
		return nil, err
	}

	var bans []model.MergeBan

	for _, rule := range rules {
		methods := rule.Parameters.MergeMethods

		switch {
		case rule.Type == ruleTypeLinear:
			bans = append(bans, model.MergeBanLinear)
		case rule.Type == ruleTypePull && len(methods) > 0 && !slices.Contains(methods, methodMerge):
			bans = append(bans, model.MergeBanMethods)
		}
	}

	return bans, nil
}

// readRepository runs a query on the repository and decodes the answer. more are the arguments of the variables that the query has besides the owner and the name.
func readRepository[T any](ctx context.Context, f *Forge, base, query string, more ...string) (T, error) { //nolint:ireturn // the read returns the caller's own answer type
	var answer T

	args := append([]string{argAPI, argGraphQL, flagRaw, "o=" + f.owner, flagRaw, "n=" + f.name}, more...)

	done := f.run.Run(ctx, append(args, flagRaw, "query="+query))
	if done.ExitCode != 0 {
		return answer, refused(done, "%s", base)
	}

	answer, err := model.Decode[T](cmdGraphQL, done.Stdout)
	if err != nil {
		return answer, forge.Refusal(base, err)
	}

	return answer, nil
}
