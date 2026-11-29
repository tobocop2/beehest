package gitlab_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	branchRead     = "/repository/branches/main"
	protectedPath  = "/protected_branches"
	statusChecksOf = "/external_status_checks"
)

// protectionRun is a project with the given setting, a main branch that a rule protects or not, the rules, and the external status checks.
func protectionRun(needed, protected bool, rules, checks string) *fakeGlab {
	flag := map[bool]string{true: "true", false: "false"}
	run := &fakeGlab{}

	run.on(`{"only_allow_merge_if_all_status_checks_passed":`+flag[needed]+`}`, projectRead)
	run.on(`{"protected":`+flag[protected]+`}`, branchRead)
	run.on(rules, protectedPath)
	run.on(checks, statusChecksOf)

	return run
}

const someChecks = `[{"id":1,"name":"everywhere"},{"id":2,"name":"release","protected_branches":[{"name":"rel*"}]},{"id":3,"name":"main-only","protected_branches":[{"name":"main"}]}]`

func TestProtection_ReadsWhatAMergeIntoTheBranchRequires(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		needed        bool
		rules, checks string
		want          model.Protection
	}{
		{"only a merge request pushes, and the checks apply", true, `[{"name":"main","push_access_levels":[{"access_level":0}]}]`, someChecks,
			model.Protection{PullRequest: true, RequiredStatuses: []string{"everywhere", "main-only"}}},
		{"a rule with a wildcard", true, `[{"name":"ma*","push_access_levels":[{"access_level":0}]}]`, `[]`,
			model.Protection{PullRequest: true, RequiredStatuses: []string{}}},
		{"a developer can push", false, `[{"name":"main","push_access_levels":[{"access_level":30}]}]`, someChecks,
			model.Protection{RequiredStatuses: []string{}}},
		{"a mix of levels", false, `[{"name":"main","push_access_levels":[{"access_level":0},{"access_level":40}]}]`, someChecks,
			model.Protection{RequiredStatuses: []string{}}},
		{"a rule with no level", false, `[{"name":"main"}]`, someChecks, model.Protection{RequiredStatuses: []string{}}},
		{"a rule for another branch", false, `[{"name":"release/*","push_access_levels":[{"access_level":0}]}]`, someChecks,
			model.Protection{RequiredStatuses: []string{}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := newForge(t, protectionRun(tc.needed, true, tc.rules, tc.checks)).Protection(t.Context(), "main")
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestProtection_ABranchThatNoRuleProtectsHasNone(t *testing.T) {
	t.Parallel()

	run := protectionRun(true, false, `[]`, `[]`)

	got, err := newForge(t, run).Protection(t.Context(), "main")
	require.NoError(t, err)
	assert.Equal(t, model.Protection{RequiredStatuses: []string{}}, got)
}

func TestProtection_AFailedReadIsAnError(t *testing.T) {
	t.Parallel()

	rules := `[{"name":"main","push_access_levels":[{"access_level":0}]}]`
	cases := []struct{ name, failing, message string }{
		{"the branch", branchRead, "cannot read the protection of the branch main"},
		{"the rules", protectedPath, "cannot read the protection of the branch main"},
		{"the project", projectOnly, "cannot read the project"},
		{"the checks", statusChecksOf, "cannot read the external status checks"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := protectionRun(true, true, rules, someChecks)
			run.fail("glab: 500 Server Error", tc.failing)

			got, err := newForge(t, run).Protection(t.Context(), "main")
			require.ErrorContains(t, err, tc.message)
			assert.Equal(t, model.Protection{RequiredStatuses: []string{}}, got)
		})
	}
}
