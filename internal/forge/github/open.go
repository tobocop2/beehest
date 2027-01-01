package github

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// CreatePR opens a draft pull request and returns its number, which gh prints as the last part of the address. Title and body go as single arguments.
// The branch must be on the remote already: gh refuses a branch that is not.
// A non-empty label goes to the same create call, and the repository gets the label first when it has none, because gh refuses a label that does not exist.
func (f *Forge) CreatePR(ctx context.Context, req model.NewPull) (int, error) {
	args, err := f.createArgs(ctx, req)
	if err != nil {
		return 0, err
	}

	done := f.run.Run(ctx, args)
	if done.ExitCode != 0 {
		return 0, f.createRefused(ctx, done, req)
	}

	number, ok := model.URLNumber(done.Stdout, "pull")
	if !ok {
		return 0, forge.Refuse("cannot read the number of the pull request that gh opened for branch %s", req.Head)
	}

	return number, nil
}

// createRefused is the refusal of a create that gh failed, with the first line of gh; it advises a push only when the branch read finds the branch missing.
func (f *Forge) createRefused(ctx context.Context, done model.CommandResult, req model.NewPull) *forge.Error {
	format := "cannot open a draft pull request for branch %s into %s"

	if _, found, err := f.BranchRef(ctx, req.Head); err == nil && !found {
		format += ". Push the branch first"
	}

	return refused(done, format, req.Head, req.Base)
}

// createArgs returns the arguments of the create call. A label goes in as a flag, after the repository has the label.
func (f *Forge) createArgs(ctx context.Context, req model.NewPull) ([]string, error) {
	args := []string{argPR, "create", "--draft", argRepo, f.repo, "--head", req.Head, "--base", req.Base, "--title", req.Title, argBody, req.Body}
	if req.Label == "" {
		return args, nil
	}

	if err := f.ensureLabel(ctx, req.Label); err != nil {
		return nil, err
	}

	return append(args, "--label", req.Label), nil
}

// labelPage is the most labels that one search of the repository reads.
const labelPage = 100

// labelRow is one label as gh prints it.
type labelRow struct {
	Name string `json:"name"`
}

// ensureLabel creates the label when the repository has none of that name.
func (f *Forge) ensureLabel(ctx context.Context, name string) error {
	found, err := f.hasLabel(ctx, name)
	if err != nil || found {
		return err
	}

	done := f.run.Run(ctx, []string{"label", "create", name, argRepo, f.repo})
	if done.ExitCode == 0 {
		return nil
	}

	// gh refuses a label that exists, and another run can create it between the list and the create.
	if found, err = f.hasLabel(ctx, name); err == nil && found {
		return nil
	}

	return refused(done, "cannot create the label %q in %s. Run `gh label create --repo %s -- %s` with a login that can make labels", name, f.repo, model.ShellQuote(f.repo), model.ShellQuote(name))
}

// hasLabel reports whether the repository has a label of that name. GitHub compares label names without case.
func (f *Forge) hasLabel(ctx context.Context, name string) (bool, error) {
	done := f.run.Run(ctx, []string{"label", argList, argRepo, f.repo, "--search", name, argJSON, "name", argLimit, strconv.Itoa(labelPage)})
	if done.ExitCode != 0 {
		return false, refused(done, "cannot list the labels of %s", f.repo)
	}

	rows, err := model.DecodeList[labelRow]("gh label list", done.Stdout)
	if err != nil {
		return false, forge.Refusal("cannot list the labels of "+f.repo, err)
	}

	return slices.ContainsFunc(rows, func(row labelRow) bool { return strings.EqualFold(row.Name, name) }), nil
}

// LinkStack puts the child pull request on top of the parent in a native stack. gh takes the pull requests by address, because the command has no repository flag.
// A non-empty base goes to gh as the branch of the bottom pull request.
func (f *Forge) LinkStack(ctx context.Context, parent, child int, base string) error {
	prefix := "https://github.com/" + strings.TrimSpace(f.repo) + "/pull/"
	args := []string{"stack", "link"}

	if base != "" {
		args = append(args, "--base", base)
	}

	done := f.run.Run(ctx, append(args, prefix+strconv.Itoa(parent), prefix+strconv.Itoa(child)))
	if done.ExitCode != 0 {
		return refused(done, "cannot link pull request %d into the stack of pull request %d", child, parent)
	}

	return nil
}

// Unstack removes the stack of the pull request on GitHub. gh takes the number of the stack, which the forge reads first.
func (f *Forge) Unstack(ctx context.Context, pr int) error {
	number, err := f.stackNumber(ctx, pr)
	if err != nil {
		return err
	}

	done := f.run.Run(ctx, []string{"stack", "unstack", strconv.Itoa(number)})
	if done.ExitCode != 0 {
		return refused(done, "cannot unstack pull request %d", pr)
	}

	return nil
}

// stackNumber returns the number that gh uses for the stack of the pull request. A pull request in no stack is a refusal.
func (f *Forge) stackNumber(ctx context.Context, pr int) (int, error) {
	base := fmt.Sprintf("cannot unstack pull request %d", pr)

	pull, err := readPull[struct {
		Stack *struct {
			Number int `json:"number"`
		} `json:"stack"`
	}](ctx, f, pr, stackNumberQuery, base)
	if err != nil {
		return 0, err
	}

	if pull == nil || pull.Stack == nil || pull.Stack.Number == 0 {
		return 0, forge.Refuse("%s: it is in no stack", base)
	}

	return pull.Stack.Number, nil
}
