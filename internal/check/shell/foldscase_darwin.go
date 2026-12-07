//go:build darwin

package shell

import "golang.org/x/sys/unix"

// pcCaseSensitive is _PC_CASE_SENSITIVE of sys/unistd.h: pathconf answers 0 for a volume that ignores case.
const pcCaseSensitive = 11

// foldsCase asks the operating system whether the volume of the folder dir ignores case. A folder that pathconf cannot read answers yes.
func foldsCase(dir string) bool {
	sensitive, err := unix.Pathconf(dir, pcCaseSensitive)

	return err != nil || sensitive == 0
}
