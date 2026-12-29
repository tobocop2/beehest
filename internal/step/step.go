// Package step is the contract between the engine and the modules that hold the builtin steps of a workflow file.
// A module is a plain value that the composition root builds and passes to the engine. The engine builds its builtin map
// and its table of step kinds from the list of modules, and refuses a list in which two modules name the same builtin or the same step kind.
package step

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

// Module is a named set of builtins and the step kinds that it records.
type Module struct {
	Name string
	// Version is the version of the recorded steps of the module. A change to a builtin of the module that changes its recorded steps bumps it.
	// It is 0 for a module that stands for several modules whose versions the host package keeps in a table of its own: the module of package flow.
	Version  int
	Builtins []Builtin
	// Kinds are the counted step kinds that the module records: the start of the name `<kind>:<label>#<n>` of each step.
	// A builtin that records no counted step, or records steps of another name, is not listed.
	Kinds []string
	// Commands are the slot classes that the module owns.
	Commands []CommandClass
	// StaleLines are the lines of the text of the generated documents that name no builtin of the module. The generator refuses them.
	StaleLines []string
}

// CommandClass is a slot class that a module owns: the value of the `slots` keyword of a command call. Its name matches model.SlotClassPattern and is neither model.DefaultClass nor model.GateClass.
type CommandClass struct {
	Class string
	// Dry is what a command call in the class prints in a dry run. It is data, so the dry run runs no code of the module.
	Dry DryAnswer
	// Line gives the extra fields of the step line of a call in the class. A nil Line adds none.
	Line *Line
}

// DryAnswer is the output that a command call in a class gives in a dry run.
type DryAnswer struct {
	Stdout string
	Stderr string
	RC     int
}

// Line gives the extra fields that the step line of a command call in a class shows after the core fields.
type Line struct {
	// Fields declares every field that Read may return, in print order, with its kind.
	Fields []FieldSpec
	// Read decodes the recorded output of one step. It returns no field, or every declared field in the order of Fields.
	// It returns an error for an output that it cannot read.
	Read func(CommandRecord) ([]Field, error)
}

// CommandRecord is the recorded output of one command call.
type CommandRecord struct {
	Stdout string
	Stderr string
	RC     int
}

// FieldKind is the kind of the value of a field.
type FieldKind int

// The kinds of the value of a field.
const (
	KindInt FieldKind = iota + 1
	KindText
	KindBool
)

// FieldSpec is the name and the kind of one field that a Line declares.
type FieldSpec struct {
	Name string
	Kind FieldKind
}

// Field is one named value of a step line.
type Field struct {
	Name  string
	Value Value
}

// Fields are the fields of a step line in the order that the Line declares. It encodes as one JSON object that keeps this order.
type Fields []Field

// Value is the value of a field. Make it with Int, Text or Bool.
type Value struct {
	kind FieldKind
	n    int
	s    string
	b    bool
}

// Int is the value of an integer field. A zero stays a number.
func Int(n int) Value { return Value{kind: KindInt, n: n} }

// Text is the value of a text field.
func Text(s string) Value { return Value{kind: KindText, s: s} }

// Bool is the value of a boolean field.
func Bool(b bool) Value { return Value{kind: KindBool, b: b} }

// Kind is the kind of the value. A zero Value has no kind.
func (v Value) Kind() FieldKind { return v.kind }

// String is the text of the value as the status line prints it.
func (v Value) String() string {
	switch v.kind {
	case KindInt:
		return strconv.Itoa(v.n)
	case KindBool:
		return strconv.FormatBool(v.b)
	case KindText:
		return v.s
	}

	return v.s
}

// encoded is the JSON text of the value: a number, a string or a boolean. A string always encodes, so no encoding fails.
func (v Value) encoded() []byte {
	switch v.kind {
	case KindInt:
		return []byte(strconv.Itoa(v.n))
	case KindBool:
		return []byte(strconv.FormatBool(v.b))
	case KindText:
		return quote(v.s)
	}

	return quote(v.s)
}

// quote is the JSON text of a string. A string always encodes, so the error of the encoder is never set.
func quote(s string) []byte {
	text, _ := json.Marshal(s) //nolint:errcheck // a string always encodes

	return text
}

// MarshalJSON encodes the fields as one object with the keys in the order of the slice, which a map cannot keep.
func (f Fields) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer

	out.WriteByte('{')

	for i, field := range f {
		if i > 0 {
			out.WriteByte(',')
		}

		out.Write(quote(field.Name))
		out.WriteByte(':')
		out.Write(field.Value.encoded())
	}

	out.WriteByte('}')

	return out.Bytes(), nil
}

// Decode reads the fields of one step with Read and checks them against the declaration. It returns no field for a step that has none.
// A field that does not match the declared name and kind at its place is an error, as is an output that Read refuses.
func (l Line) Decode(record CommandRecord) (Fields, error) {
	read, err := l.Read(record)
	if err != nil {
		return nil, fmt.Errorf("read the output of the step: %w", err)
	}

	if len(read) == 0 {
		return nil, nil
	}

	if len(read) != len(l.Fields) {
		return nil, fmt.Errorf("the line returned %d fields and declares %d", len(read), len(l.Fields))
	}

	for i, field := range read {
		if spec := l.Fields[i]; field.Name != spec.Name || field.Value.Kind() != spec.Kind {
			return nil, fmt.Errorf("field %d is %q and the line declares %q", i+1, field.Name, spec.Name)
		}
	}

	return Fields(read), nil
}

// Builtin is one function of a workflow file.
type Builtin struct {
	Name string
	// Group is the heading under which the generated documents list the builtin, and Summary is its one plain sentence there.
	// The generator of the documents refuses a builtin with no group or no summary.
	Group   string
	Summary string
	// Doc says what the builtin does and what it returns. It is "" for a builtin that has no doc yet.
	Doc string
	// Params is the signature that the check and the run read. It is nil for a builtin that takes no fixed keywords, and an empty list for one that takes none.
	Params []workflow.Param
	// Results lists the fields of the struct that the builtin always returns. It is nil for a builtin whose result has no fixed fields.
	Results []string
	// NeedsRepository is true for a builtin that reads git or a forge. The engine refuses a call of it in a project with no repository, before the call reads its arguments.
	NeedsRepository bool
	// NeedsForge is true for a builtin that reads or writes a forge. Only the generated documents read it.
	NeedsForge bool
	// ExemptKeyword is the keyword that exempts a call of such a builtin when it holds a non-empty program, because a call that names its own program reads no git.
	// It is "" when no keyword exempts the call.
	ExemptKeyword string
	// Call runs one call of the builtin. b is the Starlark function that the engine made for the name, and c is the call that the engine gives it.
	Call func(c Call, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error)
}

// Call is what the engine gives a builtin call. A module reads the run through it and never reads the engine.
// The engine calls a builtin on the goroutine of the run, so a builtin never runs beside another builtin of its run.
type Call interface {
	// Project is the project of the run.
	Project() model.Project
	// Item is the id of the item that the run works.
	Item() string
}

// Registry is what the engine builds from a list of modules.
type Registry struct {
	builtins map[string]Builtin
	kinds    []string
	classes  map[string]CommandClass
}

// NewRegistry builds the registry of the modules. It refuses a builtin, step kind or command class named twice, and an empty, reserved or malformed class name.
func NewRegistry(modules []Module) (Registry, error) {
	b := builder{registry: Registry{builtins: map[string]Builtin{}, classes: map[string]CommandClass{}}, builtinOwner: map[string]string{}, kindOwner: map[string]string{}, classOwner: map[string]string{}}

	for _, module := range modules {
		b.addBuiltins(module)
		b.addKinds(module)
		b.addClasses(module)
	}

	if err := errors.Join(b.problems...); err != nil {
		return Registry{}, err
	}

	slices.Sort(b.registry.kinds)

	return b.registry, nil
}

// builder collects the registry and the clashes of a list of modules. The owner maps name the module that first took a builtin, a kind or a class.
type builder struct {
	registry     Registry
	builtinOwner map[string]string
	kindOwner    map[string]string
	classOwner   map[string]string
	problems     []error
}

func (b *builder) addClasses(module Module) {
	for _, command := range module.Commands {
		if err := b.checkClass(module.Name, command); err != nil {
			b.problems = append(b.problems, err)

			continue
		}

		b.classOwner[command.Class] = module.Name
		b.registry.classes[command.Class] = command
	}
}

// checkClass refuses a class name that no module can own, a class that an earlier module owns, and a class with a Line that no step can use.
func (b *builder) checkClass(module string, command CommandClass) error {
	if err := checkClassName(module, command.Class); err != nil {
		return err
	}

	if owner, taken := b.classOwner[command.Class]; taken {
		return fmt.Errorf("module %q and module %q both own the command class %q. Rename one or remove one", owner, module, command.Class)
	}

	if err := checkLine(command.Line); err != nil {
		return fmt.Errorf("module %q command class %q: %w", module, command.Class, err)
	}

	return nil
}

// checkClassName refuses the class names that no module can own: an empty name, a reserved name and a name that is not a plain word.
func checkClassName(module, class string) error {
	switch {
	case class == "":
		return fmt.Errorf("module %q declares a command class with no name. Name it or remove it", module)
	case class == model.DefaultClass || class == model.GateClass:
		return fmt.Errorf("module %q declares the command class %q, which is reserved. Rename it or remove it", module, class)
	case !model.SlotClassPattern.MatchString(class):
		return fmt.Errorf("module %q declares the command class %q. Use letters, digits, dot, underscore and hyphen, and start with a letter or a digit", module, class)
	}

	return nil
}

// checkLine refuses a Line that no step can use: it has no Read, no field, a field with no name or kind, or a name that the core step line has or the Line repeats.
func checkLine(line *Line) error {
	if line == nil {
		return nil
	}

	if line.Read == nil || len(line.Fields) == 0 {
		return errors.New("the line needs a Read and at least one field")
	}

	seen := map[string]bool{}

	for _, spec := range line.Fields {
		if err := checkSpec(spec, seen); err != nil {
			return err
		}

		seen[spec.Name] = true
	}

	return nil
}

// checkSpec refuses a field with no name or no valid kind, a name that an earlier field of the line took, and a name of the core step line.
func checkSpec(spec FieldSpec, seen map[string]bool) error {
	switch {
	case !wordName(spec.Name) || spec.Kind < KindInt || spec.Kind > KindBool:
		return fmt.Errorf("the field %q of the line needs a name of lower case letters and underscores and a valid kind", spec.Name)
	case seen[spec.Name]:
		return fmt.Errorf("the line names the field %q twice", spec.Name)
	case coreField(spec.Name):
		return fmt.Errorf("the field %q is a field of the core step line. Rename it", spec.Name)
	}

	return nil
}

// The names that the status line prints for the core fields of a step. A field of a Line may take none of them, and the status line takes its names from here.
const (
	NameExitCode         = "exit_code"
	NameLabel            = "label"
	NameLogin            = "login"
	NameModel            = "model"
	NameStop             = "stop"
	NameVerdict          = "verdict"
	NameHead             = "head"
	NameRewrote          = "rewrote"
	NameGate             = "gate"
	NameSteps            = "steps"
	NameWaitsOn          = "waits_on"
	NameOutputUnreadable = "output_unreadable"
	NameLoopNote         = "loop_note"
	NameTry              = "try"
	NameError            = "error"
)

// CoreNames lists the names that the status line prints for the core fields of a step.
func CoreNames() []string {
	return []string{NameExitCode, NameLabel, NameLogin, NameModel, NameStop, NameVerdict, NameHead, NameRewrote, NameGate, NameSteps, NameWaitsOn, NameOutputUnreadable, NameLoopNote, NameTry, NameError}
}

// coreField reports whether the status line already prints a field of this name.
func coreField(name string) bool {
	return slices.Contains(CoreNames(), name)
}

// wordName reports whether the name has the form of the core names: lower case letters and underscores. Any other character breaks the name=value text of the status line.
func wordName(name string) bool {
	return name != "" && strings.IndexFunc(name, func(r rune) bool { return r != '_' && (r < 'a' || r > 'z') }) < 0
}

func (b *builder) addBuiltins(module Module) {
	for _, builtin := range module.Builtins {
		if owner, taken := b.builtinOwner[builtin.Name]; taken {
			b.problems = append(b.problems, fmt.Errorf("module %q and module %q both define the builtin %q. Rename one or remove one", owner, module.Name, builtin.Name))

			continue
		}

		b.builtinOwner[builtin.Name] = module.Name
		b.registry.builtins[builtin.Name] = builtin
	}
}

func (b *builder) addKinds(module Module) {
	for _, kind := range module.Kinds {
		if owner, taken := b.kindOwner[kind]; taken {
			b.problems = append(b.problems, fmt.Errorf("module %q and module %q both record the step kind %q. Rename one or remove one", owner, module.Name, kind))

			continue
		}

		b.kindOwner[kind] = module.Name
		b.registry.kinds = append(b.registry.kinds, kind)
	}
}

// Builtin returns the builtin of a name, and false when no module defines it.
func (r Registry) Builtin(name string) (Builtin, bool) {
	builtin, ok := r.builtins[name]

	return builtin, ok
}

// DryAnswer returns what a command call in the slot class prints in a dry run, and false when no module owns the class.
func (r Registry) DryAnswer(class string) (DryAnswer, bool) {
	command, ok := r.classes[class]

	return command.Dry, ok
}

// Line returns the line of a slot class, and false when no module owns the class or the class has no line.
func (r Registry) Line(class string) (Line, bool) {
	command, ok := r.classes[class]
	if !ok || command.Line == nil {
		return Line{}, false
	}

	return *command.Line, true
}

// Names lists the names of the builtins, sorted.
func (r Registry) Names() []string {
	return slices.Sorted(maps.Keys(r.builtins))
}

// Table is the table of the builtins for the static check. It holds the names, the signatures and the result fields of every module, and no call of a module.
func (r Registry) Table() workflow.Table {
	decls := make([]workflow.Decl, 0, len(r.builtins))

	for _, name := range r.Names() {
		builtin := r.builtins[name]
		decls = append(decls, workflow.Decl{Name: builtin.Name, Params: builtin.Params, Results: builtin.Results, NeedsRepository: builtin.NeedsRepository, ExemptKeyword: builtin.ExemptKeyword})
	}

	return workflow.NewTable(decls)
}

// Kinds lists the counted step kinds of all modules, sorted.
func (r Registry) Kinds() []string {
	return slices.Clone(r.kinds)
}
