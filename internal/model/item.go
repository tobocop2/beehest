package model

import (
	"errors"
	"fmt"
	"strings"
)

// Severity ranks a work item from P0 (worst) to P3, or SeverityUnknown.
type Severity string

// The severities of a work item.
const (
	SeverityP0      Severity = "P0"
	SeverityP1      Severity = "P1"
	SeverityP2      Severity = "P2"
	SeverityP3      Severity = "P3"
	SeverityUnknown Severity = "P?"
)

// fieldSeparator splits the columns of Item.Line. A shell reader folds a tab, so the unit separator is used.
const fieldSeparator = "\x1f"

// ErrUnknownSeverity is returned when text names no severity from P0 to P3.
var ErrUnknownSeverity = errors.New("unknown severity")

// Severities lists the severities a person can file, worst first.
func Severities() []Severity {
	return []Severity{SeverityP0, SeverityP1, SeverityP2, SeverityP3}
}

// ParseSeverity returns the severity that text names. P? is not a severity a person can set.
func ParseSeverity(text string) (Severity, error) {
	for _, severity := range Severities() {
		if string(severity) == text {
			return severity, nil
		}
	}

	return "", fmt.Errorf("%w %q: use one of %s", ErrUnknownSeverity, text, joinNames(Severities()))
}

// Item is one open work item.
type Item struct {
	ID       string
	Severity Severity
	Hold     bool
	Parent   string
	Assignee string
	// HeldBy is the assignees that are not the account of the tracker, joined by commas.
	HeldBy string
	Title  string
	// Labels are the tracker labels of the item. A tracker that sends none leaves it empty.
	Labels []string
	// Association is how the author of the item stands to the repository. A tracker with no authors sets AssociationOwner. An empty one counts as foreign.
	Association Association
	// Listed is true when the project lists the author.
	Listed bool
}

// ItemComment is one comment of an item with the text of its body and how its author stands to the repository.
// A tracker with no authors sets AssociationOwner. An empty association counts as foreign. Listed is true when the project lists the author.
type ItemComment struct {
	Text        string
	Association Association
	Listed      bool
	// Engine is true for a comment that beehest wrote. A comment that counts as foreign never has it.
	Engine bool
}

// ItemBranch is the branch of the item with id: the engine names the branch of an item for the item.
func ItemBranch(id string) string { return id }

// Line returns the item as one line of unit-separated columns.
func (i Item) Line() string {
	hold := "0"
	if i.Hold {
		hold = "1"
	}

	return strings.Join([]string{i.ID, string(i.Severity), hold, i.Parent, i.Assignee, i.Title}, fieldSeparator)
}
