package gitlab

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	findingsField = "securityReportFindings"
	alertsReason  = "the security findings of a pipeline need GitLab Ultimate"
	graphqlPath   = "graphql"
	cmdGraphQL    = "glab api graphql"
)

// finding is one security finding of a pipeline.
type finding struct {
	Title    string `json:"title"`
	Severity string `json:"severity"`
}

type findingPage struct {
	Nodes    []finding `json:"nodes"`
	PageInfo struct {
		HasNextPage bool `json:"hasNextPage"`
	} `json:"pageInfo"`
}

type headPipeline struct {
	SHA      string       `json:"sha"`
	Findings *findingPage `json:"securityReportFindings"`
}

type mergeRequestNode struct {
	HeadPipeline *headPipeline `json:"headPipeline"`
}

type projectNode struct {
	MergeRequest *mergeRequestNode `json:"mergeRequest"`
}

// graphqlAnswer is the answer of GitLab to a GraphQL query: the data, or the errors.
type graphqlAnswer struct {
	Data *struct {
		Project *projectNode `json:"project"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// query runs a GraphQL query and decodes the answer.
func (f *Forge) query(ctx context.Context, text string) (graphqlAnswer, error) {
	out, err := f.do(ctx, call{method: methodPost, path: graphqlPath, fields: []string{"query=" + text}})
	if err != nil {
		return graphqlAnswer{}, err
	}

	return model.Decode[graphqlAnswer](cmdGraphQL, out)
}

// findingsQuery asks for the findings of the head pipeline of a merge request. The project path holds only letters, digits, dots, underscores, hyphens and slashes.
func (f *Forge) findingsQuery(pr int) string {
	return fmt.Sprintf(`query { project(fullPath: %q) { mergeRequest(iid: "%d") { headPipeline { sha %s(first: 100) { nodes { title severity } pageInfo { hasNextPage } } } } } }`,
		f.repo, pr, findingsField)
}

// messages joins the messages of the errors of an answer.
func (a graphqlAnswer) messages() string {
	words := make([]string, len(a.Errors))
	for i, one := range a.Errors {
		words[i] = one.Message
	}

	return strings.Join(words, "; ")
}

// probeAlerts asks for the findings of a merge request that does not exist. A plan that has the field answers with no error about the field, or with a missing merge request.
// An answer that names the field as unknown, and a refused token, are a plan without the ability.
func (f *Forge) probeAlerts(ctx context.Context) error {
	answer, err := f.query(ctx, f.findingsQuery(0))
	if isStatus(err, httpForbidden) {
		return forge.NoCapability(forge.AbilityAlerts, alertsReason)
	}

	if err != nil {
		return refuse(err, "cannot probe the security findings of %s", f.repo)
	}

	if strings.Contains(answer.messages(), findingsField) {
		return forge.NoCapability(forge.AbilityAlerts, alertsReason)
	}

	return nil
}

// OpenAlerts returns the security findings of the head pipeline of a merge request, and only when that pipeline is for sha.
// No head pipeline, a pipeline of another commit, an error of the query and a list of more than one page are refusals, never an empty list.
func (f *Forge) OpenAlerts(ctx context.Context, pr int, sha string) ([]model.Alert, error) {
	base := "cannot read the security findings of pull request " + strconv.Itoa(pr)

	answer, err := f.query(ctx, f.findingsQuery(pr))
	if err != nil {
		return nil, refuse(err, "%s", base)
	}

	if len(answer.Errors) > 0 {
		return nil, forge.Refuse("%s: %s", base, answer.messages())
	}

	return alertsOf(answer.headPipeline(), sha, base)
}

// alertsOf turns the findings of the head pipeline into alerts. A pipeline of another commit, and findings that fill more than one page, are refusals.
func alertsOf(pipeline *headPipeline, sha, base string) ([]model.Alert, error) {
	if pipeline == nil || pipeline.Findings == nil {
		return nil, forge.Refuse("%s: it has no head pipeline with findings", base)
	}

	if pipeline.SHA != sha || pipeline.Findings.PageInfo.HasNextPage {
		return nil, forge.Refuse("%s: the head pipeline is for %s, not %s, or its findings fill more than one page", base, pipeline.SHA, sha)
	}

	alerts := make([]model.Alert, len(pipeline.Findings.Nodes))
	for i, one := range pipeline.Findings.Nodes {
		alerts[i] = model.Alert{Number: i + 1, Rule: one.Title, Severity: one.Severity}
	}

	return alerts, nil
}

// headPipeline walks the answer down to the head pipeline. A step that the answer lacks gives nil.
func (a graphqlAnswer) headPipeline() *headPipeline {
	if a.Data == nil || a.Data.Project == nil || a.Data.Project.MergeRequest == nil {
		return nil
	}

	return a.Data.Project.MergeRequest.HeadPipeline
}
