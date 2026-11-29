package gitlab_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge/forgetest"
	"github.com/tobocop2/beehest/internal/model"
)

// The GitLab that the conformance tests talk to is a fake of the REST routes that the adapter reads. It serves the values of forgetest.Fake.

type fakeUser struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
}

type fakeNote struct {
	ID         int           `json:"id"`
	Resolvable bool          `json:"resolvable"`
	Resolved   bool          `json:"resolved"`
	Body       string        `json:"body"`
	CreatedAt  string        `json:"created_at"`
	Author     fakeUser      `json:"author"`
	Position   *fakePosition `json:"position"`
}

type fakePosition struct {
	NewPath string `json:"new_path"`
	NewLine int    `json:"new_line"`
}

type fakeThread struct {
	Notes []fakeNote `json:"notes"`
}

type fakePipeline struct {
	ID int `json:"id"`
}

// fakeMR is a merge request as GitLab writes it. A nil pointer and a nil list are null, which is how a hole is served.
type fakeMR struct {
	IID          int           `json:"iid"`
	Title        string        `json:"title"`
	Description  string        `json:"description"`
	State        string        `json:"state"`
	Draft        *bool         `json:"draft"`
	SHA          string        `json:"sha"`
	SourceBranch string        `json:"source_branch"`
	TargetBranch string        `json:"target_branch"`
	UpdatedAt    string        `json:"updated_at"`
	Author       fakeUser      `json:"author"`
	Assignees    []fakeUser    `json:"assignees"`
	Reviewers    []fakeUser    `json:"reviewers"`
	Labels       []string      `json:"labels"`
	MergeStatus  string        `json:"detailed_merge_status"`
	ChangesCount string        `json:"changes_count"`
	HeadPipeline *fakePipeline `json:"head_pipeline"`
}

var (
	alice = fakeUser{ID: 1, Username: forgetest.SevenReviewer}
	bob   = fakeUser{ID: 2, Username: forgetest.SevenAssignee}
)

func flag(on bool) *bool { return &on }

// sevenRead is pull request 7 as the single read serves it.
func sevenRead() fakeMR {
	return fakeMR{
		IID: forgetest.Seven, Title: forgetest.SevenTitle, Description: forgetest.SevenBody, State: "opened", Draft: flag(true), SHA: forgetest.SevenTip,
		SourceBranch: forgetest.SevenBranch, TargetBranch: forgetest.SevenBase, UpdatedAt: "2026-02-01T00:00:00Z", Author: alice, Assignees: []fakeUser{bob},
		Reviewers: []fakeUser{{ID: 3, Username: forgetest.SevenAsked}}, Labels: []string{forgetest.SevenHold}, MergeStatus: "mergeable", ChangesCount: "3",
		HeadPipeline: &fakePipeline{ID: 5},
	}
}

// sevenListed is pull request 7 as a list row serves it.
func sevenListed() fakeMR {
	row := sevenRead()
	row.Draft, row.Labels, row.Reviewers = flag(false), []string{forgetest.SevenLabel}, nil

	return row
}

func otherListed() fakeMR {
	return fakeMR{
		IID: forgetest.OtherPull, Title: "Other work", State: "opened", Draft: flag(true), SHA: "b", SourceBranch: "other", TargetBranch: forgetest.OtherBase,
		Author: bob, MergeStatus: "mergeable",
	}
}

func holeListed() fakeMR {
	row := otherListed()
	row.IID, row.SourceBranch, row.TargetBranch, row.Draft = 20, "", forgetest.HoleBase, flag(false)

	return row
}

// holes are the pull requests that the single read serves with one field missing.
func holes() map[int]fakeMR {
	missing := func(change func(*fakeMR)) fakeMR {
		row := sevenRead()
		change(&row)

		return row
	}

	return map[int]fakeMR{
		forgetest.NoHeadPull:      missing(func(m *fakeMR) { m.SHA = "" }),
		forgetest.NoStatePull:     missing(func(m *fakeMR) { m.State = "" }),
		forgetest.NoBasePull:      missing(func(m *fakeMR) { m.TargetBranch = "" }),
		forgetest.NoDraftPull:     missing(func(m *fakeMR) { m.Draft = nil }),
		forgetest.NoLabelsPull:    missing(func(m *fakeMR) { m.Labels = nil }),
		forgetest.NoAssigneesPull: missing(func(m *fakeMR) { m.Assignees = nil }),
	}
}

type fakeCommit struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Message        string `json:"message"`
	CommittedDate  string `json:"committed_date"`
	AuthorEmail    string `json:"author_email"`
	CommitterEmail string `json:"committer_email"`
}

type fakeServer struct {
	t      *testing.T
	broken bool
}

const methodGet = "GET"

func (s *fakeServer) text(v any) string {
	s.t.Helper()

	out, err := json.Marshal(v)
	require.NoError(s.t, err)

	return string(out)
}

// Run implements proc.Runner for the fake. A broken server fails every call.
func (s *fakeServer) Run(_ context.Context, args []string) model.CommandResult {
	if s.broken {
		return model.CommandResult{Stderr: "boom", ExitCode: 1}
	}

	method := methodGet
	if i := indexOf(args, "--method"); i >= 0 {
		method = args[i+1]
	}

	out, found := s.route(method, args[1])
	if !found {
		return model.CommandResult{Stderr: "404 Not Found: " + args[1], ExitCode: 1}
	}

	return model.CommandResult{Stdout: out}
}

func indexOf(args []string, word string) int {
	for i, arg := range args {
		if arg == word {
			return i
		}
	}

	return -1
}

const projectRoot = "projects/group%2Fsub%2Fproject"

// route answers one request. A write is accepted with an empty object.
func (s *fakeServer) route(method, path string) (string, bool) {
	if path == "user" {
		return s.text(alice), true
	}

	if path == "personal_access_tokens/self" {
		return `{"scopes":["api"]}`, true
	}

	rest, isProject := strings.CutPrefix(path, projectRoot)
	if !isProject {
		return "", false
	}

	if method != methodGet {
		return "{}", true
	}

	return s.read(rest)
}

func (s *fakeServer) read(rest string) (string, bool) {
	if body, found := s.single(rest); found {
		return body, true
	}

	if strings.HasPrefix(rest, "/merge_requests?") {
		return s.list(rest), true
	}

	return s.other(rest)
}

// single answers the reads of one merge request.
func (s *fakeServer) single(rest string) (string, bool) {
	hole, isHole := holes()[number(rest)]

	switch {
	case rest == "/merge_requests/7", rest == "/merge_requests/14":
		row := sevenRead()
		row.IID = number(rest)

		return s.text(row), true
	case isHole && strings.HasPrefix(rest, "/merge_requests/") && !strings.Contains(strings.TrimPrefix(rest, "/merge_requests/"), "/"):
		return s.text(hole), true
	case strings.HasSuffix(rest, "/approvals"):
		return s.approvals(rest), true
	case strings.HasSuffix(rest, "/discussions"):
		return s.discussions(), true
	case strings.HasSuffix(rest, "/commits"):
		return s.commits(), true
	case strings.HasSuffix(rest, "/closes_issues"):
		return s.closes(rest), true
	}

	return "", false
}

// number reads the number of the merge request that a path names, or 0.
func number(rest string) int {
	rest = strings.TrimPrefix(rest, "/merge_requests/")

	digits, _, _ := strings.Cut(rest, "/")

	n := 0
	for _, r := range digits {
		n = n*10 + int(r-'0')
	}

	return n
}

func (s *fakeServer) approvals(rest string) string {
	if number(rest) != forgetest.Seven {
		return `{"approved_by":[]}`
	}

	return `{"approved_by":[{"user":{"id":1,"username":"alice"},"approved_at":"2026-02-02T00:00:00Z"}]}`
}

func (s *fakeServer) discussions() string {
	talk := fakeNote{ID: 1, Body: forgetest.SevenComment, CreatedAt: "2026-02-01T00:00:00Z", Author: bob}
	inline := fakeNote{ID: 2, Resolvable: true, Body: forgetest.SevenInline, CreatedAt: "2026-02-01T00:00:00Z", Author: bob, Position: &fakePosition{NewPath: "a.go", NewLine: 3}}

	return s.text([]fakeThread{{Notes: []fakeNote{talk}}, {Notes: []fakeNote{inline}}})
}

func (s *fakeServer) commits() string {
	return s.text([]fakeCommit{
		{ID: "c1", Title: "one", Message: "one", CommittedDate: "2026-02-01T00:00:00Z", AuthorEmail: "a@x.org", CommitterEmail: "a@x.org"},
		{ID: "c2", Title: "two", Message: "two", CommittedDate: "2026-02-01T01:00:00Z", AuthorEmail: "a@x.org", CommitterEmail: "b@x.org"},
	})
}

func (s *fakeServer) closes(rest string) string {
	if number(rest) != forgetest.Seven {
		return "[]"
	}

	return `[{"references":{"full":"group/sub/project#12"}},{"references":{"full":"other-org/other-repo#3"}}]`
}

// list answers the lists of merge requests. The query says which list it is.
func (s *fakeServer) list(rest string) string {
	switch {
	case strings.Contains(rest, "updated_after"), strings.Contains(rest, "author_username"):
		return s.text([]fakeMR{sevenListed()})
	case strings.Contains(rest, "target_branch=main"):
		return s.text([]fakeMR{sevenListed()})
	case strings.Contains(rest, "target_branch=dev"):
		return s.text([]fakeMR{otherListed()})
	case strings.Contains(rest, "target_branch="+forgetest.HoleBase):
		return s.text([]fakeMR{otherListed(), holeListed()})
	case strings.Contains(rest, "target_branch="):
		return "[]"
	}

	return s.text([]fakeMR{sevenListed(), otherListed()})
}

// other answers the reads that are no merge request: the project, the branches, the jobs, the issues and the members.
func (s *fakeServer) other(rest string) (string, bool) {
	switch {
	case rest == "":
		return `{"default_branch":"main","ci_config_path":"","permissions":{"project_access":{"access_level":40}}}`, true
	case rest == "/repository/branches/"+forgetest.SevenBranch:
		return `{"commit":{"id":"` + forgetest.SevenTip + `"}}`, true
	case strings.HasPrefix(rest, "/pipelines/5/jobs"):
		return `[{"name":"build","status":"success"}]`, true
	case rest == "/jobs/9":
		return `{"status":"success"}`, true
	case rest == "/issues/5":
		return `{"state":"opened","assignees":[{"id":2,"username":"bob"}]}`, true
	case rest == "/issues/6":
		return `{"state":"closed","assignees":[]}`, true
	case strings.HasPrefix(rest, "/members/all/"):
		return `{"access_level":50}`, true
	}

	return "", false
}

// newServer returns the fake. A broken fake fails every call.
func newServer(t *testing.T, broken bool) *fakeServer {
	t.Helper()

	return &fakeServer{t: t, broken: broken}
}
