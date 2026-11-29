package forgejo

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/closing"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// ClosingRefs reads the issues that merging a pull request closes, with its base branch and the default branch of the repository.
// The instance lists no closing issues, so the issues are the closing keywords of the body and of the messages of the commits.
// An issue of another repository is a full reference. Both lists are sorted, without repeats, and never nil.
func (f *Forge) ClosingRefs(ctx context.Context, pr int) (model.ClosingRefs, error) {
	answer, err := f.readPull(ctx, pr)
	if err != nil {
		return model.ClosingRefs{}, err
	}

	if answer.Base.Ref == "" {
		return model.ClosingRefs{}, forge.Refuse("cannot read the issues that pull request %d closes: the answer holds no base branch", pr)
	}

	text, branch, err := f.closingInputs(ctx, pr, answer.Body)
	if err != nil {
		return model.ClosingRefs{}, err
	}

	own, elsewhere := keywordRefs(text, f.repo)

	return model.ClosingRefs{Issues: own, Elsewhere: elsewhere, BaseBranch: answer.Base.Ref, DefaultBranch: branch}, nil
}

// closingInputs reads the text where a closing keyword counts and the default branch of the repository.
func (f *Forge) closingInputs(ctx context.Context, pr int, body string) (string, string, error) {
	text, err := f.closingText(ctx, pr, body)
	if err != nil {
		return "", "", err
	}

	branch, err := f.DefaultBranch(ctx)

	return text, branch, err
}

// closingText joins the body and the commit messages of a pull request, the places where a closing keyword counts.
func (f *Forge) closingText(ctx context.Context, pr int, body string) (string, error) {
	commits, err := f.commits(ctx, pr)
	if err != nil {
		return "", err
	}

	texts := []string{body}
	for _, commit := range commits {
		texts = append(texts, commit.Commit.Message)
	}

	return strings.Join(texts, "\n"), nil
}

// keywordRefs returns the issues that the closing keywords of a text name: the ones of the repository as numbers, and the ones of another repository as full references.
func keywordRefs(text, repository string) ([]int, []model.IssueRef) {
	own, elsewhere := []int{}, []model.IssueRef{}

	for _, ref := range closing.References(text) {
		owner, digits, _ := strings.Cut(ref, "#")
		number, err := strconv.Atoi(digits)
		if err != nil {
			continue
		}

		if owner == "" || strings.EqualFold(owner, repository) {
			own = append(own, number)
		} else {
			elsewhere = append(elsewhere, model.ElsewhereIssue(owner, number))
		}
	}

	slices.Sort(own)
	slices.SortFunc(elsewhere, model.CompareIssues)

	return slices.Compact(own), slices.Compact(elsewhere)
}
