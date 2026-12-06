package flow

import (
	"context"
	"strings"
	"testing"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/roundsync"
)

// tablePost records the approval that the merge passed to its poster.
type tablePost struct{ found []merge.Approval }

func (p *tablePost) Post(_ context.Context, found merge.Approval) (string, error) {
	p.found = append(p.found, found)

	return "", nil
}

func TestApprovalTable_AnAnswerOfAWaitReachesTheMergeOfOwnWorkThroughTheReadOfTheRecord(t *testing.T) {
	t.Parallel()

	head := strings.Repeat("a", 40)
	ask := "approve " + head
	proof := func(login string) map[string]forgeProof { return map[string]forgeProof{"ann": {Login: login}} }
	said := func(text string) map[string]string { return map[string]string{"ann": text} }

	cells := map[string]waitRead{
		"answer_ok":           {Answers: said(ask), Verified: proof("ann")},
		"answer_no_to":        {Answer: ask},
		"answer_unverified":   {Answers: said(ask)},
		"answer_wrong_head":   {Answers: said("approve " + strings.Repeat("e", 40)), Verified: proof("ann")},
		"answer_timeout":      {Answers: said(ask), Verified: proof("ann"), TimedOut: true},
		"answer_by_own_login": {Answers: said(ask), Verified: proof("ME")},
		"answer_by_runner":    {Answers: said(ask), Verified: proof("bee-1")},
		"answer_by_author":    {Answers: said(ask), Verified: proof("dev")},
	}

	for route, read := range cells {
		own := []any{map[string]any{"oid": strings.Repeat("b", 40), "messageHeadline": "fix", "authors": []any{map[string]any{"email": shipMail, "login": shipOwner}}}}
		world := &shipWorld{pull: shipPull(t, head, map[string]any{"commits": own})}
		post := &tablePost{}

		result := merge.Run(t.Context(), world, merge.Request{
			PR: testPull, Gated: head, Repo: "o/r", Base: shipBase, Runners: []string{"bee-1"}, Post: post,
			OwnLogins: []string{shipOwner}, OwnEmails: []string{shipMail}, Answered: read.approvers(head),
		})

		outcome := "refuse-OwnWork"
		if result.Stop == merge.Done {
			outcome = "merge+no_review_status"

			if len(post.found) == 1 && post.found[0].Head != "" {
				outcome = "merge+review_status_after_guards"
			}
		}

		t.Logf("ROW merge own %s absent head=%s", route, outcome)
	}
}

func TestApprovalTable_TheApprovedKeywordOfTheLandingIsRefusedAtTheRun(t *testing.T) {
	t.Parallel()

	spy := &spyRounds{land: roundsync.Result{State: roundsync.Landed}}

	err := runGatedLand(t, spy, passOn("h1"), `round_land(pr = 7, head = "h1", base_tip = "t1", gate = g, approved = True)`)

	outcome := "landed"
	if err != nil && strings.Contains(err.Error(), "round_land takes no argument approved") && spy.callsCount == 0 {
		outcome = "refused-keyword-at-run"
	}

	t.Logf("ROW landrun foreign none approved_true head=%s", outcome)
}
