package flow

import (
	"errors"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

// spawnResultType is the type name of the value that spawn returns. It differs from the name of a struct, because a struct reads each value of its own type name as a struct.
const spawnResultType = "spawn_result"

// errSpawnsJoined is the error of a + with the value that spawn returned.
var errSpawnsJoined = errors.New("the result of spawn cannot be joined with +. Join the lists of runs: first.runs + second.runs")

// spawnResult is the value that spawn returns: a struct that refuses +. The + of two structs keeps one value of each field, so it drops the runs of the first spawn.
type spawnResult struct {
	*starlarkstruct.Struct
}

// Type returns the type name of the value in a workflow file.
func (spawnResult) Type() string { return spawnResultType }

// Binary refuses + on both sides, and knows no other operator.
func (spawnResult) Binary(op syntax.Token, _ starlark.Value, _ starlark.Side) (starlark.Value, error) { //nolint:ireturn // the contract of starlark.HasBinary
	if op == syntax.PLUS {
		return nil, errSpawnsJoined
	}

	return nil, nil //nolint:nilnil // the contract of starlark.HasBinary: no value and no error is an operator that the type does not know
}

// CompareSameType compares the fields of two results of spawn.
func (r spawnResult) CompareSameType(op syntax.Token, other starlark.Value, depth int) (bool, error) {
	return starlark.CompareDepth(op, r.Struct, other.(spawnResult).Struct, depth) //nolint:errcheck,forcetypeassert,wrapcheck // starlark calls this for two values of one type, and its error is the text for the author
}
