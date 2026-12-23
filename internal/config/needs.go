package config

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
)

const needsShape = `want a dict such as {"programs": ["yq"], "setup": "export PATH=$HOME/go/bin:$PATH && "}`

// needs is the needs argument of the project call: the programs that the gate calls, and the shell text that the gate puts before its command.
type needs model.Needs

// Unpack stores the dict. It refuses any other value, a key other than programs and setup, a list with no program, and a name that is not one word or that
// starts with a dash, which the shell would read as an option.
func (n *needs) Unpack(v starlark.Value) error {
	dict, ok := v.(*starlark.Dict)
	if !ok {
		return fmt.Errorf("got %s, %s", describe(v), needsShape)
	}

	var found needs

	for _, item := range dict.Items() {
		if err := found.set(item[0], item[1]); err != nil {
			return err
		}
	}

	if len(found.Programs) == 0 {
		return fmt.Errorf("`programs` names no program, %s", needsShape)
	}

	*n = found

	return nil
}

func (n *needs) set(key, value starlark.Value) error {
	switch name, _ := starlark.AsString(key); name {
	case "programs":
		return n.setPrograms(value)
	case "setup":
		setup, ok := starlark.AsString(value)
		if !ok {
			return fmt.Errorf("`setup` got %s, want a string", describe(value))
		}

		n.Setup = setup

		return nil
	default:
		return fmt.Errorf("unknown key %s, %s", key, needsShape)
	}
}

func (n *needs) setPrograms(value starlark.Value) error {
	list, ok := value.(*starlark.List)
	if !ok {
		return fmt.Errorf("`programs` got %s, want a list of program names", describe(value))
	}

	for i := range list.Len() {
		name, err := programName(list.Index(i))
		if err != nil {
			return err
		}

		n.Programs = append(n.Programs, name)
	}

	return nil
}

func programName(value starlark.Value) (string, error) {
	name, ok := starlark.AsString(value)
	if !ok || name == "" || strings.HasPrefix(name, "-") || strings.ContainsFunc(name, unicode.IsSpace) {
		return "", errors.New("`programs` holds " + value.String() + ", want the name of one program")
	}

	return name, nil
}
