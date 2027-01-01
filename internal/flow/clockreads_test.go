package flow

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The reasons that a read of the machine clock cannot put the time of the machine into the text of a dry run.
const (
	readsRunClock = "it is the clock of the run"
	readsRealWait = "it measures a wait in real time and records no reading"
	readsClaim    = "it measures the age of a claim, and no step of an item run records it"
	readsEngine   = "it belongs to the engine or to a client, and no step of an item run records it"
	readsNotInDry = "a dry run does not reach it"
	readsWaitEnd  = "it is the end of a wait, which no dry run prints"
)

// reviewedClockReads lists every read of the machine clock in the program files of the package, with its count and the reason that no dry run prints it.
// A step that records a time takes it from script.reading. Add a place here only with a reason.
func reviewedClockReads() map[string]string {
	return map[string]string{
		"runclock.go script.reading Clock.reading x1": readsRunClock,
		"runclock.go script.due Clock.reading x1":     readsRunClock,

		"leftjob.go Engine.past Clock.reading x1": readsWaitEnd,

		"agentslot.go Engine.waitForItem time.Now x1":   readsRealWait,
		"agentslot.go Engine.waitForItem time.Since x1": readsRealWait,

		"stream.go Engine.streamWait Clock.reading x1": readsRealWait,
		"swarm.go Engine.gatherOnce Clock.reading x1":  readsRealWait,
		"take.go Engine.inboxBeat Clock.reading x1":    readsRealWait,
		"take.go Engine.lookInbox Clock.reading x1":    readsRealWait,
		"take.go Engine.untilWake Clock.reading x1":    readsRealWait,

		"durablewait.go Engine.sleep Clock.reading x2":     readsWaitEnd,
		"durablewait.go Engine.waitUntil Clock.reading x1": readsRealWait,
		"durablewait.go Engine.waitUntil time.Now x1":      readsRealWait,
		"durablewait.go Engine.waitUntil time.Since x1":    readsRealWait,

		"beat.go Engine.awaitClaim Clock.now x1":    readsClaim,
		"beat.go Engine.trust Clock.ageWall x1":     readsClaim,
		"beat.go claimHold.age Clock.ageWall x1":    readsClaim,
		"beat.go claimHold.woke Clock.now x1":       readsClaim,
		"item.go Engine.firstRenewal Clock.age x2":  readsClaim,
		"beat.go Engine.beatClaims Clock.now x1":    readsClaim,
		"beat.go Engine.beatClaims Clock.wall x1":   readsClaim,
		"beat.go Engine.verify Clock.now x1":        readsClaim,
		"beat.go Engine.verify Clock.wall x1":       readsClaim,
		"beat.go Engine.waitOrStop Clock.now x2":    readsClaim,
		"item.go Engine.take Clock.now x1":          readsClaim,
		"item.go Engine.firstRenewal Clock.now x2":  readsClaim,
		"item.go Engine.firstRenewal Clock.wall x1": readsClaim,
		"item.go Engine.trustClaim Clock.now x1":    readsClaim,
		"item.go Engine.trustClaim Clock.wall x1":   readsClaim,

		"adaptive.go Engine.signalLimit Clock.wall x1":          readsEngine,
		"capstop.go Engine.weekSpend Clock.wall x1":             readsEngine,
		"endnotice.go Engine.recordNotice Clock.wall x1":        readsEngine,
		"endnotice.go Engine.sendNotices Clock.wall x1":         readsEngine,
		"engine.go Engine.oldRuns Clock.wall x1":                readsEngine,
		"engine.go openFolder time.Now x1":                      readsEngine,
		"enginelock.go engineLock.askSoon time.Now x1":          readsEngine,
		"enginelock.go engineLock.askSoon time.Since x1":        readsEngine,
		"enginelock.go engineLock.watch time.Now x2":            readsEngine,
		"enginelock.go engineLock.watch time.Since x1":          readsEngine,
		"join.go engineWatch.check time.Now x1":                 readsEngine,
		"join.go engineWatch.check time.Since x1":               readsEngine,
		"lost.go Engine.markStart Clock.wall x1":                readsEngine,
		"phase.go Engine.judgePhase Clock.wall x1":              readsEngine,
		"postgres.go waitForTurn time.Now x2":                   readsEngine,
		"progress.go script.traced time.Now x1":                 readsEngine,
		"progress.go script.traced time.Since x1":               readsEngine,
		"resumehere.go Client.requireNoLiveHolder Clock.now x1": readsEngine,
		"spendrow.go Engine.startSpend Clock.wall x1":           readsEngine,
		"status.go Client.addStartWait time.Now x1":             readsEngine,
		"steps.go Client.runView time.Now x1":                   readsEngine,

		"ask.go Engine.remindDue Clock.reading x1":          readsNotInDry,
		"ask.go Engine.reminderWindow Clock.reading x1":     readsNotInDry,
		"ask.go script.collectReminding Clock.reading x1":   readsNotInDry,
		"ask.go script.hear Clock.reading x1":               readsNotInDry,
		"ask.go script.waitID time.Now x1":                  readsNotInDry,
		"lease.go Engine.holderGate Clock.reading x1":       readsNotInDry,
		"lease.go script.waitForHolder Clock.reading x1":    readsNotInDry,
		"limitwait.go script.limitRecordOf Clock.wall x1":   readsNotInDry,
		"loginstep.go script.waitForReset Clock.wall x1":    readsNotInDry,
		"lostjob.go Engine.holdLost Clock.reading x1":       readsNotInDry,
		"lostjob.go Engine.lookLost Clock.reading x1":       readsNotInDry,
		"lostjob.go script.answerThenRead Clock.reading x1": readsNotInDry,
		"waitforge.go Engine.pollGap Clock.reading x1":      readsNotInDry,
		"waitforge.go Engine.readForge Clock.reading x1":    readsNotInDry,
	}
}

// clockReadOf names the read of the machine clock that a selector is, with or without a call, or returns the empty text.
func clockReadOf(sel *ast.SelectorExpr, held map[string]bool) string {
	switch sel.Sel.Name {
	case "Now", "Since", "Until":
		if isPackageTime(sel.X) {
			return "time." + sel.Sel.Name
		}
	case "now", "wall", "reading", "age", "ageWall":
		if isEngineClock(sel.X, held) {
			return "Clock." + sel.Sel.Name
		}
	}

	return ""
}

// isEngineClock reports whether the expression is the Clock field of the collaborators, a variable named clock, or a name that holds it.
func isEngineClock(expr ast.Expr, held map[string]bool) bool {
	switch x := expr.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name == "Clock"
	case *ast.Ident:
		return x.Name == "clock" || held[x.Name]
	}

	return false
}

// clockNames returns the names that hold the clock in the declaration: a receiver or parameter of the type clock, and a variable that is set from the Clock field or from such a name.
func clockNames(decl ast.Decl) map[string]bool {
	held := map[string]bool{}

	ast.Inspect(decl, func(n ast.Node) bool {
		noteClockNames(held, n)

		return true
	})

	return held
}

// noteClockNames adds to held the names that the node makes hold the clock.
func noteClockNames(held map[string]bool, n ast.Node) {
	switch x := n.(type) {
	case *ast.Field:
		if kind, ok := x.Type.(*ast.Ident); ok && kind.Name == "clock" {
			for _, name := range x.Names {
				held[name.Name] = true
			}
		}
	case *ast.ValueSpec:
		for i, value := range x.Values {
			noteClockValue(held, x.Names[i], value)
		}
	case *ast.AssignStmt:
		for i, value := range x.Rhs {
			noteClockValue(held, x.Lhs[i], value)
		}
	}
}

// noteClockValue adds the target to held when it is a name and the value is the clock.
func noteClockValue(held map[string]bool, target, value ast.Expr) {
	if name, ok := target.(*ast.Ident); ok && isEngineClock(value, held) {
		held[name.Name] = true
	}
}

// clockReads lists the reads of the machine clock in the program files of the tree: file, function, read and count. The methods of the type clock are the clock itself.
func clockReads(tree fs.FS) ([]string, error) {
	names, err := fs.Glob(tree, "*.go")
	if err != nil {
		return nil, fmt.Errorf("list the program files: %w", err)
	}

	reads := map[string]int{}

	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}

		src, err := fs.ReadFile(tree, name)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}

		file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}

		for _, decl := range file.Decls {
			tallyClockReads(reads, name, decl)
		}
	}

	var lines []string
	for place, n := range reads {
		lines = append(lines, fmt.Sprintf("%s x%d", place, n))
	}

	slices.Sort(lines)

	return lines, nil
}

// tallyClockReads adds the reads of the machine clock in one declaration of the file to reads.
func tallyClockReads(reads map[string]int, file string, decl ast.Decl) {
	function := "(no function)"

	if fn, ok := decl.(*ast.FuncDecl); ok {
		function = functionName(fn)
	}

	if strings.HasPrefix(function, "clock.") {
		return
	}

	held := clockNames(decl)

	ast.Inspect(decl, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if read := clockReadOf(sel, held); read != "" {
				reads[file+" "+function+" "+read]++
			}
		}

		return true
	})
}

func TestClockReads_EveryReadOfTheMachineClockIsOnTheReviewedList(t *testing.T) {
	t.Parallel()

	found, err := clockReads(os.DirFS("."))
	require.NoError(t, err)

	assert.Equal(t, slices.Sorted(maps.Keys(reviewedClockReads())), found,
		"a read of the machine clock is new or gone. A step that records a time takes it from script.reading, so a dry run prints the same text each time. Change reviewedClockReads only for a read that no dry run prints")
}

func TestClockReads_FindsEachFormInItsFunctionAndSkipsTheClockItselfAndTheTests(t *testing.T) {
	t.Parallel()

	tree := fstest.MapFS{
		"a.go": {Data: []byte(`package flow

var start = time.Now

func (e *Engine) a() { _ = e.deps.Clock.wall(); _ = e.deps.Clock.wall(); _ = e.deps.Clock.now() }

func (s *script) b() { clock := s.e.deps.Clock; _ = clock.reading(); _ = s.reading() }

func (s *script) d() { k := s.e.deps.Clock; j := k; _ = k.now(); _ = j.wall() }

func e(clk clock, row claimHold) { _ = clk.now(); _ = clk.ageWall(x, y); _ = row.age(clk) }

func f(d deps) { var k = d.Clock; _ = k.now(); _ = clock.wall() }

func c() { _ = time.Since(x); _ = time.Until(x); _ = time.Unix(1, 0) }

func (c clock) now() time.Time { return time.Now() }
`)},
		"a_test.go": {Data: []byte("package flow\n\nfunc d() { _ = time.Now() }\n")},
	}

	got, err := clockReads(tree)

	require.NoError(t, err)
	assert.Equal(t, []string{
		"a.go (no function) time.Now x1",
		"a.go Engine.a Clock.now x1",
		"a.go Engine.a Clock.wall x2",
		"a.go c time.Since x1",
		"a.go c time.Until x1",
		"a.go e Clock.ageWall x1",
		"a.go e Clock.now x1",
		"a.go f Clock.now x1",
		"a.go f Clock.wall x1",
		"a.go script.b Clock.reading x1",
		"a.go script.d Clock.now x1",
		"a.go script.d Clock.wall x1",
	}, got)
}

func TestClockReads_AFileThatDoesNotParseIsAnError(t *testing.T) {
	t.Parallel()

	_, err := clockReads(fstest.MapFS{"a.go": {Data: []byte("package flow\n\nfunc {\n")}})

	require.ErrorContains(t, err, "parse a.go")
}
