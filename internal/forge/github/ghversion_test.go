package github_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestRequireGh_TakesGhFrom2940On(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ printed, want string }{
		"the oldest":          {printed: "gh version 2.94.0 (2026-05-01)\n"},
		"a newer one":         {printed: "gh version 2.101.0 (2026-09-15)\nhttps://github.com/cli/cli/releases/tag/v2.101.0\n"},
		"a newer major":       {printed: "gh version 3.0.0\n"},
		"a package build":     {printed: "gh version 2.94.0-1 (2026-05-01)\n"},
		"one before":          {printed: "gh version 2.93.0 (2026-04-01)\n", want: "beehest needs gh 2.94.0 or newer; found 2.93.0"},
		"an old one":          {printed: "gh version 2.4.0+dfsg1 (2022-03-23)\n", want: "found 2.4.0"},
		"no version":          {printed: "gh version DEV\n", want: `cannot read a version from "gh version DEV". Upgrade gh, or put a newer gh first on the PATH`},
		"another program":     {printed: "version 9.9.9\n", want: `cannot read a version from "version 9.9.9"`},
		"nothing on the exit": {printed: "", want: `cannot read a version from ""`},
	} {
		run := &proctest.Scripted{}
		run.Plan(tc.printed, "--version")

		err := forgegithub.RequireGh(context.Background(), run)
		if tc.want == "" {
			require.NoError(t, err, name)

			continue
		}

		require.ErrorContains(t, err, tc.want, name)
	}
}

func TestRequireGh_RefusesAGhThatDoesNotRun(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.PlanResult(model.CommandResult{ExitCode: 127, Stderr: "gh: not found"}, "--version")

	err := forgegithub.RequireGh(context.Background(), run)
	require.ErrorContains(t, err, "cannot run `gh --version`. beehest needs gh 2.94.0 or newer. Repair or reinstall gh, or put another gh first on the PATH")
	assert.Contains(t, err.Error(), "gh: not found")
}
