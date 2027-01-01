package main

import (
	"context"
	"log/slog"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/roundcut"
	"github.com/tobocop2/beehest/internal/roundintegration"
	"github.com/tobocop2/beehest/internal/roundsync"
	"github.com/tobocop2/beehest/internal/takeover"
)

// roundWrites runs the forge writes of a round as the writer role of the project: the forge of a project is built with the runner of its role, so each call
// carries the token of the writer and never the login of the owner. A forge that lacks a call that a write needs is an error.
type roundWrites struct {
	pulls pulls
	// log gives the logger of the engine, for a read of the base that failed and does not stop the round.
	log func() *slog.Logger
}

// BaseRules refuses the base of a round that lacks a rule that a merge needs, or that does not accept a merge commit.
// A project with no credentials posts no status, so it needs no rule. Its merges are merge commits too, so the second check is for every project with a forge.
func (r roundWrites) BaseRules(ctx context.Context, project, base, again string) error {
	found, err := r.pulls.projectOf(project)
	if err != nil {
		return err
	}

	if found.HasWriter() {
		if err = r.requiredRules(ctx, found.Project, base, again); err != nil {
			return err
		}
	}

	if found.Forge == "" {
		return nil
	}

	return r.mergeCommits(ctx, found.Project, base, again)
}

// requiredRules refuses a base that lacks a rule that a project with credentials needs.
func (r roundWrites) requiredRules(ctx context.Context, project model.Project, base, again string) error {
	built, err := r.pulls.forge(project)
	if err != nil {
		return err
	}

	return merge.RefuseBase(ctx, opened{built}, base, string(project.Forge), again)
}

// mergeCommits refuses a base that does not accept a merge commit. A read that fails goes to the log and refuses nothing: the forge still enforces its own rules at the merge.
// A forge that has no such read is not checked.
func (r roundWrites) mergeCommits(ctx context.Context, project model.Project, base, again string) error {
	bans, err := r.mergeBans(ctx, project, base)
	if err != nil {
		r.log().WarnContext(ctx, "not every rule on merge commits of the base is known. The round goes on. If the base accepts no merge commit, each merge fails later", "project", project.Name, "base", base, "error", err)
	}

	return merge.RefuseMergeBans(base, bans, again)
}

// mergeBans reads the rules that keep a merge commit off the base, when the forge can.
func (r roundWrites) mergeBans(ctx context.Context, project model.Project, base string) ([]model.MergeBan, error) {
	built, err := r.pulls.forge(project)
	if err != nil {
		return nil, err
	}

	reads, ok := built.(merge.BanReads)
	if !ok {
		return nil, nil
	}

	return reads.MergeBans(ctx, base)
}

// Sync merges the trunk into the sync branch of the round and opens the sync pull request.
func (r roundWrites) Sync(ctx context.Context, project string, req roundsync.Request) (roundsync.Result, error) {
	built, err := optionalSide[roundsync.Forge](ctx, r.pulls, project, forge.AbilitySyncer, forge.AbilityOpener)
	if err != nil {
		return roundsync.Result{}, err
	}

	req.Label = r.label(project, req.Label)

	return roundsync.Check(ctx, built, req)
}

// label is the label of a pull request that a write opens: the one the call names, else the pr_label of the project.
func (r roundWrites) label(project, named string) string {
	if named != "" {
		return named
	}

	return r.pulls.projects[project].PRLabel
}

// Land merges the sync pull request pinned to the gated head. The status poster of the merge posts the statuses of the request as the writer role, right before the merge.
func (r roundWrites) Land(ctx context.Context, project string, req roundsync.LandRequest) (roundsync.Result, error) {
	opened, err := r.pulls.forgeOf(project)
	if err != nil {
		return roundsync.Result{}, err
	}

	built, err := sideOf[roundsync.Forge](ctx, opened.Forge, forge.AbilitySyncer, forge.AbilityOpener)
	if err != nil {
		return roundsync.Result{}, err
	}

	if len(req.Statuses) > 0 {
		req.Post = r.landing(ctx, project, opened.Forge, req)
	}

	return roundsync.Land(ctx, built, req)
}

// landing is the poster of a landing. It looks for an approval of the head after the guards of the landing.
// The runners of the config and the login of the writer role may not approve. A forge that cannot tell the login (an app token) leaves the landing with
// the gate status alone: without the login the approvers cannot be told from the writer, so no approval is looked for, and the landing goes on.
func (r roundWrites) landing(ctx context.Context, project string, built forge.Forge, req roundsync.LandRequest) landPost {
	writer, err := writerLogin(ctx, built)
	post := statusPost{project: r.pulls.projects[project].Project, forge: built, statuses: req.Statuses}

	return landPost{post: post, reads: built, pr: req.PR, head: req.Head, answers: req.Answered, own: append([]string{writer}, r.pulls.runners...), blind: err != nil}
}

// Cut makes the next round branch and moves the open pull requests to it.
func (r roundWrites) Cut(ctx context.Context, project string, req roundcut.Request) (roundcut.Result, error) {
	built, err := r.pulls.forgeOf(project)
	if err != nil {
		return roundcut.Result{}, err
	}

	return roundcut.Run(ctx, built, req), nil
}

// Integrate finds or opens the integration pull request and writes its body.
func (r roundWrites) Integrate(ctx context.Context, project string, req roundintegration.Request) (roundintegration.Result, error) {
	built, err := optionalSide[roundintegration.Forge](ctx, r.pulls, project, forge.AbilityOpener, forge.AbilitySyncer)
	if err != nil {
		return roundintegration.Result{}, err
	}

	req.Label = r.label(project, req.Label)
	req.Repo = r.pulls.projects[project].Repo

	return roundintegration.Run(ctx, built, req)
}

// Take runs one step of the takeover. The run holds the claim of the item, so the claim read always passes. gh runs as the writer on the repository of the project.
func (r roundWrites) Take(ctx context.Context, project string, req flow.TakeRequest) (takeover.Result, error) {
	built, err := r.pulls.forgeOf(project)
	if err != nil {
		return takeover.Result{}, err
	}

	settings, err := r.takeSettings(project, req)
	if err != nil {
		return takeover.Result{}, err
	}

	return takeover.Run(ctx, built, req.Request, settings)
}

// takeSettings is the settings of a take. Its gh runs as the writer of the project on its repository: with the token of the writer, or with the login of the owner when the project declares no credentials.
func (r roundWrites) takeSettings(project string, req flow.TakeRequest) (takeover.Context, error) {
	config := r.pulls.projects[project]

	runner, err := r.pulls.writers.runner(config.Project)
	if err != nil {
		return takeover.Context{}, err
	}
	return takeover.Context{
		Me: req.Me, Idle: req.Idle, Grace: req.Grace, Now: req.Now,
		Free: claimHeld,
		Gh:   inRepo{run: runner, repo: config.Repo},
	}, nil
}

// claimHeld is the claim check of a takeover that runs in the engine. The engine writes only while its run holds the claim of the item (runWrites checks it before this call),
// so no other owner holds the claim and the check passes.
func claimHeld(context.Context) error { return nil }

// optionalSide returns the forge of the project as the interface T, which a forge may lack. The error names each ability that the forge lacks and matches forge.ErrNoCapability.
func optionalSide[T any](ctx context.Context, p pulls, project string, needs ...forge.Ability) (T, error) { //nolint:ireturn // the optional sides of the forge are interfaces
	var none T

	built, err := p.forgeOf(project)
	if err != nil {
		return none, err
	}

	return sideOf[T](ctx, built.Forge, needs...)
}

// inRepo runs gh on one repository: it adds -R repo to each call, so a call needs no git folder.
type inRepo struct {
	run  proc.Runner
	repo string
}

// Run runs gh with the arguments and the repository.
func (r inRepo) Run(ctx context.Context, args []string) model.CommandResult {
	return r.run.Run(ctx, append(append([]string{}, args...), "-R", r.repo))
}
