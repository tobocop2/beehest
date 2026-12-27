package merge_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	webCommitter = "forge-web"
	strayHead    = "REFUSE: these commits of ours carry an address other than me@x:"
	strayFix     = "  Set the address with `git config --global user.email` in your home folder, write the commits again in a new clone of your own, then push and gate the new head."
	shortCommit  = "  bbbbbbbbb"
)

// addressCase is a pull request of login with one commit. A nil refusal is a pull request that the guard passes.
type addressCase struct {
	login     string
	commit    map[string]any
	by        []model.Committer
	stray     bool
	addresses []string
}

func addressCases() map[string]addressCase {
	mine := commitJSON(meMail, me, "fix", "")
	nobody := commitJSON(meMail, me, "fix", "")
	nobody["authors"] = []any{}

	return map[string]addressCase{
		"both addresses are ours":           {login: me, commit: mine, by: []model.Committer{{Login: me, Email: meMail}}},
		"our address in other case":         {login: me, commit: commitJSON("ME@X", me, "fix", ""), by: []model.Committer{{Email: "Me@X"}}},
		"the forge made the commit":         {login: me, commit: mine, by: []model.Committer{{Login: "Forge-Web", Email: "noreply@forge"}}},
		"work of another account":           {login: dev, commit: commitJSON("old@x", dev, "fix", ""), by: []model.Committer{{Login: dev, Email: "old@x"}}},
		"another address of the author":     {login: me, commit: commitJSON("old@x", me, "fix", ""), by: []model.Committer{{Email: meMail}}, stray: true, addresses: []string{"author old@x"}},
		"a private address of the forge":    {login: me, commit: commitJSON("1+me@noreply", me, "fix", ""), by: []model.Committer{{Email: meMail}}, stray: true, addresses: []string{"author 1+me@noreply"}},
		"another address of the committer":  {login: me, commit: mine, by: []model.Committer{{Login: me, Email: "old@x"}}, stray: true, addresses: []string{"committer old@x"}},
		"a commit of the engine":            {login: me, commit: mine, by: []model.Committer{{Email: "beehest@localhost"}}, stray: true, addresses: []string{"committer beehest@localhost"}},
		"a committer with no address":       {login: me, commit: mine, by: []model.Committer{{Login: me}}, stray: true, addresses: []string{"committer ?"}},
		"another address in both of them":   {login: me, commit: commitJSON("old@x", me, "fix", ""), by: []model.Committer{{Email: "older@x"}}, stray: true, addresses: []string{"author old@x", "committer older@x"}},
		"a commit whose author is not read": {login: me, commit: nobody, by: []model.Committer{{Email: meMail}}, stray: true, addresses: []string{"no linked account"}},
	}
}

func TestIdentity_ACommitOfOursWithAnotherAddressIsNotHandedOver(t *testing.T) {
	t.Parallel()

	for name, one := range addressCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := draftWorld(t, map[string]any{"author": map[string]any{"login": one.login}, "commits": []any{one.commit}})
			w.committers = one.by
			req := request()
			req.WebCommitter = webCommitter
			result := w.handOver(req)

			if !one.stray {
				assert.Equal(t, merge.Done, result.Stop, all(result))
				assert.Equal(t, []string{"SetDraft 5 false"}, w.writes)

				return
			}

			assert.Equal(t, merge.Refused, result.Stop)
			assert.Equal(t, merge.Plain, result.Reason)
			assert.Empty(t, w.writes)

			for _, address := range one.addresses {
				assert.Contains(t, all(result), address)
			}
		})
	}
}

func TestIdentity_TheRefusalNamesTheCommitsAndKeepsTheAddressInTheDetail(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, map[string]any{"author": map[string]any{"login": me}, "commits": []any{commitJSON("old@x", me, "fix", "")}})
	w.committers = []model.Committer{{Email: meMail}}
	result := w.handOver(request())

	assert.Equal(t, []string{strayHead, shortCommit, strayFix}, result.Refusal)
	assert.Contains(t, result.Lines, shortCommit+" author old@x")
}

func TestIdentity_CommitsWrittenAgainInANewCloneWithTheAddressOfTheTextPass(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	git := func(dir string, args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // the test runs git with its own arguments
		cmd.Dir = dir

		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))

		return strings.TrimSpace(string(out))
	}
	handOver := func(dir string) merge.Result {
		author, committer, _ := strings.Cut(git(dir, "log", "-1", "--format=%ae %ce"), " ")
		w := draftWorld(t, map[string]any{"author": map[string]any{"login": me}, "commits": []any{commitJSON(author, me, "fix", "")}})
		w.committers = []model.Committer{{Login: me, Email: committer}}

		return w.handOver(request())
	}

	home := t.TempDir()
	old, clone := filepath.Join(home, "old"), filepath.Join(home, "clone")

	git(home, "config", "--global", "user.name", "Me")
	git(home, "config", "--global", "user.email", "old@x")
	git(home, "init", "-q", old)
	git(old, "commit", "-q", "--allow-empty", "-m", "fix")

	refused := handOver(old)
	require.Equal(t, merge.Refused, refused.Stop)
	require.Contains(t, refused.Refusal, strayFix)

	git(home, "config", "--global", "user.email", meMail)
	git(home, "clone", "-q", old, clone)
	git(clone, "commit", "-q", "--amend", "--allow-empty", "--reset-author", "-m", "fix")

	assert.Equal(t, merge.Done, handOver(clone).Stop)
}

func TestIdentity_TheForgeAsCommitterPassesOnlyWhenTheRequestNamesIt(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, map[string]any{"author": map[string]any{"login": me}, "commits": []any{commitJSON(meMail, me, "fix", "")}})
	w.committers = []model.Committer{{Email: "noreply@forge"}}

	assert.Equal(t, merge.Refused, w.handOver(request()).Stop, "a committer with no login is not the forge when the request names no such login")
	assert.Empty(t, w.writes)
}

func TestIdentity_ACommitThatArrivesAfterTheCountHasAnUnknownCommitterAndIsRefused(t *testing.T) {
	t.Parallel()

	mine := commitJSON(meMail, me, "fix", "")
	late := commitJSON(meMail, me, "late", "")
	late["oid"] = strings.Repeat("d", 40)

	w := draftWorld(t, map[string]any{"author": map[string]any{"login": me}, "commits": []any{mine, late}})
	w.counts = &counts{commits: 1, files: 1}
	w.committers = []model.Committer{{Login: me, Email: meMail}}
	result := w.handOver(request())

	assert.Equal(t, []string{strayHead, "  ddddddddd", strayFix}, result.Refusal)
	assert.Contains(t, result.Lines, "  ddddddddd committer ?")
	assert.Empty(t, w.writes)
}

func TestIdentity_ThePullRequestOfTheWriterAccountIsOurs(t *testing.T) {
	t.Parallel()

	w := draftWorld(t, map[string]any{"author": map[string]any{"login": "poster"}, "commits": []any{commitJSON("old@x", me, "fix", "")}})
	w.committers = []model.Committer{{Email: meMail}}
	req := request()
	req.Writer = func(context.Context) (string, error) { return "poster", nil }

	assert.Equal(t, []string{strayHead, shortCommit, strayFix}, w.handOver(req).Refusal)
}

func TestIdentity_AnApprovedPullRequestOfOursWithAnotherAddressIsNotMerged(t *testing.T) {
	t.Parallel()

	w := newWorld(t).set(t, map[string]any{"author": map[string]any{"login": me}, "commits": []any{commitJSON("old@x", me, "fix", "")}})
	w.committers = []model.Committer{{Email: meMail}}
	req := request()
	req.Answered = []string{"ann"}
	result := w.run(req)

	assert.Equal(t, merge.Refused, result.Stop)
	assert.Equal(t, strayHead, result.Refusal[0])
	assert.Empty(t, w.writes)
}
