package forgejo

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// OwnPulls reads the reviews, change requests, open threads and last push of each open pull request of an author, sorted by number.
// The instance has no batched read, so each pull request takes its own reads. A failed read is an error, never a pull request with unknown fields.
func (f *Forge) OwnPulls(ctx context.Context, author string) ([]model.OwnPull, error) {
	rows, err := f.pulls(ctx, stateOpen)
	if err != nil {
		return nil, err
	}

	pulls := []model.OwnPull{}

	for _, row := range slices.DeleteFunc(rows, func(row pullAnswer) bool { return !strings.EqualFold(row.User.Login, author) }) {
		pull, err := f.ownPull(ctx, row)
		if err != nil {
			return nil, err
		}

		pulls = append(pulls, pull)
	}

	slices.SortFunc(pulls, func(a, b model.OwnPull) int { return cmp.Compare(a.Number, b.Number) })

	return pulls, nil
}

// ownPull builds the review state of one pull request.
func (f *Forge) ownPull(ctx context.Context, row pullAnswer) (model.OwnPull, error) {
	pull := model.OwnPull{Number: row.Number, Draft: row.isDraft(), Base: row.Base.Ref, Title: row.Title, Reviews: []model.ReviewStamp{}}

	commits, err := f.commits(ctx, row.Number)
	if err != nil {
		return pull, err
	}

	reviews, err := f.reviewList(ctx, row.Number)
	if err != nil {
		return pull, err
	}

	threads, err := f.UnresolvedThreads(ctx, row.Number)
	pull.Push, pull.Reviews = lastPush(commits), stamps(reviews)
	pull.ChangeRequests, pull.ChangesKnown = standingOf(reviews), true
	pull.OpenThreads, pull.ThreadsKnown = len(threads), err == nil

	return pull, err
}

// lastPush is the time of the last commit. A pull request with no commit has no push.
func lastPush(commits []commitRow) string {
	if len(commits) == 0 {
		return ""
	}

	return commits[len(commits)-1].Commit.Committer.Date
}

// stamps lists who reviewed and when. A review that is not sent has no stamp.
func stamps(reviews []reviewAnswer) []model.ReviewStamp {
	out := []model.ReviewStamp{}

	for _, review := range reviews {
		if review.SubmittedAt != nil {
			out = append(out, model.ReviewStamp{Login: review.User.Login, SubmittedAt: *review.SubmittedAt})
		}
	}

	return out
}

// numberRow is the number of an issue or a pull request in a list.
type numberRow struct {
	Number int `json:"number"`
}

// searchFilters are the filters of the issue list that name an account. The union of the three is what an account is involved in.
func searchFilters() []string { return []string{"created_by", "assigned_by", "mentioned_by"} }

// Search returns the numbers of the issues or pull requests that an account created, holds or is mentioned in, sorted and without repeats.
// A list that fills the limit may be cut off and is refused.
func (f *Forge) Search(ctx context.Context, req model.SearchRequest) ([]int, error) {
	kind := "issues"
	if req.Kind == model.SearchPulls {
		kind = "pulls"
	}

	found := map[int]struct{}{}

	for _, filter := range searchFilters() {
		rows, err := f.searchBy(ctx, kind, filter, req)
		if err != nil {
			return nil, err
		}

		for _, row := range rows {
			found[row.Number] = struct{}{}
		}
	}

	return slices.Sorted(maps.Keys(found)), nil
}

// sinceOf is the time of a search as the instance reads it: a time in RFC 3339. A date alone is the start of that day in UTC.
func sinceOf(since string) string {
	day, err := time.Parse(time.DateOnly, since)
	if err != nil {
		return since
	}

	return day.Format(time.RFC3339)
}

// searchBy reads the issues or pull requests that one filter of an account finds.
func (f *Forge) searchBy(ctx context.Context, kind, filter string, req model.SearchRequest) ([]numberRow, error) {
	query := map[string][]string{"type": {kind}, fieldState: {stateAll}, filter: {req.Involves}}
	if req.Since != "" {
		query["since"] = []string{sinceOf(req.Since)}
	}

	rows, err := getPages[numberRow](ctx, f, f.repoPath("issues"), query, "the "+kind+" search")
	if err == nil && len(rows) >= req.Limit {
		return nil, forge.Refuse("the %s search returned %d of a limit of %d, so it may be cut off. Raise the limit.", kind, len(rows), req.Limit)
	}

	return rows, err
}

// fileRow is one changed file of a pull request.
type fileRow struct {
	Filename string `json:"filename"`
}

// pullFiles returns the names of the files that a pull request changes, sorted and without repeats.
func (f *Forge) pullFiles(ctx context.Context, pr int) ([]string, error) {
	rows, err := getPages[fileRow](ctx, f, f.repoPath("pulls/"+strconv.Itoa(pr)+"/files"), nil, "the files of pull request "+strconv.Itoa(pr))
	if err != nil {
		return nil, err
	}

	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Filename
	}

	slices.Sort(names)

	return slices.Compact(names), nil
}
