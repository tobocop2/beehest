package ssh

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// ErrLimits is returned by Up for a host that sets an admission key and whose user manager lacks what the key needs.
var ErrLimits = errors.New("the host cannot apply the admission keys of the host block")

const (
	// cpuWeight is the cgroup v2 cpu.weight of every job unit on a host with an admission key. It is the kernel default, so the units share a core one to one.
	cpuWeight = "CPUWeight=100"
	// pressureFile is the kernel file of the memory pressure, which the key host.max_memory_pressure reads.
	pressureFile = "/proc/pressure/memory"
	// controllersFile is the file of the user manager that lists the controllers that its units can use. The argument is the user id.
	controllersFile = "/sys/fs/cgroup/user.slice/user-%[1]s.slice/user@%[1]s.service/cgroup.controllers"
	// delegateAdvice is the fix that a refusal for a missing controller gives.
	delegateAdvice = "Ask the owner of the machine to delegate them (`Delegate=cpu memory pids` in a `user@.service` drop-in)"
)

// limitedKeys returns the names of the admission keys that the host sets, in a fixed order. A key set to zero is off.
func limitedKeys(config model.HostConfig) []string {
	var keys []string

	if config.MaxMemoryPressure > 0 {
		keys = append(keys, "host.max_memory_pressure")
	}

	if config.TargetLoad > 0 {
		keys = append(keys, "host.target_load")
	}

	if len(config.SlotMemory) > 0 {
		keys = append(keys, "host.slot_memory")
	}

	return keys
}

// limitProps returns the systemd-run words that limit the unit of a job: the equal cpu weight when an admission key is on,
// and the soft memory limit of the slot class of the job. A job with no slot is of the default class. A host with no key gets no word.
func limitProps(config model.HostConfig, slot model.Slot) []string {
	if len(limitedKeys(config)) == 0 {
		return nil
	}

	props := []string{"-p", cpuWeight}

	class := model.DefaultClass
	if slot.Limited() {
		class = slot.Class
	}

	if size, ok := config.SlotMemory[class]; ok {
		props = append(props, "-p", "MemoryHigh="+size)
	}

	return props
}

// checkLimits refuses a host that sets an admission key when its user manager has no cpu or memory controller,
// or, for host.max_memory_pressure, when the kernel has no memory pressure file. The refusal names the keys. A host with no key is not checked.
func (h *Host) checkLimits(ctx context.Context) error {
	keys := limitedKeys(h.config)
	if len(keys) == 0 {
		return nil
	}

	if err := h.checkControllers(ctx, keys); err != nil {
		return err
	}

	if h.config.MaxMemoryPressure == 0 {
		return nil
	}

	return h.checkPressureFile(ctx)
}

// checkControllers refuses a user manager that lacks the cpu or the memory controller. keys are the names of the keys that are set.
func (h *Host) checkControllers(ctx context.Context, keys []string) error {
	file, controllers, found, err := h.readControllers(ctx)
	if err != nil {
		return err
	}

	if !found {
		return fmt.Errorf("%w: %s needs the cpu and memory controllers in the user manager of the login user, and the host has no readable file %s. %s", ErrLimits, strings.Join(keys, ", "), file, delegateAdvice)
	}

	if missing := missingControllers(controllers); len(missing) > 0 {
		return fmt.Errorf("%w: %s needs the cpu and memory controllers in the user manager of the login user, and it lacks %s (it has %q). %s", ErrLimits, strings.Join(keys, ", "), strings.Join(missing, " and "), controllers, delegateAdvice)
	}

	return nil
}

// readControllers returns the path of the controllers file of the user manager of the login user, and what it holds. A file that cannot be read is not found.
func (h *Host) readControllers(ctx context.Context) (string, string, bool, error) {
	uid, err := h.run(ctx, "id", "id", "-ru")
	if err != nil {
		return "", "", false, err
	}

	file := fmt.Sprintf(controllersFile, model.FirstLine(uid))
	list, found, err := h.read(ctx, file)

	return file, list, found, err
}

// missingControllers returns the controllers of the job unit limits that the list does not name. The list is the text of a cgroup.controllers file.
func missingControllers(list string) []string {
	var missing []string

	fields := strings.Fields(list)

	for _, want := range []string{"cpu", "memory"} {
		if !slices.Contains(fields, want) {
			missing = append(missing, want)
		}
	}

	return missing
}

// checkPressureFile refuses a host whose kernel has no memory pressure file.
func (h *Host) checkPressureFile(ctx context.Context) error {
	if _, found, err := h.read(ctx, pressureFile); err != nil || found {
		return err
	}

	return fmt.Errorf("%w: host.max_memory_pressure needs %s, and the kernel of the host has none. Set it to 0 on this host", ErrLimits, pressureFile)
}

// read returns what cat prints for the file on the host. A file that cannot be read is not found. A dropped link is an error.
func (h *Host) read(ctx context.Context, file string) (string, bool, error) {
	result := h.link.Exec(ctx, "cat", file)
	if err := h.link.Drop(result); err != nil {
		return "", false, err
	}

	if result.ExitCode != 0 {
		return "", false, nil
	}

	return result.Stdout, true, nil
}
