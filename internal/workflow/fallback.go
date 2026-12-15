package workflow

import (
	"fmt"
	"strings"

	"go.starlark.net/starlark"
)

// FallbackKeyword is the keyword of the agent builtin that names the free model that the call runs on when its own usage window is spent.
const FallbackKeyword = "fallback"

// The keys of the fallback dict.
const (
	FallbackModel  = "model"
	FallbackRunner = "runner"
	FallbackFree   = "free"
)

// Fallback is the model and the runner that an agent call runs on while its own usage window is spent. Its runner is always a named runner.
// The zero Fallback has no runner and means the call names none.
type Fallback struct {
	Model  string
	Runner string
}

// ReadFallback reads the fallback keyword of an agent call: a dict with the keys model, runner and free, where free is True.
// None and an absent argument give the zero Fallback. Each refusal names the key as fallback.<key>.
func ReadFallback(v starlark.Value) (Fallback, error) {
	dict, ok := Optional[*starlark.Dict](v)
	if !ok {
		return Fallback{}, fmt.Errorf("%s must be a dict, not a %s. Write %s = {\"model\": ..., \"runner\": ..., \"free\": True}", FallbackKeyword, v.Type(), FallbackKeyword)
	}

	if dict == nil {
		return Fallback{}, nil
	}

	fields := map[string]starlark.Value{}

	for _, item := range dict.Items() {
		key, isText := starlark.AsString(item[0])
		if !isText || key != FallbackModel && key != FallbackRunner && key != FallbackFree {
			return Fallback{}, fmt.Errorf("%s.%s is not a key of the fallback. Use %s, %s and %s", FallbackKeyword, strings.Trim(item[0].String(), `"`), FallbackModel, FallbackRunner, FallbackFree)
		}

		fields[key] = item[1]
	}

	model, err := fallbackText(fields, FallbackModel)
	if err != nil {
		return Fallback{}, err
	}

	runner, err := fallbackText(fields, FallbackRunner)
	if err != nil {
		return Fallback{}, err
	}

	if free, set := fields[FallbackFree]; !set || free != starlark.True {
		return Fallback{}, fmt.Errorf("%s.%s must be True: a paid fallback is not allowed, and the engine runs only a free model as a fallback", FallbackKeyword, FallbackFree)
	}

	return Fallback{Model: model, Runner: runner}, nil
}

// fallbackText reads one text key of the fallback: it must be set and not blank.
func fallbackText(fields map[string]starlark.Value, key string) (string, error) {
	text, isText := starlark.AsString(fields[key])
	if !isText || strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("%s.%s must be a non-blank text. Set it", FallbackKeyword, key)
	}

	return text, nil
}

func fallbackRule(v starlark.Value) error {
	_, err := ReadFallback(v)

	return err
}
