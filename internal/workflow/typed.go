package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/schema"
)

// outputsKeyword is the keyword of agent that declares the outputs of the call, and soleOutputKeyword the one that names the output that may stand alone. schemaKeyword is the keyword of wait that holds the schema of the answer.
const (
	outputsKeyword    = "outputs"
	soleOutputKeyword = "sole_output"
	schemaKeyword     = "schema"
)

// Output is one declared output of an agent call. Schema is nil for a name of the list form, whose value is text.
type Output struct {
	Name   string
	Schema *schema.Schema
}

// Outputs reads the outputs keyword of agent: a list of names, or a dict from a name to a JSON Schema. None and an absent keyword declare none.
// The check and the run both read it, so one function owns the rule.
func Outputs(v starlark.Value) ([]Output, error) {
	if dict, isDict := v.(*starlark.Dict); isDict {
		return typedOutputs(dict)
	}

	names, err := Words(outputsKeyword, v)
	if err != nil {
		return nil, err
	}

	declared := make([]Output, len(names))
	for i, name := range names {
		declared[i] = Output{Name: name}
	}

	return declared, nil
}

// SoleOutput refuses a sole_output that the call does not declare in outputs as a name of the list form. An empty name is no sole output.
func SoleOutput(name string, declared []Output) error {
	if name == "" {
		return nil
	}

	if slices.ContainsFunc(declared, func(output Output) bool { return output.Schema != nil }) {
		return errors.New("sole_output needs outputs as a list of names, because an output with a schema has no empty value. Write outputs as a list, or remove sole_output")
	}

	if !slices.Contains(declared, Output{Name: name}) {
		return fmt.Errorf("sole_output names %q, which is not in outputs. Add it to outputs, or remove sole_output", name)
	}

	return nil
}

// typedOutputs reads a dict of outputs. A name must be text, and its value a JSON Schema that compiles.
func typedOutputs(dict *starlark.Dict) ([]Output, error) {
	declared := make([]Output, 0, dict.Len())

	for _, entry := range dict.Items() {
		name, isText := starlark.AsString(entry[0])
		if !isText {
			return nil, fmt.Errorf("outputs must name each output with a string, and %s is a %s", entry[0], entry[0].Type())
		}

		compiled, err := compileSchema(fmt.Sprintf("outputs %q", name), entry[1])
		if err != nil {
			return nil, err
		}

		declared = append(declared, Output{Name: name, Schema: compiled})
	}

	return declared, nil
}

// WaitSchema reads the schema keyword of wait: a JSON Schema dict for the answer. It returns the JSON text of the schema, and no text for None and an absent keyword.
func WaitSchema(v starlark.Value) (json.RawMessage, error) {
	if v == nil || v == starlark.None {
		return nil, nil
	}

	compiled, err := compileSchema(schemaKeyword, v)
	if err != nil {
		return nil, err
	}

	return compiled.JSON(), nil
}

// compileSchema compiles one JSON Schema that a workflow file wrote as a dict. what names it in the error.
func compileSchema(what string, v starlark.Value) (*schema.Schema, error) {
	dict, isDict := v.(*starlark.Dict)
	if !isDict {
		return nil, fmt.Errorf(`%s must be a JSON Schema dict, such as {"type": "integer"}`, what)
	}

	text, err := jsonText(dict)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}

	compiled, err := schema.Compile([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}

	return compiled, nil
}

// outputsRule is the rule of the outputs keyword of agent.
func outputsRule(v starlark.Value) error {
	_, err := Outputs(v)

	return err
}

// schemaRule is the rule of the schema keyword of wait.
func schemaRule(v starlark.Value) error {
	_, err := WaitSchema(v)

	return err
}
