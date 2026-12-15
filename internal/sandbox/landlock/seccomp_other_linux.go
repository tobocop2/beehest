//go:build linux && !amd64 && !arm64

package landlock

import "errors"

// errNoFilter is the reason that Check gives on a processor architecture where beehest has no socket filter.
var errNoFilter = errors.New("beehest has no socket filter for this processor architecture")

// newKernel returns the seccomp filter of this machine. On this processor architecture beehest has no filter, so the enforcer says it cannot run at
// any Landlock ABI.
func newKernel() filterKernel { return filterKernel{} }

type filterKernel struct{}

func (filterKernel) install(int) error { return errNoFilter }
