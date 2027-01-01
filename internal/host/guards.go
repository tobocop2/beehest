package host

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

const (
	// procLinks are the links in each /proc/<pid> folder that name a directory a process holds.
	procLinks     = "cwd exe fd/* task/*/cwd task/*/exe"
	bytesPerGB    = 1 << 30
	procRoot      = "/proc"
	procScanDepth = 4
	globMeta      = `\*?[`
)

// BankAll scans root on the host for repositories and banks the work in each one to private. See Bank.
// git and find are the command lines of git and find on the host. A scan that fails or finds nothing is a refusal.
func BankAll(ctx context.Context, git, find proc.Runner, root, private string, opts ...ScanOption) error {
	return bankAll(ctx, git, find, root, private, newScan(opts))
}

func bankAll(ctx context.Context, git, find proc.Runner, root, private string, scan scanSettings) error {
	repos, err := FindRepos(ctx, find, root)
	if err != nil {
		return err
	}

	return bank(ctx, git, repos, private, scan)
}

// BankFolder banks the work in the repositories under one folder, the folder of a job, as BankAll does for the work root. probe is the command line of test on the host.
// A folder that does not exist holds no work, and the answer is ErrNoRepos, as for a root with no repository. A probe that fails any other way is a refusal.
// A refusal stands only when a new look refuses too: the next job deletes the folder of a job that was killed, also during the look.
func BankFolder(ctx context.Context, git, find, probe proc.Runner, folder, private string, opts ...ScanOption) error {
	return lookAgain(ctx, private, opts, func(scan scanSettings) error {
		switch result := probe.Run(ctx, []string{"-d", folder}); result.ExitCode {
		case 0:
			return bankAll(ctx, git, find, folder, private, scan)
		case 1:
			return fmt.Errorf("%w: %s", ErrNoRepos, folder)
		default:
			return fmt.Errorf("check the folder %s: exit %d: %s", folder, result.ExitCode, strings.TrimSpace(result.Stderr))
		}
	})
}

// Teardown scans the host, banks its work and stops it. It is the only way to stop a host with the guards:
// a host with unbanked work, or one whose work cannot be read, stays up. A host with no repository stays up too: Teardown refuses zero repositories.
// It scans the root that Host.WorkRoot names, the root that Wait scans.
// After Down, whatever Down returned, it reads once what the provider still holds of the host (see Remaining). The provider is the record, not the answer of Down:
// a listing with nothing in it is a nil error, even after a Down that failed; a remnant, or a listing that cannot be read, is ErrNotDeleted, with the error of Down kept in the chain.
// A canceled run reads nothing and returns ErrNotDeleted.
func Teardown(ctx context.Context, h Host, git, find proc.Runner, private string, opts ...ScanOption) error {
	root, err := h.WorkRoot(ctx)
	if err != nil {
		return fmt.Errorf("host stays up: %w", err)
	}

	if err = BankAll(ctx, git, find, root, private, opts...); err != nil {
		return fmt.Errorf("host stays up: %w", err)
	}

	return auditDeleted(ctx, h, h.Down(ctx))
}

// auditDeleted reads the listing once after a Down that returned downErr (nil or not) and judges the delete by the listing.
func auditDeleted(ctx context.Context, h Host, downErr error) error {
	if ctx.Err() != nil {
		return withCause(fmt.Errorf("the run ended before the host was read after the delete: %w: %w", ctx.Err(), ErrNotDeleted), downErr)
	}

	remnants, err := Remaining(ctx, h)

	switch {
	case err != nil:
		return withCause(fmt.Errorf("read the host after the delete: %w: %w", err, ErrNotDeleted), downErr)
	case len(remnants) > 0:
		return withCause(fmt.Errorf("the provider still holds %s after the delete: %w", describeRemnants(remnants), ErrNotDeleted), downErr)
	}

	return nil
}

// AuditFailedUp reads once what the provider holds of the host after an Up that returned upErr (nil or not), and judges the start by the listing.
// A failed Up with nothing listed returns upErr. A failed Up with a remnant, or a listing that cannot be read, wraps ErrLeftBehind and upErr.
// An Up that returned nil with nothing listed wraps ErrNotCreated. A host whose machine the owner provides is not created by Up: it returns upErr.
// A canceled run reads nothing and returns upErr. A listing that cannot be read after an Up that returned nil is not an error: the start did return.
func AuditFailedUp(ctx context.Context, h Host, upErr error) error {
	if given, ok := h.(interface{ MachineGiven() bool }); (ok && given.MachineGiven()) || ctx.Err() != nil {
		return upErr
	}

	remnants, err := Remaining(ctx, h)

	switch {
	case upErr == nil && err == nil && len(remnants) == 0:
		return fmt.Errorf("the provider holds no host after the start: %w", ErrNotCreated)
	case upErr == nil:
		return nil
	case err != nil:
		return withCause(fmt.Errorf("read the host after the failed start: %w: %w", err, ErrLeftBehind), upErr)
	case len(remnants) > 0:
		return withCause(fmt.Errorf("the provider still holds %s after the failed start: %w", describeRemnants(remnants), ErrLeftBehind), upErr)
	}

	return upErr
}

// withCause returns err, followed by the error of the call that led to it. A nil cause gives err.
func withCause(err, cause error) error {
	if cause == nil {
		return err
	}

	return fmt.Errorf("%w: %w", err, cause)
}

// describeRemnants names each remnant by its kind, name and state.
func describeRemnants(remnants []model.Remnant) string {
	names := make([]string, 0, len(remnants))
	for _, r := range remnants {
		names = append(names, r.String())
	}

	return strings.Join(names, ", ")
}

// lister is the Remaining that a provider adds to the contract: what the provider still holds of this host.
type lister interface {
	Remaining(ctx context.Context) ([]model.Remnant, error)
}

// Remaining reads what the provider still holds of h, once. A provider with a Remaining gives its listing. A provider without one is read through
// Status, as one instance of state that Status reports, and nothing when the host is absent.
func Remaining(ctx context.Context, h Host) ([]model.Remnant, error) {
	if l, ok := h.(lister); ok {
		return l.Remaining(ctx)
	}

	status, err := h.Status(ctx)
	if err != nil {
		return nil, err
	}

	if status.State == model.HostAbsent {
		return nil, nil
	}

	return []model.Remnant{{Kind: model.RemnantInstance, Name: "host", State: string(status.State)}}, nil
}

// DiskFloor refuses a new job when the host has less free space than floorGB, or when it cannot report its free space.
func DiskFloor(ctx context.Context, h Host, floorGB int) error {
	status, err := h.Status(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", err, ErrDiskRead)
	}

	return belowFloor(status.Disk, floorGB)
}

// belowFloor is nil when the reading is readable and holds at least floorGB of free space.
func belowFloor(disk model.DiskReading, floorGB int) error {
	if !disk.Readable {
		return ErrDiskRead
	}

	if free := disk.FreeBytes; free < uint64(floorGB)*bytesPerGB { //nolint:gosec // config keeps the floor between 1 and MaxDiskFloorGB, so the product cannot wrap
		return fmt.Errorf("%d GB free, floor %d GB: %w", free/bytesPerGB, floorGB, ErrDiskLow)
	}

	if disk.NoInodes {
		return fmt.Errorf("work folder: %w", errNoInodes)
	}

	return tempBelowFloor(disk, floorGB)
}

// tempBelowFloor is nil when the reading has no temporary folder, or when its file system holds at least floorGB of free space and a free inode.
func tempBelowFloor(disk model.DiskReading, floorGB int) error {
	if disk.TempFolder != "" && disk.TempNoInodes {
		return fmt.Errorf("the file system %s of the temporary folder: %w", disk.TempFolder, errNoInodes)
	}

	if disk.TempFolder == "" || disk.TempFreeBytes >= uint64(floorGB)*bytesPerGB { //nolint:gosec // config keeps the floor between 1 and MaxDiskFloorGB, so the product cannot wrap
		return nil
	}

	return fmt.Errorf("%d GB free on the file system %s of the temporary folder, floor %d GB: %w", disk.TempFreeBytes/bytesPerGB, disk.TempFolder, floorGB, ErrDiskLow)
}

// floored is a Host that checks the disk floor before it starts a job.
type floored struct {
	Host

	floorGB int
	wait    time.Duration
	poll    time.Duration
	fleet   *Fleet
}

// guarded gives the wrapped host and its floor, for a read that ReadCandidates makes.
func (f floored) guarded() (Host, int) { return f.Host, f.floorGB } //nolint:ireturn // the wrapper holds a Host of any provider

// WithDiskFloor returns h with a Submit that first runs DiskFloor. A job does not start on a host under its floor, or on a host that cannot report its free space.
// Every other method of Host is the method of h, with the Wait of diskwatch.go. Of the methods outside Host, the wrapper keeps only Teardown, Remaining, MachineGiven, HasSizeTable, UpQueued and StartCleanup, so a wrapped host has no Drain or Resume.
// A provider with a cleanup command runs it when the host is under its floor; see checkSpace.
// ReadCandidates reads the load of the host inside the wrapper.
// It does not watch the disk while a job runs.
func WithDiskFloor(h Host, floorGB int) Host { //nolint:ireturn // the wrapper is a Host of any provider
	return keepTeardown(floored{Host: h, floorGB: floorGB, fleet: NewFleet()}, h)
}

// WithDiskWait is WithDiskFloor with a wait: a job under the floor reads the disk again every poll, for at most wait, and starts when the space is back.
// A job still under the floor when the wait ends is refused with ErrDiskLow. A reading that cannot be read is refused at once, because waiting does not fix it.
// A wait of zero or less does not wait before the start.
// While a job runs, the guard reads the disk every poll and stops the job of the fleet with the lowest place in the queue (the youngest on a tie) when the host is under the floor; see Wait.
// Guards of one host share one fleet. A poll of zero or less does not watch the disk.
func WithDiskWait(h Host, floorGB int, wait, poll time.Duration, fleet *Fleet) Host { //nolint:ireturn // the wrapper is a Host of any provider
	return keepTeardown(floored{Host: h, floorGB: floorGB, wait: wait, poll: poll, fleet: fleet}, h)
}

// teardowner is the Teardown that a provider adds to the contract: it banks the work of the host and releases it.
type teardowner interface {
	Teardown(ctx context.Context) error
}

// flooredKeeper is a floored Host whose provider has a Teardown. The embedded interface hides a method that is not in Host,
// so the wrapper repeats it; a wrapped host with no Teardown stays without one.
type flooredKeeper struct {
	floored

	inner teardowner
}

func (k flooredKeeper) Teardown(ctx context.Context) error { return k.inner.Teardown(ctx) }

// Remaining forwards the listing of the wrapped provider. A provider with no listing is read through its Status, as Remaining does.
func (f floored) Remaining(ctx context.Context) ([]model.Remnant, error) {
	return Remaining(ctx, f.Host)
}

// MachineGiven says that the wrapped provider has a machine that the owner provides, so beehest cannot start it. A provider that does not say gives false.
func (f floored) MachineGiven() bool {
	// The method is outside the Host contract, so the assertion finds out whether the provider has it.
	given, ok := f.Host.(interface{ MachineGiven() bool })

	return ok && given.MachineGiven()
}

// sizeTabler is the answer that a provider adds to the contract: whether the project gives it a size table.
type sizeTabler interface {
	HasSizeTable() bool
}

// queuedStarter is the start that a provider adds to the contract: a start at the size for a queue length.
type queuedStarter interface {
	UpQueued(ctx context.Context, queued int) error
}

// HasSizeTable says that the wrapped provider has a size table for the start. A provider that does not say gives false.
func (f floored) HasSizeTable() bool {
	// The method is outside the Host contract, so the assertion finds out whether the provider has it.
	sized, ok := f.Host.(sizeTabler)

	return ok && sized.HasSizeTable()
}

// UpQueued starts the wrapped provider at the size for queued waiting jobs. A provider with no size table starts as Up does.
func (f floored) UpQueued(ctx context.Context, queued int) error {
	sized, ok := f.Host.(queuedStarter)
	if !ok {
		return f.Up(ctx)
	}

	return sized.UpQueued(ctx, queued)
}

// keepTeardown returns the wrapper w, with the Teardown of h when h has one.
func keepTeardown(w floored, h Host) Host { //nolint:ireturn // the wrapper is a Host of any provider
	if t, ok := h.(teardowner); ok {
		return flooredKeeper{floored: w, inner: t}
	}

	return w
}

func (f floored) Submit(ctx context.Context, spec model.JobSpec) (model.JobID, error) {
	if err := f.waitForSpace(ctx); err != nil {
		return "", fmt.Errorf("job %s does not start: %w", spec.Name, err)
	}

	return f.Host.Submit(ctx, spec)
}

// waitForSpace runs checkSpace and, while the host is under the floor, runs it again after each poll until the wait ends.
func (f floored) waitForSpace(ctx context.Context) error {
	return waitUntil(ctx, f.wait, f.poll, f.checkSpace)
}

// waitUntil runs check and, while it answers ErrDiskLow, runs it again after each poll until the wait ends, and then returns that ErrDiskLow.
// Any other answer ends the wait at once, because waiting does not fix it. A wait of zero or less runs check once.
func waitUntil(ctx context.Context, wait, poll time.Duration, check func(context.Context) error) error {
	deadline := time.Now().Add(wait)

	for {
		err := check(ctx)
		if err == nil || !errors.Is(err, ErrDiskLow) || wait <= 0 || !time.Now().Before(deadline) {
			return err
		}

		select {
		case <-ctx.Done():
			return ctx.Err() //nolint:wrapcheck // the cancel of the caller is the error
		case <-time.After(min(poll, time.Until(deadline))):
		}
	}
}

// EnsureUnused refuses when a process has dir as its working directory or holds a file open in it. sh is the command line of `sh` on the host.
// A user that the scan found is reported first. A scan that fails counts as in use, because a process of another user hides its directory from the scan.
//
// The scan covers the working directory, the executable and the open files of each process and of each of its threads.
// /proc shows resolved paths, so one call on the host resolves dir (`readlink -f`) and scans for both the cleaned and the resolved path.
// Nothing resolves on the machine of beehest.
func EnsureUnused(ctx context.Context, sh proc.Runner, dir string) error {
	result := sh.Run(ctx, unusedArgs(dir))
	if strings.TrimSpace(result.Stdout) != "" {
		return fmt.Errorf("%w %s: stop it before the directory is deleted", ErrInUse, dir)
	}

	if result.ExitCode != 0 {
		return fmt.Errorf("scan for users of %s: exit %d: %s: %w", dir, result.ExitCode, strings.TrimSpace(result.Stderr), ErrInUseRead)
	}

	return nil
}

// unusedArgs returns the shell arguments that resolve dir on the host and print a link in /proc that points at dir, at its resolved path, or below either.
// $1 is the cleaned path and $2 is the same path with the glob characters escaped. The script escapes the resolved path itself, and keeps it as an argument,
// because dash can change a letter such as "ü" of a variable that takes it from a command.
func unusedArgs(dir string) []string {
	var paths []string

	for _, suffix := range strings.Fields(procLinks) {
		paths = append(paths, "-path '"+procRoot+"/[0-9]*/"+suffix+"'")
	}

	script := `readlink -f -- "$1" >/dev/null || exit 2
set -- "$1" "$2" "$(readlink -f -- "$1" | sed 's/[][\\*?]/\\&/g')"
find ` + procRoot + ` -maxdepth ` + strconv.Itoa(procScanDepth) + ` \( ` + strings.Join(paths, " -o ") + ` \)` +
		` \( -lname "$2" -o -lname "$2/*" -o -lname "$3" -o -lname "$3/*" \) -print -quit`

	cleaned := filepath.Clean(dir)

	return []string{"-c", script, "beehest", cleaned, escapeGlob(cleaned)}
}

func escapeGlob(text string) string {
	var out strings.Builder

	for _, r := range text {
		if strings.ContainsRune(globMeta, r) {
			out.WriteByte('\\')
		}

		out.WriteRune(r)
	}

	return out.String()
}

// WaitJob waits for a job and returns its final state, which the host reads from its scheduler.
// A state that is not final, such as an unknown one, is a refusal: a log line never decides that a job ended.
func WaitJob(ctx context.Context, h Host, id model.JobID) (model.JobState, error) {
	state, err := h.Wait(ctx, id)
	if err != nil {
		return state, fmt.Errorf("wait for job %s: %w", id, err)
	}

	if !state.Terminal() {
		return model.JobUnknown, fmt.Errorf("job %s is %q: %w", id, state, ErrJobState)
	}

	return state, nil
}
