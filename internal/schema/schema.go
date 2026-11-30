// Package schema checks JSON values against JSON Schema documents. A schema may refer to itself only: no address is ever loaded.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// self is the address of the schema document in the compiler. A $ref that starts with # names a part of it.
const self = "https://schema.invalid/self"

// errOutside is the reason that a $ref is refused: the schema may name itself only.
var errOutside = errors.New("a $ref may only name this schema")

// Schema is a compiled JSON Schema (draft 2020-12). The format keyword is not asserted.
type Schema struct {
	raw      json.RawMessage
	compiled *jsonschema.Schema
}

// document is the loader of the compiler: it serves the one schema and refuses every other address.
type document struct{ doc any }

// Load returns the schema for its own address and refuses any other, so a $ref outside the schema fails to compile.
func (d document) Load(address string) (any, error) {
	if address != self {
		return nil, errOutside
	}

	return d.doc, nil
}

// Compile reads a JSON Schema document. It returns the reason that the text is not a valid schema.
func Compile(raw []byte) (*Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("the schema is not JSON: %w", err)
	}

	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(document{doc: doc})

	compiled, err := compiler.Compile(self)
	if err != nil {
		// The library words a failure on several lines. The reason goes into one-line messages, so the lines join.
		return nil, errors.New(strings.Join(strings.Fields(err.Error()), " "))
	}

	return &Schema{raw: bytes.Clone(raw), compiled: compiled}, nil
}

// JSON is the text of the schema, as it was compiled.
func (s *Schema) JSON() json.RawMessage { return s.raw }

// Misfit is the first place where a value does not fit a schema. Path is the JSON pointer of the place, empty for the value as a whole.
type Misfit struct {
	Path   string
	Reason string
}

// Error says the reason, and the path when the misfit is inside the value.
func (m *Misfit) Error() string {
	if m.Path == "" {
		return m.Reason
	}

	return "at " + m.Path + ": " + m.Reason
}

// Check tests one JSON value. It returns nil when the value fits, and a *Misfit for the first place where it does not.
func (s *Schema) Check(value []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(value))
	if err != nil {
		return &Misfit{Reason: "the value is not JSON: " + err.Error()}
	}

	return s.validate(doc)
}

// CheckText tests a text as the JSON string of that text. It returns nil when the string fits, and a *Misfit when it does not.
func (s *Schema) CheckText(text string) error {
	return s.validate(text)
}

// validate tests a decoded JSON value.
func (s *Schema) validate(doc any) error {
	err := s.compiled.Validate(doc)
	if err == nil {
		return nil
	}

	// The library returns a *ValidationError for each misfit of a value that it decoded itself.
	var invalid *jsonschema.ValidationError

	errors.As(err, &invalid)

	return first(invalid)
}

// first walks down the first cause of each level to the leaf, which names one keyword and one place.
func first(e *jsonschema.ValidationError) *Misfit {
	for len(e.Causes) > 0 {
		e = e.Causes[0]
	}

	path := ""
	if len(e.InstanceLocation) > 0 {
		path = "/" + strings.Join(e.InstanceLocation, "/")
	}

	return &Misfit{Path: path, Reason: e.ErrorKind.LocalizedString(message.NewPrinter(language.English))}
}

// outline is the part of a schema that decides its example.
type outline struct {
	Type  json.RawMessage   `json:"type"`
	Enum  []json.RawMessage `json:"enum"`
	Const json.RawMessage   `json:"const"`
}

// Example is a value that the schema is most likely to take: the first member of enum, else const, else the zero of the type (the first type of a list).
// A schema with no such keyword gives null.
func (s *Schema) Example() json.RawMessage {
	var o outline
	if err := json.Unmarshal(s.raw, &o); err != nil { // a schema that is true or false has no keywords
		return json.RawMessage("null")
	}

	switch {
	case len(o.Enum) > 0:
		return o.Enum[0]
	case len(o.Const) > 0:
		return o.Const
	}

	return zero(o.Type)
}

// zero is the zero value of the first type of a type keyword. A missing or unknown type gives null.
func zero(keyword json.RawMessage) json.RawMessage {
	names := typeNames(keyword)
	if len(names) == 0 {
		return json.RawMessage("null")
	}

	switch names[0] {
	case "integer", "number":
		return json.RawMessage("0")
	case "boolean":
		return json.RawMessage("false")
	case "string":
		return json.RawMessage(`""`)
	case "array":
		return json.RawMessage("[]")
	case "object":
		return json.RawMessage("{}")
	}

	return json.RawMessage("null")
}

// typeNames reads a type keyword, which holds one type name or a list of them. It is empty for a missing keyword.
func typeNames(keyword json.RawMessage) []string {
	var one string
	if json.Unmarshal(keyword, &one) == nil {
		return []string{one}
	}

	var many []string
	if json.Unmarshal(keyword, &many) != nil {
		return nil
	}

	return many
}
