package claude_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/agent/claude"
)

func TestCalls_TheInitLineOfAKnownVersionSaysThatTheCLIReportsOnAnInterrupt(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		line string
		want bool
	}{
		"the_first_proven_version": {`{"type":"system","subtype":"init","claude_code_version":"2.1.346"}`, true},
		"a_later_version":          {`{"type":"system","subtype":"init","claude_code_version":"2.2.0"}`, true},
		"a_pre_release_of_it":      {`{"type":"system","subtype":"init","claude_code_version":"2.1.346-beta.1"}`, false},
		"a_later_pre_release":      {`{"type":"system","subtype":"init","claude_code_version":"2.1.347-beta.1"}`, true},
		"the_version_before_it":    {`{"type":"system","subtype":"init","claude_code_version":"2.1.345"}`, false},
		"a_version_of_no_probe":    {`{"type":"system","subtype":"init","claude_code_version":"2.1.285"}`, false},
		"no_version":               {`{"type":"system","subtype":"init"}`, false},
		"a_version_of_no_number":   {`{"type":"system","subtype":"init","claude_code_version":"dev"}`, false},
		"another_system_line":      {`{"type":"system","subtype":"status","claude_code_version":"2.1.346"}`, false},
		"a_line_of_another_type":   {`{"type":"result","subtype":"init","claude_code_version":"2.1.346"}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.want, claude.New(nil).Calls(c.line).ReportsOnInterrupt)
		})
	}
}
