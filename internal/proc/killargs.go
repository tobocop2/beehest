package proc

// userFlag makes systemctl and systemd-run talk to the user manager.
const userFlag = "--user"

// KillArgs returns the systemctl words that send SIGKILL to every process in the control group of a unit, also a process that left the process group of the unit.
func KillArgs(unit string) []string {
	return []string{userFlag, "kill", "--kill-whom=all", "--signal=SIGKILL", unit}
}
