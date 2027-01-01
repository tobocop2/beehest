package flow

import (
	"cmp"
	"context"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/ledger"
	"github.com/tobocop2/beehest/internal/model"
)

// HostRun is what a run did with the build host: whether it launched the host, and the cluster that it used. The engine hands it to the next pass of the round.
type HostRun struct {
	Started bool   `json:"started"`
	Cluster string `json:"cluster,omitempty"`
}

// reasonChainGoesOn is the reason of a stop that does nothing because the round starts its next pass, which uses the host.
const reasonChainGoesOn = "the round goes on with its next pass, so the host stays up"

// chainEndedLabel is the label of the host_teardown step that the engine records after a finish that failed (see stopRefusedHost).
const chainEndedLabel = "chain-ended"

// hostRun returns what this run did with the host, or nil when it asked for no host and started none.
func (s *script) hostRun() *HostRun {
	if !s.hostAsked && !s.hostStarted {
		return nil
	}

	return &HostRun{Started: s.hostStarted, Cluster: cmp.Or(s.gateStarted, s.hostChosen)}
}

// chainGoesOn reports whether the engine starts a next pass after this run: the run asked for one and ended with no error in main or in finish.
func (s *script) chainGoesOn() bool {
	return s.nextRun != "" && s.mainErr == nil && !s.finishFailed
}

// noteRefusedStop keeps that host_teardown refused to stop the host because the chain goes on, and the cluster that the call named. It reads the recorded answer, so a replay keeps it too.
func (s *script) noteRefusedStop(outputs starlark.StringDict, cluster string) {
	if outputs[reasonKey] == starlark.String(reasonChainGoesOn) {
		s.stopRefused, s.refusedCluster = true, cluster
	}
}

// stopRefusedHost stops the host of the chain when the finish of the run failed after host_teardown refused to stop it: the failure ends the chain, so no next pass uses the host.
// A run that was canceled stops nothing and leaves the host to the idle watchdog. The stop is a recorded step, so a replay stops the host once.
func (s *script) stopRefusedHost() error {
	if !s.stopRefused || s.ctx.Err() != nil {
		return nil
	}

	s.finishFailed = true

	_, err := s.durable(kindHostTeardown, chainEndedLabel, func(ctx context.Context, _ string) (stepResult, error) { return s.stopOrRefuse(ctx, s.refusedCluster) })

	return err
}

// chainHost reads the host that the pass row of this run carries. ok is false for a run that is no pass, and for a pass whose row carries no host.
func (s *script) chainHost(ctx context.Context) (host ledger.Host, ok bool, err error) {
	round, number, _ := passOfRun(workflowID(s.ctx))

	return s.e.passHost(ctx, s.in.Item, round, number)
}

// passHost reads the host that pass number of the round of the round item carries. Number 0 is a run that is no pass, and carries none.
func (e *Engine) passHost(ctx context.Context, item string, round, number int) (host ledger.Host, ok bool, err error) {
	if number == 0 {
		return ledger.Host{}, false, nil
	}

	base, _ := model.RoundKey(item)

	pass, err := e.ledger.PassOf(ctx, base, round, number)
	if err != nil || pass.Carried.Host == nil {
		return ledger.Host{}, false, err
	}

	return *pass.Carried.Host, true, nil
}

// handOverHost writes the host of the chain into the row of the pass that next names: what the pass of this run inherited, with what this run did to it.
// A chain that never asked for a host writes nothing. The step runs once, before the engine starts the next pass.
func (e *Engine) handOverHost(ctx context.Context, in ItemInput, round, number int, next string, ran *HostRun) error {
	if next == "" {
		return nil
	}

	inherited, ok, err := e.passHost(ctx, in.Item, round, number)
	if err != nil || (ran == nil && !ok) {
		return err
	}

	return e.writeHost(ctx, in.Item, next, ran.applyTo(inherited))
}

// applyTo returns the host of the chain once this run did what r says: the chain owns a host that the run launched, and the cluster of the run wins. A nil r changes nothing.
func (r *HostRun) applyTo(host ledger.Host) ledger.Host {
	if r == nil {
		return host
	}

	return ledger.Host{Started: host.Started || r.Started, Cluster: cmp.Or(r.Cluster, host.Cluster)}
}

// writeHost sets the host of the row of the pass that next names and keeps the rest of the row.
func (e *Engine) writeHost(ctx context.Context, item, next string, host ledger.Host) error {
	base, _ := model.RoundKey(item)
	round, number, _ := passOfRun(next)

	row, err := e.ledger.PassOf(ctx, base, round, number)
	if err != nil {
		return err
	}

	row.Carried.Host = &host

	return e.ledger.SetPass(ctx, row)
}
