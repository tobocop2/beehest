package flow

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/model"
)

// refreshAfterLanding is the start of the name of the step that writes the body of the integration pull request after a landing.
const refreshAfterLanding = "integration_pull:round-integration-land-"

func TestExampleLanded_ALandingThatFailsAfterItsMergesStillRefreshesTheIntegrationPullRequest(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name, want string
		arrange    func(*roundRig)
	}{
		{"a_member_not_proven_on_the_base", "not proven on the base", func(rig *roundRig) {
			rig.host.unproven = []landing.Outcome{{Item: "1", Reason: "its branch holds another commit now"}}
		}},
		{"an_issue_that_stays_open", "the issues are not as they must be", func(rig *roundRig) {
			rig.q.issueStates[1] = issueOpen
		}},
		{"a_red_acceptance_script", "the acceptance script scripts/accept.sh failed", func(rig *roundRig) {
			rig.setRound("acceptance", "scripts/accept.sh")
			previous := rig.h.commands.reply
			rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
				if slices.Equal(request.Run, []string{"sh", "scripts/accept.sh"}) {
					return CommandOutput{RC: 1, Stdout: "check 4 failed"}, nil
				}

				if previous == nil {
					return CommandOutput{}, nil
				}

				return previous(request)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			rig := newRoundRig(t, "1")
			c.arrange(rig)

			_, err := rig.run(t)

			require.ErrorContains(t, err, c.want)
			require.Equal(t, []string{"1"}, rig.merger.landed())
			assert.True(t, slices.ContainsFunc(stepNames(t, rig.last), func(name string) bool { return strings.HasPrefix(name, refreshAfterLanding) }),
				"the merged member is listed: the body is written before the round stops")
		})
	}
}

func TestExampleLanded_ALandingWritesTheIntegrationBodyOnce(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")

	_, err := rig.run(t)

	require.NoError(t, err)
	require.Equal(t, []string{"1"}, rig.merger.landed())

	writes := slices.DeleteFunc(stepNames(t, rig.last), func(name string) bool { return !strings.HasPrefix(name, refreshAfterLanding) })
	assert.Len(t, writes, 1, "the round keeps the result of the write that the landing made")
}

func TestExampleLanded_AFailedWriteOfTheBodyDoesNotHideTheFindingOfTheLanding(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.host.unproven = []landing.Outcome{{Item: "1", Reason: "its branch holds another commit now"}}
	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if request.Run[0] == integrationProgram && len(rig.merger.landed()) > 0 {
			return CommandOutput{}, errors.New("the forge is down")
		}

		return previous(request)
	}

	_, err := rig.run(t)

	require.Error(t, err)

	// The text is the one that `beehest status <run id>` prints for the run.
	client := rig.h.client(t, testVersion)
	infos, err := client.Status()
	require.NoError(t, err)

	var shown []string

	for _, info := range infos {
		steps, err := client.Steps(info.ID)
		require.NoError(t, err)

		if steps.Error != "" {
			shown = append(shown, steps.Error)
		}
	}

	all := strings.Join(shown, "\n")
	assert.Contains(t, all, "item 1: its branch holds another commit now", "status names the member that is not proven")
	assert.Contains(t, all, "The body of the integration pull request was not written: ")
	assert.Contains(t, all, "the forge is down")
	assert.Less(t, strings.Index(all, "not proven on the base"), strings.Index(all, "was not written"), "the finding of the check comes first")
}

// ciOfHead is one read of the CI of the integration pull request with one check, at head. An empty head is the tip of the integration branch.
func ciOfHead(head string, bucket model.CheckBucket) PullChecks {
	return PullChecks{Number: 9, Head: head, Rows: []model.Check{checkOf("build", bucket, string(bucket))}}
}

func TestExampleLanded_TheCIWaitAfterALandingReadsOnUntilThePullRequestShowsTheLandedCommit(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name          string
		before, after model.CheckBucket
		want          string
	}{
		{"a_green_result_of_the_commit_before_is_not_taken", model.CheckPass, model.CheckFail, "has a red CI"},
		{"a_red_result_of_the_commit_before_is_not_taken", model.CheckFail, model.CheckPass, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			rig := cioOnceRound(t)
			rig.h.forge.checksSeq = []PullChecks{ciOfHead("the-commit-before", c.before), ciOfHead("", c.after)}

			_, err := rig.run(t)

			if c.want == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorContains(t, err, c.want)
		})
	}
}

func TestExampleLanded_APullRequestThatNeverShowsTheLandedCommitEndsTheRunWithARefuse(t *testing.T) {
	t.Parallel()

	rig := cioOnceRound(t)
	rig.h.forge.checks = ciOfHead("the-commit-before", model.CheckPass)

	_, err := rig.run(t)

	require.ErrorContains(t, err, "REFUSE: pull request 9 still shows the head the-commit-before after 3 reads")
	require.ErrorContains(t, err, strings.TrimSpace(rig.repo.must(t, "rev-parse", "main")), "the refusal names the landed commit")
}
