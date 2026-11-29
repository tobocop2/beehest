package gitlab_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

func pipelineAnswer(sha, nodes, more string) string {
	return `{"data":{"project":{"mergeRequest":{"headPipeline":{"sha":"` + sha +
		`","securityReportFindings":{"nodes":` + nodes + `,"pageInfo":{"hasNextPage":` + more + `}}}}}}}`
}

func TestProbe_AlertsAreMissingWhenTheTokenIsRefusedOrTheFieldIsUnknown(t *testing.T) {
	t.Parallel()

	refused := &fakeGlab{}
	refused.fail("glab: 403 Forbidden", "graphql")

	unknown := &fakeGlab{}
	unknown.on(`{"errors":[{"message":"Field 'securityReportFindings' doesn't exist on type 'Pipeline'"}]}`, "graphql")

	for _, run := range []*fakeGlab{refused, unknown} {
		require.ErrorIs(t, newForge(t, run).Probe(t.Context(), forge.AbilityAlerts), forge.ErrNoCapability)
	}
}

func TestProbe_AlertsWorkWhenTheFieldAnswersOrTheMergeRequestIsMissing(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(`{"data":{"project":{"mergeRequest":null}},"errors":[{"message":"no such merge request"}]}`, "graphql")

	require.NoError(t, newForge(t, run).Probe(t.Context(), forge.AbilityAlerts))
}

func TestProbe_AFailedAlertsProbeIsNotAMissingAbility(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail("glab: 500 Server Error", "graphql")

	err := newForge(t, run).Probe(t.Context(), forge.AbilityAlerts)
	require.ErrorContains(t, err, "cannot probe the security findings")
	assert.NotErrorIs(t, err, forge.ErrNoCapability)
}

func TestOpenAlerts_NumbersTheFindingsOfThePipelineOfTheCommit(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on(pipelineAnswer(commitA, `[{"title":"SQL injection","severity":"HIGH"},{"title":"Weak hash","severity":"LOW"}]`, "false"), "graphql")

	got, err := newForge(t, run).OpenAlerts(t.Context(), 7, commitA)
	require.NoError(t, err)
	assert.Equal(t, []model.Alert{{Number: 1, Rule: "SQL injection", Severity: "HIGH"}, {Number: 2, Rule: "Weak hash", Severity: "LOW"}}, got)
}

func TestOpenAlerts_RefusesAnAnswerThatCannotProveTheFindings(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, answer, message string }{
		{"a pipeline of another commit", pipelineAnswer("fedcba", `[]`, "false"), "head pipeline is for"},
		{"findings of more than one page", pipelineAnswer(commitA, `[]`, "true"), "more than one page"},
		{"an error of the query", `{"errors":[{"message":"bad"},{"message":"worse"}]}`, "bad; worse"},
		{"no data", `{"data":null}`, "no head pipeline"},
		{"no project", `{"data":{"project":null}}`, "no head pipeline"},
		{"no merge request", `{"data":{"project":{"mergeRequest":null}}}`, "no head pipeline"},
		{"no head pipeline", `{"data":{"project":{"mergeRequest":{"headPipeline":null}}}}`, "no head pipeline"},
		{"no findings", `{"data":{"project":{"mergeRequest":{"headPipeline":{"sha":"` + commitA + `"}}}}}`, "no head pipeline"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := &fakeGlab{}
			run.on(tc.answer, "graphql")

			got, err := newForge(t, run).OpenAlerts(t.Context(), 7, commitA)
			require.ErrorContains(t, err, tc.message)
			assert.Nil(t, got)
		})
	}
}

func TestOpenAlerts_AFailedQueryIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.fail("glab: 500 Server Error", "graphql")

	_, err := newForge(t, run).OpenAlerts(t.Context(), 7, commitA)
	require.ErrorContains(t, err, "cannot read the security findings of pull request 7")
}

func TestOpenAlerts_AnAnswerThatIsNotJSONIsAnError(t *testing.T) {
	t.Parallel()

	run := &fakeGlab{}
	run.on("not json", "graphql")

	_, err := newForge(t, run).OpenAlerts(t.Context(), 7, commitA)
	require.Error(t, err)
}
