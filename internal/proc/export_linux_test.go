//go:build linux

package proc

// WithScopeTools returns r with the programs and the unit name prefix that tests supply for the scope of a capped command. An empty value keeps the system one.
func WithScopeTools(r ExecRunner, systemdRun, systemctl, unitPrefix string) ExecRunner {
	r.hooks = platformHooks{systemdRun: systemdRun, systemctl: systemctl, unitPrefix: unitPrefix}

	return r
}

// WithCgroupDir returns r with the folder that holds the cgroups of the scopes, for the hard kill of a scope that does not stop.
func WithCgroupDir(r ExecRunner, dir string) ExecRunner {
	r.hooks.cgroupRoot = dir

	return r
}

// StartTimeIn is StartTime with the folder of the process files that a test supplies.
func StartTimeIn(root string, pid int) (string, error) { return startTime(root, pid) }
