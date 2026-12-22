package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec/reach"
)

// These tests post a review through the entry that the engine calls (pulls.Review) and the real GitHub forge, with a stand-in for gh that records the credential of each call.

const (
	ownerLoginToken     = "owner-token-value"
	ownerLoginDir = "/owner/gh"
	roleConfigDir  = "/role/gh"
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

	text, err := os.ReadFile(g.path) //nolint:gosec // the file the stand-in for gh wrote in the folder of this test
	if os.IsNotExist(err) {
		return nil
	}

	require.NoError(t, err)

	return strings.Split(strings.TrimSpace(string(text)), "\n")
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

// reviewThroughGitHub posts a review on the pull request 5 of the project p, as the engine does: pulls.Review over the forge that newGithubForge builds from the writers.
func reviewThroughGitHub(t *testing.T, roles *writers, project model.Project) error {
	t.Helper()

	reviews := pulls{
		projects: map[string]config.Project{project.Name: {Project: project}},
		forge:    func(found model.Project) (forge.Forge, error) { return newGithubForge(roles, found) },
	}

	_, err := reviews.Review(t.Context(), project.Name, "item", 5, flow.ReviewRequest{Head: reviewedHead, Event: model.ReviewEventComment, Key: "run:rv", Text: "the review"})

	return err
}

func TestReviewCredential_AProjectWithAWriterPostsTheReviewWithTheTokenOfTheWriterAndNeverTheLoginOfTheOwner(t *testing.T) {
	record, path := standInGh(t)
	roles := &writers{byProject: map[string]writerRole{"p": {token: writerToken, configDir: roleConfigDir}}, env: map[string]string{"PATH": path, "HOME": "/owner"}}
	project := model.Project{Name: "p", Repo: "o/r", Credentials: map[model.Role]model.Credential{model.RoleWriter: {}}}

	require.NoError(t, reviewThroughGitHub(t, roles, project))

	posts := record.posts(t)
	require.Len(t, posts, 1, "one review is posted")
	assert.True(t, strings.HasPrefix(posts[0], writerToken+"|"+roleConfigDir+"|"), "the post runs with the token and the config folder of the writer: %q", posts[0])

	for _, call := range record.calls(t) {
		assert.True(t, strings.HasPrefix(call, writerToken+"|"+roleConfigDir+"|"), "every call of the review, the reads too, runs as the writer: %q", call)
		assert.NotContains(t, call, ownerLoginToken, "the token of the owner reaches no call of a project with a writer")
	}
}

func TestReviewCredential_AProjectWithNoWriterPostsTheReviewAsTheOwner(t *testing.T) {
	record, _ := standInGh(t)
	roles := &writers{env: map[string]string{"HOME": "/owner"}}
	project := model.Project{Name: "p", Repo: "o/r"}

	require.NoError(t, reviewThroughGitHub(t, roles, project))

	posts := record.posts(t)
	require.Len(t, posts, 1, "one review is posted")
	assert.True(t, strings.HasPrefix(posts[0], ownerLoginToken+"|"+ownerLoginDir+"|"), "with no writer the post runs with the login of the owner: %q", posts[0])
	assert.NotContains(t, strings.Join(record.calls(t), "\n"), writerToken, "no writer token exists for the project")
}

func TestReviewCredential_AWriterThatWasNotLoadedPostsNothingAndRunsNoCall(t *testing.T) {
	record, _ := standInGh(t)
	project := model.Project{Name: "p", Repo: "o/r", Credentials: map[model.Role]model.Credential{model.RoleWriter: {}}}

	err := reviewThroughGitHub(t, &writers{}, project)

	require.ErrorIs(t, err, reach.ErrNotLoaded)
	assert.Empty(t, record.calls(t), "gh never ran, so the review did not fall back to the login of the owner")
}
