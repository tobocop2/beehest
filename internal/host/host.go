// Package host holds the contract of a build host, its errors and the guards every provider gets. Each provider is a child package.
package host

import (
	"context"
	"errors"

	"github.com/tobocop2/beehest/internal/model"
)

// Host is a machine that runs the gate jobs of a project. SkyPilot is the first provider.
//
// Up is the first call. Status, Submit, Wait and Cancel need a host that Up made.
// Down is the last call. Wait may run while Cancel runs. A Wait and a Cancel of one job may both bank at once;
// one of the two pushes can then fail on a ref lock, and that call returns the bank error with the state. A caller retries it: the bank is idempotent.
//
// Invariant: a job holds its slot until its work is banked, for at most max_run. The provider deletes an idle host with no beehest code alive,
// so a provider's Submit keeps the host busy for the provider, and a provider's Wait banks the work of the host (BankFolder for a job with a folder, BankAfterJob for any other) before it returns a final state.
// Cancel stops the job and returns once the job is final, its work banked and its slot ended, as Wait does; a canceled job keeps the host busy only that long.
// When the stop itself fails, the job may still run, so its slot holds (at most max_run) and Cancel returns the error.
// Wait returns the state of the job together with an error when the bank fails. A caller stops a host with Teardown, never with Down.
// Wait and Teardown scan the same root for repositories: WorkRoot. A provider with no setting for it uses the login folder of the host by its absolute path.
// A provider's Up turns on the provider-side idle delete only when its Submit and Wait hold that invariant.
// A provider that does not own its machine (ssh and slurm: the owner provides it) has no idle delete, so the invariant holds without a slot.
// Its Down sends nothing and its Teardown banks the work and leaves the machine up.
//
// A provider that creates machines may add Remaining: what the provider still holds of this host, its instances and its disks. The provider is the record:
// after a Down and after an Up, Teardown and AuditFailedUp read it once, whatever the call returned. A provider with no Remaining is read through Status, as one instance.
//
// Drain and Resume are not part of Host, because no run calls them. Every provider has both, and Wait may run while Drain runs.
// The conformance suite (hosttest) asserts them on each adapter. The disk-floor wrapper does not keep them.
type Host interface {
	Up(ctx context.Context) error
	Status(ctx context.Context) (model.HostStatus, error)
	Down(ctx context.Context) error
	Submit(ctx context.Context, spec model.JobSpec) (model.JobID, error)
	Wait(ctx context.Context, id model.JobID) (model.JobState, error)
	Cancel(ctx context.Context, id model.JobID) error
	// WorkRoot is the one absolute path under which the host keeps its repositories. It is the same in every call.
	WorkRoot(ctx context.Context) (string, error)
	// LostProof stops a job whose wait ended as lost, then reads whether the job can no longer run.
	// It never waits for the job and never banks. It is safe to call again.
	// No proof is not a failed call: a link that is down gives an empty Kind and a nil error, and Note holds the reason.
	// An error is a fault that the read cannot recover from, such as an id that Submit did not return.
	// It runs after Wait returned an error that wraps ErrLost, at any time and from any handle of the host.
	LostProof(ctx context.Context, id model.JobID) (model.LostProof, error)
	// Log is the end of the log of a job: the last part of what the job wrote. A read that a limit can have cut starts at a whole word,
	// after a line that says so (see model.LogEnd).
	Log(ctx context.Context, id model.JobID) (string, error)
}

// The refusals of the guards.
var (
	ErrUnbanked   = errors.New("work on the host is not on a remote")
	ErrNoRepos    = errors.New("no repository found on the host")
	ErrTempLow    = errors.New("the temporary folder of the jobs has too little space")
	ErrDiskLow    = errors.New("the disk is under its free-space floor. Free disk space, or lower `host.disk_floor_gb`")
	ErrDiskRead   = errors.New("cannot read the free space of the disk. Check that the machine is up and answers `df`")
	ErrNotDeleted = errors.New("the delete call returned, but the host is not confirmed gone. Check the host in the console of the provider and delete it there; a host left up keeps billing")
	ErrLeftBehind = errors.New("the start failed, and the provider still holds part of the host. Check the provider console and delete it there; it keeps billing")
	ErrNotCreated = errors.New("the start call returned, but the provider holds no host. Check the provider console and run again")
	ErrInUse      = errors.New("a process uses the directory")
	ErrInUseRead  = errors.New("cannot tell whether a process uses the directory. Run the scan as the user that owns the processes")
	ErrLost       = errors.New("the link to the host stayed down, so the wait cannot tell where the job stands")
	// ErrCanceled is the cause that a caller gives the context of a gate program to cancel it. It is the only end of a context that stops its host job.
	ErrCanceled = errors.New("the job was canceled")
	ErrJobState = errors.New("the scheduler gave no final state for the job. Read the state of the job in the scheduler of the host")
)
