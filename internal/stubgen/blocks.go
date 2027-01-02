package stubgen

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tobocop2/beehest/internal/step"
	"github.com/tobocop2/beehest/internal/workflow"
)

// The markers that hold the generated text of a document. The text outside them is written by a person.
const (
	blocksBegin = "<!-- blocks:begin, written by make docs-blocks -->\n"
	blocksEnd   = "<!-- blocks:end -->\n"
)

// blockGroup is the builtins of one group, in the order of their modules.
type blockGroup struct {
	title    string
	builtins []step.Builtin
}

// Splice puts generated between the two markers of document. It fails when the document has no pair of markers.
func Splice(document, generated string) (string, error) {
	head, rest, begins := strings.Cut(document, blocksBegin)
	_, tail, ends := strings.Cut(rest, blocksEnd)

	if !begins || !ends {
		return "", fmt.Errorf("the document needs the line %q and, after it, the line %q", strings.TrimSpace(blocksBegin), strings.TrimSpace(blocksEnd))
	}

	return head + blocksBegin + generated + blocksEnd + tail, nil
}

// Blocks is the text of the builtins of the modules for two documents: the short tables of the README and the full text of the page of the building blocks.
// It fails when the modules are invalid or when a builtin has no group or no summary.
func Blocks(modules []step.Module) (readme, page string, err error) {
	groups, err := blockGroupsOf(modules)
	if err != nil {
		return "", "", err
	}

	return readmeBlocks(groups), pageBlocks(groups), nil
}

// blockGroupsOf sorts the builtins of the modules into their groups. The groups and the builtins of a group keep the order in which the modules list them.
func blockGroupsOf(modules []step.Module) ([]blockGroup, error) {
	if _, err := step.NewRegistry(modules); err != nil {
		return nil, fmt.Errorf("the step modules are invalid: %w", err)
	}

	var (
		groups   []blockGroup
		problems []error
	)

	for _, module := range modules {
		problems = append(problems, checkListed(module))

		for _, builtin := range module.Builtins {
			problems = append(problems, checkDescribed(module.Name, builtin))
			groups = addToGroup(groups, builtin)
		}
	}

	// Join drops the nil errors. The caller reads no group when a builtin has a problem.
	return groups, errors.Join(problems...)
}

// checkDescribed fails for a builtin that the documents cannot show.
func checkDescribed(module string, builtin step.Builtin) error {
	if builtin.Group == "" || builtin.Summary == "" {
		return fmt.Errorf("the builtin %q has no group or no summary. Give it both where module %q declares it", builtin.Name, module)
	}

	return nil
}

// checkListed fails for a line of the documents that names no builtin of the module.
func checkListed(module step.Module) error {
	if len(module.StaleLines) > 0 {
		return fmt.Errorf("module %q has a line for no builtin of its own: %q. Remove the line, or give it the name of a builtin", module.Name, module.StaleLines)
	}

	return nil
}

// addToGroup adds a builtin to its group, and adds the group at the end when the builtin is its first.
func addToGroup(groups []blockGroup, builtin step.Builtin) []blockGroup {
	at := slices.IndexFunc(groups, func(g blockGroup) bool { return g.title == builtin.Group })
	if at < 0 {
		at, groups = len(groups), append(groups, blockGroup{title: builtin.Group})
	}

	groups[at].builtins = append(groups[at].builtins, builtin)

	return groups
}

// readmeBlocks is the collapsed list of the README: one small table for each group.
func readmeBlocks(groups []blockGroup) string {
	var tables strings.Builder

	total := 0

	for _, group := range groups {
		total += len(group.builtins)
		tables.WriteString(readmeTable(group))
	}

	return "<details>\n<summary>All " + strconv.Itoa(total) + " building blocks</summary>\n\n" +
		"For the arguments and the results, see [building blocks](docs/building-blocks.md). For workflows that use them, see the [examples](examples). " +
		"The Needs column says what a project must have for the block. An empty cell means neither a repository nor a forge.\n\n" +
		tables.String() + "</details>\n"
}

// readmeTable is the table of one group in the README.
func readmeTable(group blockGroup) string {
	var text strings.Builder

	text.WriteString("**" + group.title + "**\n\n| Block | What it does | Needs |\n|---|---|---|\n")

	for _, builtin := range group.builtins {
		text.WriteString("| `" + builtin.Name + "` | " + cell(builtin.Summary) + " | " + needs(builtin) + " |\n")
	}

	return text.String() + "\n"
}

// pageBlocks is the text of the page of the building blocks: the list of the groups, then each builtin.
func pageBlocks(groups []blockGroup) string {
	var contents, blocks strings.Builder

	for _, group := range groups {
		names := make([]string, 0, len(group.builtins))
		blocks.WriteString("\n## " + group.title + "\n")

		for _, builtin := range group.builtins {
			names = append(names, "[`"+builtin.Name+"`](#"+builtin.Name+")")
			blocks.WriteString("\n" + pageBlock(builtin))
		}

		contents.WriteString("- " + group.title + ": " + strings.Join(names, ", ") + "\n")
	}

	return "## The groups\n\n" + contents.String() + blocks.String()
}

// pageBlock is the part of the page about one builtin.
func pageBlock(builtin step.Builtin) string {
	text := "### " + builtin.Name + "\n\n" + cell(builtin.Doc) + "\n\n```starlark\n" + call(builtin) + "\n```\n" + arguments(builtin.Params)

	if len(builtin.Results) > 0 {
		text += "\nReturns: `" + strings.Join(builtin.Results, "`, `") + "`.\n"
	}

	if need := needs(builtin); need != "" {
		text += "\nNeeds " + need + ".\n"
	}

	return text
}

// arguments is the table of the keywords of a builtin, or "" for a builtin with none.
func arguments(params []workflow.Param) string {
	if len(params) == 0 {
		return ""
	}

	var text strings.Builder

	text.WriteString("\n| Argument | Type | Required | Default | What it is |\n|---|---|---|---|---|\n")

	for _, param := range params {
		text.WriteString(argumentRow(param))
	}

	return text.String()
}

// argumentRow is the row of one keyword.
func argumentRow(param workflow.Param) string {
	required, value := "", ""
	if param.Required {
		required = "Yes"
	}

	if param.Default != "" {
		value = "`" + cell(param.Default) + "`"
	}

	return "| `" + param.Name + "` | " + string(param.Kind) + " | " + required + " | " + value + " | " + cell(param.Doc) + " |\n"
}

// call is the shape of a call of a builtin: the keywords that take a position as bare names, then each other required keyword with its name.
func call(builtin step.Builtin) string {
	var arguments []string

	for _, param := range builtin.Params {
		switch {
		case param.Positional:
			arguments = append(arguments, param.Name)
		case param.Required:
			arguments = append(arguments, param.Name+" = "+param.Name)
		}
	}

	if builtin.Params == nil {
		arguments = []string{"..."}
	}

	return builtin.Name + "(" + strings.Join(arguments, ", ") + ")"
}

// needs says what a project must have for a builtin, or "" for nothing. A forge holds a repository, so a builtin that needs a forge names only the forge.
func needs(builtin step.Builtin) string {
	switch {
	case builtin.NeedsForge:
		return "a forge"
	case builtin.NeedsRepository && builtin.ExemptKeyword != "":
		return "a repository, unless `" + builtin.ExemptKeyword + "` is given"
	case builtin.NeedsRepository:
		return "a repository"
	default:
		return ""
	}
}

// cell makes a text safe for a cell of a Markdown table and for a paragraph: a bar does not end the cell, and an angle bracket is not read as HTML.
func cell(text string) string {
	return strings.NewReplacer("|", `\|`, "<", "&lt;", "\n", " ").Replace(text)
}
