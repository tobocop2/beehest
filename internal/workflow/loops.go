package workflow

import (
	"cmp"

	"go.starlark.net/syntax"

	"github.com/tobocop2/beehest/internal/model"
)

// InLoop reports whether a position is in the body of a for loop or in a comprehension of a pinned file, so that a run can reach it more than once.
// It is true for a file that does not parse, because nothing then shows that the position is outside a loop.
func (s *Sources) InLoop(position syntax.Position) bool {
	file, err := model.StarlarkFileOptions().Parse(position.Filename(), s.data[position.Filename()], 0)
	if err != nil {
		return true
	}

	found := false

	syntax.Walk(file, func(n syntax.Node) bool {
		switch loop := n.(type) {
		case *syntax.ForStmt:
			found = found || holdsPosition(loop.Body[0], loop.Body[len(loop.Body)-1], position)
		case *syntax.Comprehension:
			found = found || holdsPosition(loop, loop, position)
		}

		return true
	})

	return found
}

// holdsPosition reports whether the position is between the start of first and the end of last.
func holdsPosition(first, last syntax.Node, position syntax.Position) bool {
	start, _ := first.Span()
	_, end := last.Span()

	return comparePositions(start, position) <= 0 && comparePositions(position, end) <= 0
}

// comparePositions orders two positions of one file.
func comparePositions(a, b syntax.Position) int {
	return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Col, b.Col))
}
