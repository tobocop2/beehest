// Package roundintegration finds or opens the integration pull request of a round and writes its body from the pull requests merged into the round branch.
package roundintegration

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/closing"
	"github.com/tobocop2/beehest/internal/model"
)

// listLimit is the most pull requests that one list call reads.
const listLimit = 100

// findLimit is the most pull requests from the round branch into the trunk that the search reads, in any repository. The forge refuses a list that fills it.
const findLimit = 1000

// StateOpen is the state of an open pull request. StateUnknown is the state of a pull request with no state field.
// StateEmpty is the state of a round branch that holds no commit the trunk lacks: no pull request exists and the number is 0.
const (
	StateOpen    = "OPEN"
	StateMerged  = "MERGED"
	StateUnknown = "UNKNOWN"
	StateEmpty   = "EMPTY"
)

// ErrFullList is the refusal of a list of merged pull requests that reached listLimit, so some can be missing from it.
var ErrFullList = errors.New("the list of merged pull requests is full")

// Forge is the forge of the integration: the reads of the pull requests and of the round branch, the opening of a draft pull request and the write of a body.
type Forge interface {
	PRView(ctx context.Context, pr int, fields ...string) (model.PullRequest, error)
	PRList(ctx context.Context, limit int, args ...string) ([]model.PullRequest, error)
	CreatePR(ctx context.Context, req model.NewPull) (int, error)
	BranchRef(ctx context.Context, branch string) (sha string, found bool, err error)
	CommitsAhead(ctx context.Context, base, head string) (int, error)
	SetBody(ctx context.Context, pr int, body string) error
	SetTitle(ctx context.Context, pr int, title string) error
}

// Request names the round branch (Base), the trunk (Into) and the label of a pull request that the call opens. PR is the number of the integration pull request, or 0 to find it.
// OpenOnly makes the search with PR 0 take an open pull request only, so a merged one of an earlier round on the same branch is not taken.
// Title is the text of the title with the placeholder {count}, which stands for the number of item pull requests merged into the round branch. An empty Title leaves the title alone.
type Request struct {
	Base     string
	Into     string
	Label    string
	Title    string
	PR       int
	OpenOnly bool
	// Repo is the repository of the pull requests, written owner/name.
	Repo string
	// Forbid holds the patterns that no title in the body may match. A title that matches is left out, since it can change after every earlier check.
	Forbid []*regexp.Regexp
}

// Result is the integration pull request: its number and its state.
type Result struct {
	PR    int
	State string
}

// Run finds the integration pull request or opens it, and makes its body and its title again from the pull requests merged into the round branch.
// A pull request that is not open keeps its body and its title. A Title with a placeholder other than {count} is refused before any read or write.
func Run(ctx context.Context, forge Forge, req Request) (Result, error) {
	if err := checkTitle(req.Title); err != nil {
		return Result{}, err
	}

	pull, err := find(ctx, forge, req)
	if err != nil {
		return Result{}, err
	}

	return refresh(ctx, forge, req, pull)
}

// refresh opens the pull request when there is none, leaves one that is not open as it is, and makes the body and the title of an open one again.
func refresh(ctx context.Context, forge Forge, req Request, pull model.PullRequest) (Result, error) {
	if state := stateOf(pull); pull.Number != 0 && state != StateOpen {
		return Result{PR: pull.Number, State: state}, nil
	}

	if pull.Number == 0 {
		return openNew(ctx, forge, req)
	}

	merged, err := mergedInto(ctx, forge, req)
	if err != nil {
		return Result{}, err
	}

	return Result{PR: pull.Number, State: StateOpen}, write(ctx, forge, req, pull, merged)
}

// openNew opens the integration pull request when no pull request exists. A round branch with no commit that the trunk lacks opens none and gives the state StateEmpty.
func openNew(ctx context.Context, forge Forge, req Request) (Result, error) {
	empty, err := emptyBranch(ctx, forge, req)
	if err != nil {
		return Result{}, err
	}

	if empty {
		return Result{State: StateEmpty}, nil
	}

	merged, err := mergedInto(ctx, forge, req)
	if err != nil {
		return Result{}, err
	}

	return open(ctx, forge, req, merged)
}

// mergedInto lists the pull requests that merged into the round branch. A full list can hold only a part of them,
// and a body made from it would leave out the rest with no sign, so a full list is a refusal.
func mergedInto(ctx context.Context, forge Forge, req Request) ([]model.PullRequest, error) {
	merged, err := forge.PRList(ctx, listLimit, "--state", "merged", "--base", req.Base, "--json", "number,title,state,headRefName,body")
	if err != nil {
		return nil, err
	}

	if len(merged) >= listLimit {
		return nil, fmt.Errorf("%w: %s has %d or more merged pull requests. Split the round into smaller rounds, then run the tool again", ErrFullList, req.Base, listLimit)
	}

	for i := range merged {
		if slices.ContainsFunc(req.Forbid, func(rule *regexp.Regexp) bool { return rule.MatchString(merged[i].Title) }) {
			merged[i].Title = titleNotCopied
		}
	}

	return merged, nil
}

// titleNotCopied stands in the body for a title that a forbidden pattern matches.
const titleNotCopied = "(title not copied)"

// write makes the body and then the title of the pull request again from the merged pull requests. Each is written only when it differs from the one now.
// Text of the body that Body does not write stays.
// A failed write of the title is an error, and the next run counts again.
func write(ctx context.Context, forge Forge, req Request, pull model.PullRequest, merged []model.PullRequest) error {
	if body := rewrite(pull.Body, Body(req.Repo, req.Base, req.Into, merged)); body != strings.ReplaceAll(pull.Body, "\r\n", "\n") {
		if err := forge.SetBody(ctx, pull.Number, body); err != nil {
			return err
		}
	}

	if req.Title == "" {
		return nil
	}

	if title := renderTitle(req, merged); title != pull.Title {
		return forge.SetTitle(ctx, pull.Number, title)
	}

	return nil
}

const countPlaceholder = "{count}"

var otherPlaceholder = regexp.MustCompile(`\{[^{}]*\}`)

// checkTitle refuses a title text that holds a placeholder other than {count}.
func checkTitle(template string) error {
	if other := otherPlaceholder.FindString(strings.ReplaceAll(template, countPlaceholder, "")); other != "" {
		return fmt.Errorf("the title %q holds the placeholder %s. The only placeholder that the title allows is %s", template, other, countPlaceholder)
	}

	return nil
}

// renderTitle is the title text of the request with the count of item pull requests in place of {count}.
func renderTitle(req Request, merged []model.PullRequest) string {
	items, _ := split(req.Base, merged)

	return strings.ReplaceAll(req.Title, countPlaceholder, strconv.Itoa(len(items)))
}

// find reads the pull request that the number names, or looks for the one from the round branch of this repository into the trunk: an open one first, then a merged one.
// A zero Number in the result means there is none.
func find(ctx context.Context, forge Forge, req Request) (model.PullRequest, error) {
	if req.PR != 0 {
		pull, err := forge.PRView(ctx, req.PR, viewFields(req)...)
		pull.Number = req.PR

		return pull, err
	}

	found, err := forge.PRList(ctx, findLimit, "--state", "all", "--head", req.Base, "--base", req.Into, "--json", listFields(req))
	if err != nil {
		return model.PullRequest{}, err
	}

	here, err := model.HeadsHere(found)

	return firstOpenOrMerged(here, req.OpenOnly), err
}

// viewFields are the fields of the read by number. The title is among them when the request writes the title, so the title now is known for the compare.
// The field lists are written as literals: the scan of the gh contract reads literals, appended slices and returned slices, but not a variadic parameter.
func viewFields(req Request) []string {
	fields := []string{"number", "state", "body"}
	if req.Title != "" {
		fields = append(fields, "title")
	}

	return fields
}

// listFields are the fields of the search by branch, with the title when the request writes the title.
func listFields(req Request) string {
	fields := "number,state,body,isCrossRepository"
	if req.Title != "" {
		fields = "number,state,body,isCrossRepository,title"
	}

	return fields
}

// firstOpenOrMerged returns the first open pull request of the list, else the first merged one unless openOnly, else a pull request with a zero Number.
func firstOpenOrMerged(found []model.PullRequest, openOnly bool) model.PullRequest {
	wanted := []string{StateOpen, StateMerged}
	if openOnly {
		wanted = wanted[:1]
	}

	for _, want := range wanted {
		for _, pull := range found {
			if stateOf(pull) == want {
				return pull
			}
		}
	}

	return model.PullRequest{}
}

// open opens the draft pull request from the round branch into the trunk, with the body of the pull requests that merged so far.
func open(ctx context.Context, forge Forge, req Request, merged []model.PullRequest) (Result, error) {
	title := "Integration round " + req.Base[strings.LastIndex(req.Base, "/")+1:]
	if req.Title != "" {
		title = renderTitle(req, merged)
	}

	number, err := forge.CreatePR(ctx, model.NewPull{Head: req.Base, Base: req.Into, Title: title, Body: Body(req.Repo, req.Base, req.Into, merged), Label: req.Label})
	if err != nil {
		return Result{}, err
	}

	return Result{PR: number, State: StateOpen}, nil
}

func stateOf(pull model.PullRequest) string {
	if pull.State == nil {
		return StateUnknown
	}

	return *pull.State
}

var digits = regexp.MustCompile(`^\d+$`)

const (
	tableHeading = "## Pull requests merged into this branch"
	tableHead    = "| PR | Change |"
	tableRule    = "|---|---|"
	syncHeading  = "## Syncs with the trunk"
	closeHeading = "## Issues this batch closes"
	refsHeading  = "## Issues this batch works on"
	noItems      = "No item pull request has merged into this branch yet."
	syncPrefix   = "sync/"
)

// Body is the whole body of the integration pull request, made from the pull requests that merged into the round branch.
// It names the round and what the pull request collects, then lists the item pull requests as rows and the syncs with the trunk as one line of numbers.
// An issue that a closing line of an item closes is a `- Closes #N` line, and each other issue of the items is a `- Refs #N` line. An item that a later item reverts gives no line.
// A sync is a pull request from a branch under sync/<round branch>/. It brings trunk commits and adds no work, so it is no row. Each list is in the order of the pull request numbers.
func Body(repo, base, into string, merged []model.PullRequest) string {
	items, syncs := split(base, merged)

	name := base[strings.LastIndex(base, "/")+1:]
	parts := []string{fmt.Sprintf("Round %s collects the item pull requests merged into %s. The engine merges this pull request into %s when the round lands.", name, base, into)}

	closes, refs := issuesOf(repo, items)
	parts = append(parts, itemsSection(items), syncsSection(syncs), issuesSection(closeHeading, "Closes", closes), issuesSection(refsHeading, "Refs", refs))

	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "\n\n") + "\n"
}

// split divides the merged pull requests into the items and the syncs, each in the order of the pull request numbers.
func split(base string, merged []model.PullRequest) (items, syncs []model.PullRequest) {
	sorted := slices.SortedFunc(slices.Values(merged), func(a, b model.PullRequest) int { return a.Number - b.Number })

	for _, pull := range sorted {
		if isSync(pull, base) {
			syncs = append(syncs, pull)
		} else {
			items = append(items, pull)
		}
	}

	return items, syncs
}

// isSync reports a pull request from a sync branch of the round branch.
func isSync(pull model.PullRequest, base string) bool {
	return pull.HeadRefName != nil && strings.HasPrefix(*pull.HeadRefName, syncPrefix+base+"/")
}

// itemsSection is the table of the item pull requests, or one line that says there are none.
func itemsSection(items []model.PullRequest) string {
	if len(items) == 0 {
		return noItems
	}

	lines := []string{fmt.Sprintf("%s %s", tableHeading, figureOf(len(items))), "", tableHead, tableRule}

	for _, pull := range items {
		lines = append(lines, fmt.Sprintf("| #%d | %s |", pull.Number, strings.ReplaceAll(closing.Quote(pull.Title), "|", `\|`)))
	}

	return strings.Join(lines, "\n")
}

// syncsSection is the count of the syncs and their numbers on one line, or an empty text when there are none.
func syncsSection(syncs []model.PullRequest) string {
	if len(syncs) == 0 {
		return ""
	}

	numbers := make([]string, len(syncs))
	for i, pull := range syncs {
		numbers[i] = fmt.Sprintf("#%d", pull.Number)
	}

	return fmt.Sprintf("%s %s\n\n%s", syncHeading, figureOf(len(syncs)), strings.Join(numbers, ", "))
}

func figureOf(rows int) string {
	if rows == 1 {
		return "(1 pull request)"
	}

	return fmt.Sprintf("(%d pull requests)", rows)
}
