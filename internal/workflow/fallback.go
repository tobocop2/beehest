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

	fields, err := wholeFallback(dict)
	if err != nil {
		return Fallback{}, err
	}

	model, _ := starlark.AsString(fields[FallbackModel])
	runner, _ := starlark.AsString(fields[FallbackRunner])

	return Fallback{Model: model, Runner: runner}, nil
}

// fallbackRule is the rule of the fallback keyword of the check. A dict that the check reads may hold only the literal members of the dict of the call, so a key that is absent is left to the run.
func fallbackRule(v starlark.Value) error {
	dict, _ := Optional[*starlark.Dict](v)
	if dict == nil {
		return nil
	}

	fields, err := fallbackFields(dict)
	if err != nil {
		return err
	}

	return checkFallback(fields, false)
}

// wholeFallback collects the keys of the fallback dict of a run and refuses a key that is absent or has a bad value.
func wholeFallback(dict *starlark.Dict) (map[string]starlark.Value, error) {
	fields, err := fallbackFields(dict)
	if err != nil {
		return nil, err
	}

	return fields, checkFallback(fields, true)
}

// fallbackFields collects the keys of the fallback dict and refuses a key that is not one of the three.
func fallbackFields(dict *starlark.Dict) (map[string]starlark.Value, error) {
	fields := map[string]starlark.Value{}

	for _, item := range dict.Items() {
		key, isText := starlark.AsString(item[0])
		if !isText || key != FallbackModel && key != FallbackRunner && key != FallbackFree {
			return nil, fmt.Errorf("%s.%s is not a key of the fallback. Use %s, %s and %s", FallbackKeyword, strings.Trim(item[0].String(), `"`), FallbackModel, FallbackRunner, FallbackFree)
		}

		fields[key] = item[1]
	}

	return fields, nil
}

// checkFallback checks the values of the keys that are set: model and runner are non-blank text, and free is True. With whole set, a key that is absent is refused too.
func checkFallback(fields map[string]starlark.Value, whole bool) error {
	for _, key := range []string{FallbackModel, FallbackRunner} {
		if value, set := fields[key]; set || whole {
			if text, isText := starlark.AsString(value); !isText || strings.TrimSpace(text) == "" {
				return fmt.Errorf("%s.%s must be a non-blank text. Set it", FallbackKeyword, key)
			}
		}
	}

	if value, set := fields[FallbackFree]; (set || whole) && value != starlark.True {
		return fmt.Errorf("%s.%s must be True: a paid fallback is not allowed, and the engine runs only a free model as a fallback", FallbackKeyword, FallbackFree)
	}

	return nil
}
