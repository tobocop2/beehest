package model

import (
	"errors"
	"strings"
)

// ErrNoCapability is the cause when a forge cannot do what a caller asks. A caller tests for it with errors.Is.
// The package forge names the same value, so a backend and the merge see one sentinel.
var ErrNoCapability = errors.New("the forge cannot do this")

// ErrNoPermission is the cause of a write that the forge refuses because the account may not make it. A caller tests for it with errors.Is.
// The same write fails again until the owner changes the rights of the account.
var ErrNoPermission = errors.New("the account has no permission for this write")

// MissingAbility is the error of a forge that cannot do one thing. Ability holds words of beehest, so a refusal may show it. Reason may hold text of the forge.
type MissingAbility struct {
	Ability string
	Reason  string
}

func (m *MissingAbility) Error() string {
	parts := []string{ErrNoCapability.Error(), m.Ability}
	if m.Reason != "" {
		parts = append(parts, m.Reason)
	}

	return strings.Join(parts, ": ")
}

// Unwrap returns ErrNoCapability, so errors.Is finds the cause.
func (*MissingAbility) Unwrap() error { return ErrNoCapability }
