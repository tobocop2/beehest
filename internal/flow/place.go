package flow

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

// gatePlaceName is the step that records the build host of a gate that names none, when the gate leaves the exclusive queue.
const gatePlaceName = "gate:place"

// placement is the host that gate:place chose and the gate slot count of that host.
type placement struct {
	Host  string `json:"host"`
	Count int    `json:"count"`
}

// placeCandidates are the declared build hosts that a gate may go to, or nil when the gate keeps its host.
// A gate is placed when its project has more than one host that takes gates on one shared host block, the run recorded none in host_up, the gate is no program gate
// and the build has a host keeper. A project that gives each cluster its own block keeps every gate on the cluster of its run.
func (e *Engine) placeCandidates(in ExclusiveInput, recorded string) []string {
	if e.deps.Hosts == nil || recorded != "" || (in.Kind == kindGate && len(in.Request.Run) > 0) {
		return nil
	}

	project := e.facts(in.Project)

	hosts := slices.DeleteFunc(slices.Clone(project.PlacedHosts()), func(host string) bool { return !project.TakesGates(host) })
	if len(hosts) <= 1 {
		return nil
	}

	return hosts
}

// withHost is in with host as the build host of its call.
func (in ExclusiveInput) withHost(host string) ExclusiveInput {
	in.Request.BuildHost = host
	in.HostKey = hostKeyPrefix + host

	return in
}

// place gives the gate of in its build host in a recorded step, so a replay reads the host that the first run chose. A gate with no candidates is returned as it is.
func (e *Engine) place(ctx dbos.Context, in ExclusiveInput) (ExclusiveInput, error) {
	if len(in.Hosts) == 0 {
		return in, nil
	}

	chosen, err := runStep(e, ctx, gatePlaceName, func(c context.Context) (placement, error) { return e.rankHosts(c, in, e.store().List) })
	if err != nil {
		return in, err
	}

	in.Hosts, in.SlotCount = nil, chosen.Count

	return in.withHost(chosen.Host), nil
}

// ratedHost is a ready candidate with its free gate slots. A negative count is a backlog.
type ratedHost struct {
	placement

	free int
	read host.Candidate
}

// compare puts the better host first: one that is under its limits and that no job has whole, then the one with more free gate slots, then the one with the lower load per core.
// A host whose load is not known comes after a host whose load is known.
func (r ratedHost) compare(other ratedHost) int {
	return cmp.Or(
		falseFirst(r.read.Reserved || r.read.Over, other.read.Reserved || other.read.Over),
		cmp.Compare(other.free, r.free),
		falseFirst(!r.read.LoadKnown, !other.read.LoadKnown),
		cmp.Compare(r.read.Load, other.read.Load),
	)
}

// falseFirst orders false before true.
func falseFirst(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	default:
		return 1
	}
}

// rankHosts reads the candidates and picks the best ready one (see compare). Equal hosts go to the one declared first.
// No ready candidate gives the first one that takes gates.
func (e *Engine) rankHosts(ctx context.Context, in ExclusiveInput, list lister) (placement, error) {
	in.Hosts = e.gateTakers(ctx, in)

	ready, left, err := e.readyHosts(ctx, in, list)
	if err != nil {
		return placement{}, err
	}

	if len(ready) == 0 {
		e.logger.InfoContext(ctx, "no build host is ready, so the gate goes to the first one", "project", in.Project, "left_out", left)

		return e.unrankedHost(in)
	}

	best := slices.MinFunc(ready, ratedHost.compare)
	e.logger.InfoContext(ctx, "the gate goes to the best build host that is ready", "project", in.Project, "host", best.Host, "free_slots", best.free,
		"reserved", best.read.Reserved, "over_limits", best.read.Over, "load_per_core", best.read.Load, "left_out", left, "other_ready", otherReady(ready, best.Host))

	return best.placement, nil
}

// otherReady is each ready host that did not get the gate, with the figures that ranked it, for the log of a placement.
func otherReady(ready []ratedHost, chosen string) []string {
	var others []string

	for _, r := range ready {
		if r.Host != chosen {
			others = append(others, r.figures())
		}
	}

	return others
}

// figures is the host with the figures that ranked it, as the log of a placement shows it.
func (r ratedHost) figures() string {
	load := "unknown"
	if r.read.LoadKnown {
		load = strconv.FormatFloat(r.read.Load, 'f', 2, 64)
	}

	text := fmt.Sprintf("%s: free_slots=%d load_per_core=%s", r.Host, r.free, load)
	if r.read.Reserved {
		text += " reserved"
	}

	if r.read.Over {
		text += " over_limits"
	}

	return text
}

// gateTakers is the candidates of in that the config lets take gates. An engine that starts on a changed config can find a waiting gate with a candidate whose `gate_slots` is 0.
func (e *Engine) gateTakers(ctx context.Context, in ExclusiveInput) []string {
	project := e.facts(in.Project)

	return slices.DeleteFunc(slices.Clone(in.Hosts), func(host string) bool {
		if project.TakesGates(host) {
			return false
		}

		e.logger.WarnContext(ctx, "the build host takes no gate and is skipped: its gate_slots is 0", "project", in.Project, "host", host)

		return true
	})
}

// unrankedHost is the host of a gate with no ready candidate: the first candidate. With no candidate it is the host that the gate was queued with, whose slot count is then refused.
func (e *Engine) unrankedHost(in ExclusiveInput) (placement, error) {
	host := strings.TrimPrefix(in.HostKey, hostKeyPrefix)
	if len(in.Hosts) > 0 {
		host = in.Hosts[0]
	}

	count, err := e.gateSlots(in.Project, host)

	return placement{Host: host, Count: count}, err
}

// readyHosts reads the candidates of in once and rates each ready one, in the order of the list. left names each other one with the reason.
func (e *Engine) readyHosts(ctx context.Context, in ExclusiveInput, list lister) (ready []ratedHost, left []string, err error) {
	for _, read := range e.deps.Hosts.Candidates(ctx, in.Project, in.Hosts) {
		e.warnUnread(ctx, in.Project, read)
		e.cleanLow(ctx, in.Project, read)

		if !read.Ready {
			left = append(left, skippedHost(read))

			continue
		}

		rated, err := e.rateHost(in.Project, read, list)
		if err != nil {
			return nil, nil, err
		}

		ready = append(ready, rated)
	}

	return ready, left, nil
}

// skippedHost is the name of a host that gets no gate, with the reason.
func skippedHost(read host.Candidate) string {
	reason := cmp.Or(read.Closed, "the host is not ready")
	if read.Err != nil {
		reason = read.Err.Error()
	}

	return read.Name + ": " + reason
}

// cleanLow starts the cleanup of a candidate under its disk floor, because no job reaches that host while another one is ready.
// A start that fails is a warning, and the next placement tries again.
func (e *Engine) cleanLow(ctx context.Context, project string, read host.Candidate) {
	if !read.Low {
		return
	}

	if err := e.deps.Hosts.StartCleanup(ctx, project, read.Name); err != nil {
		e.logger.WarnContext(ctx, "the cleanup of the build host did not start", "project", project, "host", read.Name, "error", err)
	}
}

// warnUnread logs a candidate whose read failed: the whole read, or only its load.
func (e *Engine) warnUnread(ctx context.Context, project string, read host.Candidate) {
	if read.Err == nil {
		return
	}

	message := "the build host is skipped for this gate"
	if read.Ready {
		message = "the load of the build host is not known for this gate"
	}

	e.logger.WarnContext(ctx, message, "project", project, "host", read.Name, "error", read.Err)
}

// rateHost counts the free gate slots of a ready host. The jobs of this engine and the held slots overlap, so the larger number is taken: another engine can hold slots, and a queued job of this one holds none yet.
func (e *Engine) rateHost(project string, read host.Candidate, list lister) (ratedHost, error) {
	count, err := e.gateSlots(project, read.Name)
	if err != nil {
		return ratedHost{}, err
	}

	jobs, err := e.gateJobs(list, count, read.Name)
	if err != nil {
		return ratedHost{}, err
	}

	return ratedHost{placement: placement{Host: read.Name, Count: count}, free: count - max(jobs, read.Gates), read: read}, nil
}

// gateJobs is the number of build jobs of the class gate that wait or run on host for this build, read from the slot queue of that count.
func (e *Engine) gateJobs(list lister, count int, host string) (int, error) {
	rows, err := list(dbos.WithFilterName(hostJobName), dbos.WithFilterQueueName(slotQueueName(model.GateClass, count)),
		dbos.WithFilterStatus(dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusPending), dbos.WithFilterAppVersion(e.version))
	if err != nil {
		return 0, fmt.Errorf("count the gates that wait or run on host %s: %w", host, err)
	}

	key := hostKeyPrefix + host

	return len(slices.DeleteFunc(rows, func(row dbos.WorkflowStatus) bool { return row.QueuePartitionKey != key })), nil
}
