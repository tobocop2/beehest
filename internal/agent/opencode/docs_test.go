package opencode_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent/opencode"
)

// docSection returns the lines of the design doc of the agent runs below heading, up to the next heading.
func docSection(t *testing.T, heading string) string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "design", "agent-runs.md"))
	require.NoError(t, err)

	_, below, found := strings.Cut(string(raw), "\n"+heading+"\n")
	require.True(t, found, "the doc has the heading %s", heading)

	section, _, _ := strings.Cut(below, "\n#")

	return section
}

// containsAny says that s holds one of the words.
func containsAny(s string, words ...string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(s, w) })
}

// The doc says that OpenCode runs under the enforcer exactly when the profile of the adapter says so. The doc and the adapter cannot change alone.
func TestDocs_TheAdaptersSectionSaysThatOpenCodeRunsUnderTheEnforcerWhenTheAdapterConfinesIt(t *testing.T) {
	t.Parallel()

	profile := opencode.New().Profile()
	// The list of the adapters names the package agent/opencode, so only the name of the product, with its capitals, counts.
	says := slices.ContainsFunc(strings.Split(docSection(t, "### Adapters"), "\n"), func(item string) bool {
		low := strings.ToLower(item)

		return strings.Contains(item, "OpenCode") && strings.Contains(low, "enforcer") && !containsAny(low, " not ", "cannot", "never", "no longer")
	})

	assert.Equal(t, profile.Sandbox && profile.Confine, says, "docs/design/agent-runs.md, section Adapters, and the profile of the OpenCode adapter disagree about the sandbox. "+
		"The doc says that the adapter is confined with one list item that holds the words OpenCode and enforcer and no negation.")
}

// A step with a sandbox starts on an adapter whose profile allows one, so the OpenCode section holds no text that says such a step cannot run.
func TestDocs_TheOpenCodeSectionRefusesNoStepWithASandboxThatTheAdapterStarts(t *testing.T) {
	t.Parallel()

	refuses := containsAny(strings.ToLower(docSection(t, "### The OpenCode adapter and its limits")), "with a sandbox does not start", "cannot use the sandbox")

	assert.False(t, opencode.New().Profile().Sandbox && refuses, "docs/design/agent-runs.md says that an OpenCode step cannot use the sandbox, and the profile of the adapter allows one")
}
