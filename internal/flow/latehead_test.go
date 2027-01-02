package flow

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// lateForge is a forge that gives the heads of a script, one for each read, and the last one again after that. waits are the pauses that the engine asked for between two reads.
type lateForge struct {
	mu    sync.Mutex
	heads []string
	reads int
	waits []time.Duration
}

func (f *lateForge) next() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	head := f.heads[min(f.reads, len(f.heads)-1)]
	f.reads++

	return head
}

// pause is the clock of the tests: it records the wait and returns at once.
func (f *lateForge) pause(_ context.Context, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.waits = append(f.waits, d)

	return nil
}

// lateWorld is the forge that the real check of a preflight reads: each read of the pull request takes the next head of the script.
type lateWorld struct {
	*shipWorld
	late *lateForge
	t    *testing.T
}

func (w lateWorld) PRView(context.Context, int, ...string) (model.PullRequest, error) {
	return preflightPull(w.t, w.late.next(), nil), nil
}

func TestLateHead_APreflightAfterAPushWaitsForTheForgeToGiveThePushedHead(t *testing.T) {
	t.Parallel()

	h, late := newHarness(t), &lateForge{heads: []string{headA, headA, headB}}
	h.preflight = preflightOver{world: lateWorld{shipWorld: &shipWorld{}, late: late, t: t}}
	engine := h.engineWith(t, func(e *Engine) { e.deps.Clock.Pause = late.pause })

	_, err := engine.RunFile(testItem, testProject, writeFlow(t, bodyFlow(`push(branch = "fix-7", head = "`+headB+`", expect = "`+headA+`")
pf = preflight(head = "`+headB+`", name = "r")
command(name = "report", run = ["report", pf.stop, str(pf.code), pf.reason])
`)), modeOff())

	require.NoError(t, err)
	assert.Equal(t, []string{"report UNCHANGED 0 "}, h.commands.ran())
	assert.Len(t, late.waits, 2)
}
