package gitlab_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/tobocop2/beehest/internal/forge/gitlab"
	"github.com/tobocop2/beehest/internal/model"
)

const repo = "group/sub/project"

// answer is what the fake glab prints for the requests whose words it holds.
type answer struct {
	words  []string
	stdout string
	stderr string
	code   int
}

// fakeGlab answers a glab call with the first plan whose words all appear in the call, newest plan first. A call that no plan fits exits 99.
type fakeGlab struct {
	mu    sync.Mutex
	plans []answer
	Calls [][]string
}

func (g *fakeGlab) on(stdout string, words ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.plans = append([]answer{{words: words, stdout: stdout}}, g.plans...)
}

func (g *fakeGlab) fail(stderr string, words ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.plans = append([]answer{{words: words, stderr: stderr, code: 1}}, g.plans...)
}

// Run implements proc.Runner.
func (g *fakeGlab) Run(_ context.Context, args []string) model.CommandResult {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.Calls = append(g.Calls, args)
	joined := strings.Join(args, " ")

	for _, plan := range g.plans {
		if holdsAll(joined, plan.words) {
			return model.CommandResult{Stdout: plan.stdout, Stderr: plan.stderr, ExitCode: plan.code}
		}
	}

	return model.CommandResult{Stderr: "no plan fits: " + joined, ExitCode: 99}
}

func holdsAll(text string, words []string) bool {
	for _, word := range words {
		if !strings.Contains(text, word) {
			return false
		}
	}

	return true
}

func newForge(t *testing.T, run *fakeGlab) *gitlab.Forge {
	t.Helper()

	f, err := gitlab.New(repo, "", run)
	if err != nil {
		t.Fatal(err)
	}

	return f
}
