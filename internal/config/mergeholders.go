package config

import (
	"fmt"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
)

// mergeHolders is the merge_holders argument. A project that leaves it out has the empty value, which counts every account.
type mergeHolders model.MergeHolders

// Unpack stores the name of the holders, and refuses a value that is no text and a text that names none.
func (m *mergeHolders) Unpack(v starlark.Value) error {
	var raw text
	if err := raw.Unpack(v); err != nil {
		return err
	}

	found, err := model.ParseMergeHolders(raw.Value)
	if err != nil {
		return fmt.Errorf("%w, or leave the key out", err)
	}

	*m = mergeHolders(found)

	return nil
}
