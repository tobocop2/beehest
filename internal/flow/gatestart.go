package flow

import (
	"context"
	"errors"
	"strings"

	"github.com/tobocop2/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/model"
)

// gateHostStepName is the recorded step in which a gate starts its host when the host is absent.
const gateHostStepName = "gate:host"

// gateHostPatch is the patch under which every gate on a host records the start step. A gate that passed this point on an older build keeps the older rule: only a host with a size table has the step.
const gateHostPatch = "gate-starts-an-absent-host"

// hostStart is the record of the step gate:host: whether this gate started the host.
type hostStart struct {
	Started bool `json:"started"`
}

// startGateHost starts the host of a gate when the host is absent. It covers every host, so a gate that reruns after a host loss, or after the host idled out, finds a host.
// A host with a size table is left absent by host_up, so the count of gates that wait is the count at the moment the gate needs the host.
// The start is a recorded step: a replay reads it and starts no second host. The gate reads the state of the host with no lock, and takes the placement lock only for a host that is absent.
// heldLock says that the caller holds the lock. It returns the cluster that this gate started, or an empty text when it started none.
func (e *Engine) startGateHost(ctx dbos.Context, in ExclusiveInput, heldLock bool) (string, error) {
	host, err := e.hostToStart(ctx, in)
	if err != nil || host == "" {
		return "", err
	}

	return e.recordedStart(ctx, in, host, heldLock)
}

// hostToStart gives the cluster that the gate may start, or an empty text for a gate with no host or on this machine. A gate that an older build recorded gives only a host with a size table.
func (e *Engine) hostToStart(ctx dbos.Context, in ExclusiveInput) (string, error) {
	host := strings.TrimPrefix(in.HostKey, hostKeyPrefix)
	if e.deps.Hosts == nil || host == "" || in.HostKey == localKey {
		return "", nil
	}

	everyHost, err := dbos.Patch(ctx, gateHostPatch)
	if err != nil || everyHost {
		return host, err
	}

	sized, err := e.deps.Hosts.Sized(in.Project, host)
	if !sized {
		host = ""
	}

	return host, err
}

// recordedStart runs the step gate:host and gives host when the step started it.
func (e *Engine) recordedStart(ctx dbos.Context, in ExclusiveInput, host string, heldLock bool) (string, error) {
	got, err := runStep(e, ctx, gateHostStepName, func(c context.Context) (hostStart, error) { return e.startAbsent(c, in, host, heldLock) })
	if err != nil || !got.Started {
		return "", err
	}

	return host, nil
}

// startAbsent reads the host with no lock. A host that is not absent is not this gate's to start: the gate takes no lock, waits for none and submits its job.
// A read that fails, such as a host that does not answer, ends the gate with the error of the read.
// An absent host is read again under the placement lock, and Up starts it only if it is still absent, so two gates start one host. A host that a second read finds in
// another state than absent or up gives a state error, and the gate submits its job.
func (e *Engine) startAbsent(ctx context.Context, in ExclusiveInput, host string, heldLock bool) (hostStart, error) {
	absent, err := e.deps.Hosts.Absent(ctx, in.Project, host)
	if err != nil || !absent {
		return hostStart{}, err
	}

	if !heldLock {
		e.placement.Lock()
		defer e.placement.Unlock()
	}

	started, _, err := e.deps.Hosts.Up(ctx, in.Project, host, e.gatesWaiting(in.Project, e.store().List))
	if errors.Is(err, model.ErrHostState) {
		return hostStart{}, nil
	}

	return hostStart{Started: started}, err
}

// noteGateHost keeps the cluster that a gate of this run started, so host_teardown stops it as it stops a host that host_up started.
func (s *script) noteGateHost(ran ExclusiveOutput) {
	if ran.HostStarted != "" {
		s.hostStarted, s.gateStarted = true, ran.HostStarted
	}
}
