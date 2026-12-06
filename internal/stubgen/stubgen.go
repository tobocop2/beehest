// Package stubgen writes the Python stubs that a Starlark language server reads for the builtins of a workflow file.
package stubgen

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tobocop2/beehest/internal/atomicfile"
	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// FolderName is the folder of the config folder that holds the stubs.
	FolderName = "stubs"
	// BuiltinsFile is the stub file of the builtins of the step modules.
	BuiltinsFile = "beehest.py"
	// JSONFile is the stub file of the json module of Starlark.
	JSONFile = "json/__init__.py"

	folderMode = 0o750
	fileMode   = 0o600
	noDefault  = "None"
	bodyIndent = "    "
)

// File is one stub file: its path under the output folder, with slashes, and its text.
type File struct {
	Path string
	Text string
}

// Render makes the stub files of the builtins that the step modules declare, and of the json module. It fails when the modules clash.
func Render(modules []step.Module) ([]File, error) {
	registry, err := step.NewRegistry(modules)
	if err != nil {
		return nil, fmt.Errorf("the step modules clash: %w", err)
	}

	var text strings.Builder

	for i, name := range registry.Names() {
		builtin, _ := registry.Builtin(name)

		if i > 0 {
			text.WriteString("\n\n")
		}

		text.WriteString(definition(builtin))
	}

	return []File{{Path: BuiltinsFile, Text: text.String()}, {Path: JSONFile, Text: jsonStub}}, nil
}

// Sync writes the stubs of the modules under dir. It writes only a file that is missing or that holds other bytes, and it returns the paths that it wrote.
// A failure returns the paths that it wrote before it failed.
func Sync(dir string, modules []step.Module) ([]string, error) {
	files, err := Render(modules)
	if err != nil {
		return nil, err
	}

	var written []string

	for _, file := range files {
		wrote, err := syncFile(dir, file)
		if err != nil {
			return written, err
		}

		if wrote {
			written = append(written, pathOf(dir, file))
		}
	}

	return written, nil
}

// syncFile writes one stub file when it is missing or holds other bytes, and reports whether it wrote.
func syncFile(dir string, file File) (bool, error) {
	path := pathOf(dir, file)

	current, err := os.ReadFile(path) //nolint:gosec // the path is the stub folder of the config folder and a fixed name of this package
	if err == nil && string(current) == file.Text {
		return false, nil
	}

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("read %s: %w", path, err)
	}

	return true, Write(dir, []File{file})
}

// pathOf is the path of a stub file under dir.
func pathOf(dir string, file File) string { return filepath.Join(dir, filepath.FromSlash(file.Path)) }

// Write writes the files under dir and makes the folders that they need.
func Write(dir string, files []File) error {
	for _, file := range files {
		path := pathOf(dir, file)

		if err := os.MkdirAll(filepath.Dir(path), folderMode); err != nil {
			return fmt.Errorf("make the folder of %s: %w", path, err)
		}

		if err := atomicfile.Write(path, []byte(file.Text), fileMode); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}

	return nil
}

// definition is the def of one builtin, with its docstring when the builtin has a doc.
func definition(builtin step.Builtin) string {
	line := "def " + builtin.Name + "(" + parameters(builtin.Params) + ") -> dict:\n"

	return line + docstring(builtin) + bodyIndent + "pass\n"
}

// parameters lists the keywords in the order that the call binds them. Python allows no required parameter after an optional one, so the first
// required keyword that follows an optional one starts the keyword-only parameters, behind a bare star. A builtin with no fixed keywords takes any.
func parameters(params []workflow.Param) string {
	if params == nil {
		return "**kwargs"
	}

	texts := make([]string, 0, len(params)+1)
	optional, keywordOnly := false, false

	for _, param := range params {
		if param.Required && optional && !keywordOnly {
			texts, keywordOnly = append(texts, "*"), true
		}

		optional = optional || !param.Required
		texts = append(texts, parameter(param))
	}

	return strings.Join(texts, ", ")
}

// parameter is one keyword: `name: type = default`. A keyword of any kind has no annotation, and an optional keyword defaults to None.
func parameter(param workflow.Param) string {
	typed := annotation(param.Kind)

	switch {
	case typed != "" && param.Required:
		return param.Name + ": " + typed
	case typed != "":
		return param.Name + ": " + typed + " = " + defaultOf(param)
	case param.Required:
		return param.Name
	}

	return param.Name + "=" + defaultOf(param)
}

func defaultOf(param workflow.Param) string {
	if param.Default == "" {
		return noDefault
	}

	return param.Default
}

// annotation is the Python type of a kind of keyword. A keyword of kind any has none.
func annotation(kind workflow.Kind) string {
	switch kind {
	case workflow.KindText:
		return "str"
	case workflow.KindInt:
		return "int"
	case workflow.KindBool:
		return "bool"
	case workflow.KindList:
		return "list"
	case workflow.KindDict:
		return "dict"
	case workflow.KindAny:
	}

	return ""
}

// docstring is the docstring of a builtin: the doc, then one line for each keyword that has a doc. It is "" when the builtin has no doc.
func docstring(builtin step.Builtin) string {
	if builtin.Doc == "" {
		return ""
	}

	var args []string

	for _, param := range builtin.Params {
		if param.Doc != "" {
			args = append(args, bodyIndent+bodyIndent+param.Name+": "+param.Doc+"\n")
		}
	}

	if len(args) == 0 {
		return bodyIndent + `"""` + builtin.Doc + `"""` + "\n"
	}

	return bodyIndent + `"""` + builtin.Doc + "\n\n" + bodyIndent + "Args:\n" + strings.Join(args, "") + bodyIndent + `"""` + "\n"
}
