package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// The job conditions of ci.yaml. An event with no pull request, such as a push or a start by hand, has no draft flag, so both are true for it.
const (
	notADraft          = "${{ !github.event.pull_request.draft }}"
	alwaysButNotADraft = "${{ always() && !github.event.pull_request.draft }}"
)

func TestCI_NoJobRunsForADraftPullRequestAndReadyForReviewStartsARun(t *testing.T) {
	t.Parallel()

	var workflow struct {
		On struct {
			PullRequest struct {
				Types []string `yaml:"types"`
			} `yaml:"pull_request"`
		} `yaml:"on"`
		Jobs map[string]struct {
			If string `yaml:"if"`
		} `yaml:"jobs"`
	}

	require.NoError(t, yaml.Unmarshal([]byte(mustReadFlow(t, flowRepoPath(t, ".github", "workflows", "ci.yaml"))), &workflow))
	assert.ElementsMatch(t, []string{"opened", "synchronize", "reopened", "ready_for_review"}, workflow.On.PullRequest.Types)
	require.Contains(t, workflow.Jobs, "test")

	for name, job := range workflow.Jobs {
		want := notADraft
		// The test job reports the test jobs that failed, so it runs after a failure too.
		if name == "test" {
			want = alwaysButNotADraft
		}

		assert.Equal(t, want, job.If, "job %s", name)
	}
}
