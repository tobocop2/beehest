package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/model"
)

func TestRequireGhOfProjects_AsksForTheVersionOnlyWhenAProjectNeedsGh(t *testing.T) {
	github := []string{model.ToolGit, "gh"}
	local := []string{model.ToolGit}

	for name, tc := range map[string]struct {
		printed string
		tools   []string
		want    string
	}{
		"a new gh":                {printed: "gh version 2.101.0", tools: github},
		"an old gh":               {printed: "gh version 2.93.0", tools: github, want: "project b: beehest needs gh 2.94.0 or newer; found 2.93.0"},
		"a gh with no version":    {printed: "gh version DEV", tools: github, want: "project b: beehest needs gh 2.94.0 or newer; cannot read a version"},
		"no gh":                   {tools: github},
		"an old gh and no GitHub": {printed: "gh version 2.0.0", tools: local},
		"no gh and no GitHub":     {tools: local},
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			if tc.printed != "" {
				require.NoError(t, exectest.Write(filepath.Join(bin, "gh"), "#!/bin/sh\necho '"+tc.printed+"'\n"))
			}

			t.Setenv("PATH", bin)

			cfg := config.Config{Projects: map[string]config.Project{
				"a": {Project: model.Project{Name: "a", Tools: local}},
				"b": {Project: model.Project{Name: "b", Tools: tc.tools}},
			}}

			err := requireGhOfProjects(t.Context(), cfg)
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, tc.want)
		})
	}
}
