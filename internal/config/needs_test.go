package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestLoad_NeedsNamesTheProgramsOfTheGate(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(goodProject+`, needs = {"programs": ["yq", "jq"], "setup": "export PATH=$HOME/go/bin:$PATH && "}`))
	require.Empty(t, problems)
	assert.Equal(t, model.Needs{Programs: []string{"yq", "jq"}, Setup: "export PATH=$HOME/go/bin:$PATH && "}, project.Needs)

	project, problems = loadProjectText(t, call(goodProject))
	require.Empty(t, problems)
	assert.Empty(t, project.Needs.Programs, "a project that names no program needs none")
}

func TestLoad_NeedsRefusesAValueThatNamesNoProgram(t *testing.T) {
	t.Parallel()

	for value, said := range map[string]string{
		`["yq"]`:                               "want a dict",
		`{}`:                                   "names no program",
		`{"programs": []}`:                     "names no program",
		`{"programs": "yq"}`:                   "want a list of program names",
		`{"programs": [""]}`:                   "want the name of one program",
		`{"programs": ["yq jq"]}`:              "want the name of one program",
		`{"programs": ["-v"]}`:                 "want the name of one program",
		`{"programs": ["--"]}`:                 "want the name of one program",
		`{"programs": [1]}`:                    "want the name of one program",
		`{"programs": ["yq"], "setup": 1}`:     "`setup` got int",
		`{"programs": ["yq"], "path": "/bin"}`: `unknown key "path"`,
		`{1: ["yq"], "programs": ["yq"]}`:      "unknown key 1",
	} {
		_, problems := loadProjectText(t, call(goodProject+", needs = "+value))

		require.Len(t, problems, 1, value)
		require.ErrorContains(t, problems[0], said, value)
		require.ErrorContains(t, problems[0], "needs", value)
	}
}
