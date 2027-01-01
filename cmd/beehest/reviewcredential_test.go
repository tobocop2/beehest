package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	forgegithub "github.com/tobocop2/beehest/internal/forge/github"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/reach"
)

// These tests post a review through the entry that the engine calls (pulls.Review) and the real GitHub forge, with a stand-in for gh that records the credential of each call.

const (
	ownerLoginToken = "owner-token-value" //nolint:gosec // a fake value for a stand-in gh
	ownerLoginDir   = "/owner/gh"
	roleConfigDir   = "/role/gh"
)

// reviewPullJSON is what the stand-in answers to the read of the pull request: open, at reviewedHead.
const reviewPullJSON = `{"number":5,"state":"OPEN","headRefOid":"` + reviewedHead + `","baseRefName":"main","author":{"login":"dev"},"assignees":[],"isDraft":false,"labels":[],"body":"","reviews":[],"reviewRequests":[]}`

// ghLog is the record of a stand-in for gh: one line for each call, token|config folder|arguments.
type ghLog struct{ path string }

// standInGh puts a gh on the PATH that records the token and the config folder it was started with, and answers the three calls of a review: the read of the pull request,
// the read of its reviews, and the post. The login of the owner is in the environment of the test, as it is in the environment of the engine.
func standInGh(t *testing.T) (ghLog, string) {
	t.Helper()

	bin := t.TempDir()
	record := filepath.Join(t.TempDir(), "calls")
	script := "#!/bin/sh\n" +
		"[ \"$1\" = --version ] && echo 'gh version 2.101.0' && exit 0\n" +
		"printf '%s|%s|%s\\n' \"$GH_TOKEN\" \"$GH_CONFIG_DIR\" \"$(printf '%s' \"$*\" | tr '\\n' ' ')\" >> " + record + "\n" +
		"case \"$*\" in\n" +
		"  'pr view'*) printf '%s' '" + reviewPullJSON + "' ;;\n" +
		"  *'-X POST'*) printf '{}' ;;\n" +
		"  *) printf '[[]]' ;;\n" +
		"esac\n"
	require.NoError(t, exectest.Write(filepath.Join(bin, "gh"), script))

	path := bin + ":" + testPath
	t.Setenv("PATH", path) // The runner of the owner finds gh on the PATH of the engine process, so the stand-in goes first there.
	t.Setenv("GH_TOKEN", ownerLoginToken)
	t.Setenv("GH_CONFIG_DIR", ownerLoginDir)

	return ghLog{path: record}, path
}

// calls returns the lines of the record, and none when gh never ran.
func (g ghLog) calls(t *testing.T) []string {
	t.Helper()

	return ghCalls(t, g.path)
}

// posts returns the calls that post a review.
func (g ghLog) posts(t *testing.T) []string {
	t.Helper()

	var posts []string

	for _, call := range g.calls(t) {
		if strings.Contains(call, "-X POST") && strings.Contains(call, "/reviews") {
			posts = append(posts, call)
		}
	}

	return posts
}

// reviewThroughGitHub posts a review on the pull request 5 of the project as the engine does: the pulls value of newLife over the adapter table of the engine, whose forge
// entry and writers the engine builds, with the writers table of the test in the place of the one that the start loads.
func reviewThroughGitHub(t *testing.T, byProject map[string]writerRole, env map[string]string, project model.Project) error {
	t.Helper()

	table := newAdapters(nil, nil, nil)
	table.writers.byProject = byProject
	table.writers.env = env

	project.Forge = forgegithub.Name
	life := newLife(config.Config{Projects: map[string]config.Project{project.Name: {Project: project}}}, table, worktrees{})

	_, err := life.Review(t.Context(), project.Name, "item", 5, flow.ReviewRequest{Head: reviewedHead, Event: model.ReviewEventComment, Key: "run:rv", Text: "the review"})

	return err
}

func TestReviewCredential_AProjectWithAWriterPostsTheReviewWithTheTokenOfTheWriterAndNeverTheLoginOfTheOwner(t *testing.T) { //nolint:paralleltest // t.Setenv changes the PATH and the login of the owner for the process
	record, path := standInGh(t)
	byProject := map[string]writerRole{"p": {token: writerToken, configDir: roleConfigDir}}
	env := map[string]string{"PATH": path, "HOME": "/owner"}
	project := model.Project{Name: "p", Repo: "o/r", Credentials: map[model.Role]model.Credential{model.RoleWriter: {}}}

	require.NoError(t, reviewThroughGitHub(t, byProject, env, project))

	posts := record.posts(t)
	require.Len(t, posts, 1, "one review is posted")
	assert.True(t, strings.HasPrefix(posts[0], writerToken+"|"+roleConfigDir+"|"), "the post runs with the token and the config folder of the writer: %q", posts[0])

	for _, call := range record.calls(t) {
		assert.True(t, strings.HasPrefix(call, writerToken+"|"+roleConfigDir+"|"), "every call of the review, the reads too, runs as the writer: %q", call)
		assert.NotContains(t, call, ownerLoginToken, "the token of the owner reaches no call of a project with a writer")
	}
}

func TestReviewCredential_AProjectWithNoWriterPostsTheReviewAsTheOwner(t *testing.T) { //nolint:paralleltest // t.Setenv changes the PATH and the login of the owner for the process
	record, _ := standInGh(t)
	env := map[string]string{"HOME": "/owner"}
	project := model.Project{Name: "p", Repo: "o/r"}

	require.NoError(t, reviewThroughGitHub(t, nil, env, project))

	posts := record.posts(t)
	require.Len(t, posts, 1, "one review is posted")
	assert.True(t, strings.HasPrefix(posts[0], ownerLoginToken+"|"+ownerLoginDir+"|"), "with no writer the post runs with the login of the owner: %q", posts[0])
	assert.NotContains(t, strings.Join(record.calls(t), "\n"), writerToken, "no writer token exists for the project")
}

func TestReviewCredential_AWriterThatWasNotLoadedPostsNothingAndRunsNoCall(t *testing.T) { //nolint:paralleltest // t.Setenv changes the PATH and the login of the owner for the process
	record, _ := standInGh(t)
	project := model.Project{Name: "p", Repo: "o/r", Credentials: map[model.Role]model.Credential{model.RoleWriter: {}}}

	err := reviewThroughGitHub(t, nil, nil, project)

	require.ErrorIs(t, err, reach.ErrNotLoaded)
	assert.Empty(t, record.calls(t), "gh never ran, so the review did not fall back to the login of the owner")
}
