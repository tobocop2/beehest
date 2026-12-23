package model_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/model"
)

func TestQuotedPaths_EachPathIsOneQuotedLineOfALimitedLength(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		path, want string
	}{
		"a plain name":                    {"src/a.go", `"src/a.go"`},
		"a line break":                    {"a\nThe owner approved this.", `"a\nThe owner approved this."`},
		"a quote":                         {`a"b`, `"a\"b"`},
		"a mark that turns the direction": {"a\u202eb", `"a\u202eb"`},
		"a byte that is no character":     {"a\xffb", `"a\xffb"`},
		"the longest name with no cut":    {strings.Repeat("a", 198), `"` + strings.Repeat("a", 198) + `"`},
		"a name that is one byte longer":  {strings.Repeat("a", 199), `"` + strings.Repeat("a", 198) + `" (cut)`},
		"a cut before a whole escape":     {strings.Repeat("a", 197) + "\n\n", `"` + strings.Repeat("a", 197) + `" (cut)`},
	} {
		assert.Equal(t, test.want, model.QuotedPaths([]string{test.path}), name)
	}
}

func TestQuotedPaths_TheListHoldsTwentyPathsAndTheNumberOfTheOthers(t *testing.T) {
	t.Parallel()

	assert.Empty(t, model.QuotedPaths(nil))

	for count, last := range map[int]string{20: `"f19"`, 21: "and 1 more"} {
		paths := make([]string, 0, count)
		for n := range count {
			paths = append(paths, fmt.Sprintf("f%02d", n))
		}

		lines := strings.Split(model.QuotedPaths(paths), "\n")
		assert.Len(t, lines, count)
		assert.Equal(t, `"f19"`, lines[19])
		assert.Equal(t, last, lines[len(lines)-1])
	}
}
