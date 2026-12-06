package github

import (
	"context"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// mergedPageSize is the number of pull requests that one page of the merged list holds. forge.MergedPullsLimit is a whole number of pages.
const mergedPageSize = 100

// mergedPullsQuery reads one page of the pull requests merged into a base, most recently updated first, with the body and commit messages.
const mergedPullsQuery = "query($o:String!,$n:String!,$b:String!,$endCursor:String){" + repositoryOf + "{list:pullRequests(states:MERGED,baseRefName:$b," +
	"orderBy:{field:UPDATED_AT,direction:DESC}," + pageOf + "){pageInfo{hasNextPage endCursor} nodes{number baseRefName body commits(first:100){nodes{commit{message}}}}}}}"

// mergedNode is one pull request of the merged list.
type mergedNode struct {
	Number      int    `json:"number"`
	BaseRefName string `json:"baseRefName"`
	Body        string `json:"body"`
	Commits     struct {
		Nodes []struct {
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

// mergedList is one page of the merged list, with the cursor of the next page.
type mergedList struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []mergedNode `json:"nodes"`
}

// mergedAnswer is the answer of the merged list query. A nil list means the answer holds none.
type mergedAnswer struct {
	Data *struct {
		Repository *struct {
			List *mergedList `json:"list"`
		} `json:"repository"`
	} `json:"data"`
}

// merged is the typed row: its closing issues are the keywords of the body and the first 100 commit messages.
func (n mergedNode) merged(repository string) model.MergedPull {
	texts := []string{n.Body}
	for _, node := range n.Commits.Nodes {
		texts = append(texts, node.Commit.Message)
	}

	own, elsewhere := keywordRefs(strings.Join(texts, "\n"), repository)
	closing := make([]model.IssueRef, 0, len(own)+len(elsewhere))

	for _, number := range own {
		closing = append(closing, model.OwnIssue(number))
	}

	return model.MergedPull{Number: n.Number, Base: n.BaseRefName, Closing: append(closing, elsewhere...)}
}

// rows is the typed rows of the page.
func (l *mergedList) rows(repository string) []model.MergedPull {
	pulls := make([]model.MergedPull, len(l.Nodes))
	for i, node := range l.Nodes {
		pulls[i] = node.merged(repository)
	}

	return pulls
}

// MergedPulls lists up to forge.MergedPullsLimit pull requests merged into the base, a page at a time. A failed call or a wrong shape is a refusal.
func (f *Forge) MergedPulls(ctx context.Context, base string) ([]model.MergedPull, error) {
	var (
		pulls  []model.MergedPull
		cursor string
	)

	for range forge.MergedPullsLimit / mergedPageSize {
		list, err := f.mergedPage(ctx, base, cursor)
		if err != nil {
			return nil, err
		}

		pulls = append(pulls, list.rows(f.repo)...)

		if cursor = list.after(); cursor == "" {
			break
		}
	}

	return pulls, nil
}

// after is the cursor of the next page, or the empty text when the list has no next page.
func (l *mergedList) after() string {
	if !l.PageInfo.HasNextPage {
		return ""
	}

	return l.PageInfo.EndCursor
}

// mergedArgs is the gh arguments of the page after the cursor, or of the first page for an empty cursor.
func (f *Forge) mergedArgs(base, cursor string) []string {
	vars := f.ofRepository("b=" + base)
	if cursor != "" {
		vars = append(vars, "endCursor="+cursor)
	}

	args := []string{argAPI, argGraphQL}
	for _, one := range vars {
		args = append(args, flagRaw, one)
	}

	return append(args, flagRaw, "query="+mergedPullsQuery)
}

// mergedPage reads the page of the merged list after the cursor, or the first page for an empty cursor.
func (f *Forge) mergedPage(ctx context.Context, base, cursor string) (*mergedList, error) {
	failure := "cannot list the merged pull requests of the base " + base

	done := f.run.Run(ctx, f.mergedArgs(base, cursor))
	if done.ExitCode != 0 {
		return nil, refused(done, "%s", failure)
	}

	answer, err := model.Decode[mergedAnswer](cmdGraphQL, done.Stdout)
	if err != nil {
		return nil, forge.Refusal(failure, err)
	}

	if answer.Data == nil || answer.Data.Repository == nil || answer.Data.Repository.List == nil {
		return nil, forge.Refuse("%s: the answer holds no list", failure)
	}

	return answer.Data.Repository.List, nil
}
