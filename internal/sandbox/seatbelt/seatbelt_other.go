//go:build !darwin

package seatbelt

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"

	"github.com/tobocop2/beehest/internal/sandbox"
)

// Enforcer cannot run on this system.
type Enforcer struct{}

// New returns the Seatbelt enforcer.
func New() Enforcer { return Enforcer{} }

// Name returns Name.
func (Enforcer) Name() string { return Name }

// Check says that Seatbelt needs macOS.
func (Enforcer) Check() error {
	return fmt.Errorf("%w: Seatbelt is a macOS feature, and this is %s", sandbox.ErrUnavailable, runtime.GOOS)
}

// Run is never called: Check refuses first.
func (Enforcer) Run(context.Context, sandbox.Plan, int, sandbox.Command) (int, error) {
	return 0, fmt.Errorf("%w: Seatbelt is a macOS feature", sandbox.ErrUnavailable)
}

// Start is never called: Check refuses first.
func (Enforcer) Start(context.Context, sandbox.Plan, int, sandbox.Command) (*exec.Cmd, error) {
	return nil, fmt.Errorf("%w: Seatbelt is a macOS feature", sandbox.ErrUnavailable)
}
