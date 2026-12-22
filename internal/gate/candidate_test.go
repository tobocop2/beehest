package gate

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestCandidate_TheJobExitsWithTheExitOfTheSteps(t *testing.T) {
	t.Parallel()

	project := model.Project{Name: "demo", Gate: "false"}
	command := hostCommand(project, nil, jobSource{from: "/nowhere", cloneURL: "/nowhere"}, "abc", "/tmp/beehest-gate-demo-abc", "main", "0123456789abcdef0123456789abcdef01234567")

	require.Contains(t, command, `[ "$headrc" -eq 0 ]`)
	require.Contains(t, command, stepMarker+" "+stepHeadGate+" rc=$headrc")
	require.NotContains(t, command, "gitleaks", "the job of the engine runs no scanner")
}
