package gitlab_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	pushRulePath = "/push_rule"
	tokenPath    = "personal_access_tokens/self"
)

// ciRun is a fake glab with a project that has a CI path and a project role, a token with scopes, and a push rule.
func ciRun(ciPath, access, scopes, rule string) *fakeGlab {
	run := &fakeGlab{}
	run.on(`{"ci_config_path":"`+ciPath+`","permissions":{`+access+`}}`, projectRead)
	run.on(`{"scopes":`+scopes+`}`, tokenPath)
	run.on(rule, pushRulePath)

	return run
}

func TestCanWriteCI_AnswersFromTheRoleTheScopesAndThePushRule(t *testing.T) {
	t.Parallel()

	developer := `"project_access":{"access_level":30}`
	cases := []struct {
		name, ciPath, access, scopes, rule string
		want                               model.CIWrite
	}{
		{"a developer with the api scope", "", developer, `["api"]`, `{}`, model.CIWriteYes},
		{"a developer with the write scope", ".gitlab-ci.yml", developer, `["write_repository"]`, `{}`, model.CIWriteYes},
		{"a role through the group", "", `"group_access":{"access_level":40}`, `["api"]`, `{}`, model.CIWriteYes},
		{"a reporter", "", `"project_access":{"access_level":20}`, `["api"]`, `{}`, model.CIWriteNo},
		{"no role", "", ``, `["api"]`, `{}`, model.CIWriteNo},
		{"a token that only reads", "", developer, `["read_api"]`, `{}`, model.CIWriteNo},
		{"a token with no scope", "", developer, `[]`, `{}`, model.CIWriteUnknown},
		{"a push rule with a file name rule", "", developer, `["api"]`, `{"file_name_regex":"^ci"}`, model.CIWriteUnknown},
		{"a file in another project", "ci.yml@group/other", developer, `["api"]`, `{}`, model.CIWriteNo},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := newForge(t, ciRun(tc.ciPath, tc.access, tc.scopes, tc.rule)).CanWriteCI(t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCanWriteCI_AProjectWithNoPushRuleHasNoRule(t *testing.T) {
	t.Parallel()

	run := ciRun("", `"project_access":{"access_level":30}`, `["api"]`, ``)
	run.fail("glab: 404 Not Found", pushRulePath)

	got, err := newForge(t, run).CanWriteCI(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.CIWriteYes, got)
}

func TestCanWriteCI_AFileInAnotherProjectNeedsNoTokenRead(t *testing.T) {
	t.Parallel()

	run := ciRun("ci.yml@group/other", "", `["api"]`, `{}`)

	got, err := newForge(t, run).CanWriteCI(t.Context())
	require.NoError(t, err)
	assert.Equal(t, model.CIWriteNo, got)
	assert.Len(t, run.Calls, 1)
}

func TestCanWriteCI_AFailedReadIsAnErrorAndAnUnknownAnswer(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, failing, message string }{
		{"the project", projectRead, "cannot read the CI file path"},
		{"the token", tokenPath, "cannot read the scopes"},
		{"the push rule", pushRulePath, "cannot read the push rule"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := ciRun("", `"project_access":{"access_level":30}`, `["api"]`, `{}`)
			run.fail("glab: 500 Server Error", tc.failing)

			got, err := newForge(t, run).CanWriteCI(t.Context())
			require.ErrorContains(t, err, tc.message)
			assert.Equal(t, model.CIWriteUnknown, got)
		})
	}
}
