package forgejo

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
)

// obj is a JSON object.
type obj = map[string]any

// jsonOf returns a handler that sends the value as JSON.
func jsonOf(value any) http.HandlerFunc { return jsonWith(value, nil) }

// jsonWith returns a handler that sends the value as JSON with the headers.
func jsonWith(value any, headers map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		for name, header := range headers {
			w.Header().Set(name, header)
		}

		if err := json.NewEncoder(w).Encode(value); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}
}

// runLinkOfFake is the link of the check of pull request 7, which names the run 9 of Actions.
const runLinkOfFake = "https://git.example/owner/name/actions/runs/9/jobs/0"

// fakeFixture is what the fake instance serves: the fixture of the suite, changed where an instance of Forgejo differs from a fake of GitHub.
// The closing issues come from the keywords, the review decision is empty, and only the owner of the repository is known as an owner.
func fakeFixture() forgetest.Fixture {
	fx := forgetest.Fake()
	fx.Label = fx.Hold
	fx.Run = runLinkOfFake
	fx.CIWrite = model.CIWriteYes
	fx.Reviewed = []string{fx.Author}
	fx.Closing = model.ClosingRefs{
		BaseBranch: fx.Base, DefaultBranch: fx.DefaultBranch,
		Issues: []int{forgetest.SevenIssue, forgetest.SevenClosing}, Elsewhere: []model.IssueRef{forgetest.SevenClosingElsewhere},
	}
	fx.Open = []model.OpenPull{
		{Number: fx.Pull, Branch: fx.Branch, Base: fx.Base, Author: fx.Author, Draft: true, Title: fx.Title, Labels: []string{fx.Hold}, CrossRepository: new(bool)},
		{Number: forgetest.OtherPull, Branch: "other", Base: forgetest.OtherBase, Author: fx.Assignee, Draft: true, Title: "Other work", CrossRepository: new(bool)},
	}

	return fx
}

// pullObj is a pull request as the instance prints it.
func pullObj(number int, title, body, author, head, base string) obj {
	return obj{
		"number": number, "title": title, "body": body, "state": "open", "merged": false, "mergeable": true, "draft": true, "changed_files": forgetest.SevenFiles,
		"updated_at": "2026-01-03T00:00:00Z", "user": obj{"login": author}, "assignees": []obj{}, "labels": []obj{}, "requested_reviewers": []obj{},
		"head": obj{"ref": head, "sha": testTip, "repo_id": 7}, "base": obj{"ref": base, "sha": testOther, "repo_id": 7},
	}
}

// sevenObj is pull request 7 with its assignee, label and requested reviewer.
func sevenObj() obj {
	seven := pullObj(forgetest.Seven, forgetest.SevenTitle, forgetest.SevenBody, forgetest.SevenReviewer, forgetest.SevenBranch, forgetest.SevenBase)
	seven["assignees"] = []obj{{"login": forgetest.SevenAssignee}}
	seven["labels"] = []obj{{"name": forgetest.SevenHold}}
	seven["requested_reviewers"] = []obj{{"login": forgetest.SevenAsked}}

	return seven
}

// sevenCommits are the two commits of pull request 7. The first closes two issues by keyword.
func sevenCommits() []obj {
	return []obj{
		{"committer": obj{"login": "b"}, "parents": []obj{{"sha": testOther}}, "commit": obj{"message": "Fixes #12\n\nResolves other-org/other-repo#3", "committer": obj{"email": "a@x", "date": "2026-01-01T00:00:00Z"}}},
		{"commit": obj{"message": "second", "committer": obj{"email": "c@x", "date": "2026-01-02T00:00:00Z"}}},
	}
}

// fakeRoutes are the routes of a fake instance that serves the fixture of the suite.
func fakeRoutes() map[string]http.HandlerFunc {
	get, none := "GET "+apiRoot, strconv.Itoa(forgetest.NoClosingPull)
	seven, other := sevenObj(), pullObj(forgetest.OtherPull, "Other work", "", forgetest.SevenAssignee, "other", forgetest.OtherBase)
	reviews := []obj{{"id": 1, "user": obj{"login": forgetest.SevenReviewer}, "state": "APPROVED", "submitted_at": "2026-01-02T00:00:00Z", "commit_id": testTip}}
	inline := []obj{{"user": obj{"login": forgetest.SevenReviewer}, "path": "a.go", "position": 3, "body": forgetest.SevenInline, "resolver": nil}}

	routes := map[string]http.HandlerFunc{}
	routes[get+"pulls/7"] = jsonOf(seven)
	routes[get+"pulls/"+none] = jsonOf(pullObj(forgetest.NoClosingPull, "No issue", "", forgetest.SevenReviewer, "x", forgetest.SevenBase))
	routes[get+"pulls"] = jsonOf([]obj{seven, other})
	routes[get+"pulls/7/reviews"] = jsonOf(reviews)
	routes[get+"pulls/7/reviews/1/comments"] = jsonOf(inline)
	routes[get+"pulls/7/commits"] = jsonWith(sevenCommits(), map[string]string{totalHeader: "2"})
	routes[get+"pulls/"+none+"/commits"] = jsonOf([]obj{})
	routes[get+"issues/7/comments"] = jsonOf([]obj{{"user": obj{"login": forgetest.SevenAssignee}, "body": forgetest.SevenComment}})
	routes[get+"issues"] = jsonOf([]obj{{"number": forgetest.Seven}})
	routes[get+"issues/{number}"] = issueHandler
	routes["GET /api/v1/repos/owner/name"] = jsonOf(obj{"default_branch": forgetest.DefaultBranch, "has_actions": true})
	routes[get+"branches/"+forgetest.SevenBranch] = jsonOf(obj{"commit": obj{"id": testTip}})
	routes[get+"branches/"+forgetest.GoneBranch] = answer(http.StatusNotFound, `{"message": "no such branch"}`)
	routes[get+"commits/"+testTip+"/status"] = jsonOf(obj{"statuses": []obj{{"context": forgetest.SevenCheck, "status": "success"}}})
	routes[get+"actions/runs/9"] = jsonOf(obj{"status": "completed"})
	routes["GET /api/v1/user"] = jsonOf(obj{"login": forgetest.SevenReviewer})
	routes["POST "+apiRoot+"issues/7/comments"] = answer(http.StatusCreated, `{}`)
	routes["PATCH "+apiRoot+"pulls/7"] = answer(http.StatusCreated, `{}`)
	routes["POST "+apiRoot+"branches"] = answer(http.StatusCreated, `{}`)
	routes["POST "+apiRoot+"pulls/7/merge"] = ok(`{}`)

	return moveRoutes(routes)
}

// moveRoutes adds the pull requests of the child move to the routes. The merge of the parent that sends delete_branch_after_merge moves the child onto the base,
// as an instance with RETARGET_CHILDREN_ON_MERGE does. A merge of the parent that does not send it moves nothing.
func moveRoutes(routes map[string]http.HandlerFunc) map[string]http.HandlerFunc {
	var moved atomic.Bool

	child, stays, parent := strconv.Itoa(forgetest.ChildPull), strconv.Itoa(forgetest.StaysPull), strconv.Itoa(forgetest.ParentPull)

	routes["GET "+apiRoot+"pulls/"+child] = func(w http.ResponseWriter, r *http.Request) {
		base := forgetest.ParentBranch
		if moved.Load() {
			base = forgetest.SevenBase
		}

		jsonOf(pullObj(forgetest.ChildPull, "Child", "", forgetest.SevenReviewer, "child", base))(w, r)
	}
	routes["GET "+apiRoot+"pulls/"+stays] = jsonOf(pullObj(forgetest.StaysPull, "Stays", "", forgetest.SevenAssignee, "stays", forgetest.OtherBase))
	routes["GET "+apiRoot+"pulls/"+child+"/reviews"] = jsonOf([]obj{})
	routes["GET "+apiRoot+"pulls/"+stays+"/reviews"] = jsonOf([]obj{})
	routes["POST "+apiRoot+"pulls/"+parent+"/merge"] = func(w http.ResponseWriter, r *http.Request) {
		var body mergeBody
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		if body.DeleteBranchAfterMerge {
			moved.Store(true)
		}

		ok(`{}`)(w, r)
	}

	return routes
}

// issueHandler serves any issue: issue 6 is closed and the others are open.
func issueHandler(w http.ResponseWriter, r *http.Request) {
	state := "open"
	if r.PathValue("number") == strconv.Itoa(forgetest.ClosedIssue) {
		state = "closed"
	}

	jsonOf(obj{"title": forgetest.SevenTitle, "state": state, "user": obj{"login": forgetest.SevenReviewer}, "assignees": []obj{{"login": forgetest.SevenAssignee}}})(w, r)
}

// brokenRoutes answer every call with a server error.
func brokenRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"/": answer(http.StatusInternalServerError, `{"message": "boom"}`)}
}

// conformanceForge is the forge of the suite over the fake instance, or over an instance whose every call fails when broken is true.
func conformanceForge(t *testing.T, broken bool) (forge.Forge, forgetest.Fixture) {
	t.Helper()

	routes := fakeRoutes()
	if broken {
		routes = brokenRoutes()
	}

	_, f := serve(t, routes)

	return f, fakeFixture()
}

func TestEveryMethodFailsOnAFailedCall(t *testing.T) {
	t.Parallel()

	target, _ := conformanceForge(t, true)

	forgetest.CheckForgeFails(t, target)
}

func TestForge_ConformsToForge(t *testing.T) {
	t.Parallel()

	forgetest.TestForgeWith(t, conformanceForge)
}

// cutPull is pull request number with one change that makes a field missing.
func cutPull(number int, cut func(pull obj)) obj {
	pull := pullObj(number, "t", "", forgetest.SevenReviewer, "feature", forgetest.SevenBase)
	pull["draft"] = false
	cut(pull)

	return pull
}

// holeRoutes serve the pull requests that have one field missing, and a list with a pull request that has no head branch.
func holeRoutes() map[string]http.HandlerFunc {
	pulls := map[int]obj{
		forgetest.NoHeadPull:      cutPull(forgetest.NoHeadPull, func(p obj) { p["head"] = obj{"ref": "feature"} }),
		forgetest.NoStatePull:     cutPull(forgetest.NoStatePull, func(p obj) { p["state"] = "" }),
		forgetest.NoBasePull:      cutPull(forgetest.NoBasePull, func(p obj) { p["base"] = obj{"ref": ""} }),
		forgetest.NoDraftPull:     cutPull(forgetest.NoDraftPull, func(p obj) { delete(p, "draft") }),
		forgetest.NoLabelsPull:    cutPull(forgetest.NoLabelsPull, func(p obj) { delete(p, "labels") }),
		forgetest.NoAssigneesPull: cutPull(forgetest.NoAssigneesPull, func(p obj) { delete(p, "assignees") }),
	}

	routes := map[string]http.HandlerFunc{}
	routes["GET "+apiRoot+"pulls"] = jsonOf([]obj{pullObj(forgetest.OtherPull, "t", "", forgetest.SevenReviewer, "", forgetest.HoleBase)})
	routes["GET "+apiRoot+"pulls/{pr}/reviews"] = jsonOf([]obj{})

	for number, pull := range pulls {
		routes["GET "+apiRoot+"pulls/"+strconv.Itoa(number)] = jsonOf(pull)
	}

	return routes
}

func TestForge_AnswersEveryHoleOfAnInstanceAsAnIncompletePull(t *testing.T) {
	t.Parallel()

	forgetest.TestForgeHoles(t, func(t *testing.T, _ bool) forge.Forge {
		t.Helper()

		_, f := serve(t, holeRoutes())

		return f
	})
}

func TestForge_FailedCallsOfTheOptionalSidesAreErrors(t *testing.T) {
	t.Parallel()

	_, f := serve(t, brokenRoutes())

	forgetest.CheckStatusesFails(t, f)
	forgetest.CheckAssigneeReadsFail(t, f)
	forgetest.CheckReadyReadsFail(t, f)
}
