package flow

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFixture_AgreesWithTheFlowModule ties the fixture file of the workflow tests to the flow module: the same builtin names, plus json and struct,
// and the same builtins that need a repository, with the same exempt keyword.
func TestFixture_AgreesWithTheFlowModule(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("../workflow/testdata/fixture-builtins.txt")
	require.NoError(t, err)

	var names []string

	repository := map[string]string{}

	for line := range strings.SplitSeq(string(data), "\n") {
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}

		names = append(names, words[0])

		if len(words) > 1 {
			repository[words[0]] = strings.Join(words[2:], "")
		}
	}

	want := []string{"json", "struct"}
	wantRepository := map[string]string{}

	for _, builtin := range StepModule().Builtins {
		want = append(want, builtin.Name)

		if builtin.NeedsRepository {
			wantRepository[builtin.Name] = builtin.ExemptKeyword
		}
	}

	slices.Sort(names)
	slices.Sort(want)
	want = slices.Compact(want)

	assert.Equal(t, want, names, "the fixture names the builtins of the flow module, json and struct")
	assert.Equal(t, wantRepository, repository, "the fixture marks the builtins of the flow module that need a repository")
}
