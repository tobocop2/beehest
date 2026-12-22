package flow

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestStepModule_EveryBuiltinAndEachOfItsKeywordsHasADoc(t *testing.T) {
	t.Parallel()

	seen := 0

	for _, builtin := range StepModule().Builtins {
		seen++

		assert.NotEmpty(t, builtin.Doc, "builtin %s has no doc", builtin.Name)

		for _, param := range builtin.Params {
			assert.NotEmpty(t, param.Doc, "keyword %s.%s has no doc", builtin.Name, param.Name)
		}
	}

	assert.Equal(t, len(stepDefs()), seen)
}

func TestBuiltinDocs_EveryLineIsAnEntryOfABuiltinOfTheModule(t *testing.T) {
	t.Parallel()

	lines := 0

	for _, line := range strings.Split(builtinDocText, "\n") {
		if line != "" {
			lines++
		}
	}

	docs := builtinDocs()
	assert.Len(t, docs, lines)

	names := map[string]bool{}
	for _, def := range stepDefs() {
		names[def.name] = true
	}

	for name := range docs {
		assert.True(t, names[name], "the docs name %s, which is no builtin of the module", name)
	}
}

func TestStepModule_ADefaultBelongsToAnOptionalKeyword(t *testing.T) {
	t.Parallel()

	for _, builtin := range StepModule().Builtins {
		for _, param := range builtin.Params {
			if param.Default == "" {
				continue
			}

			assert.False(t, param.Required, "%s.%s is required and has a default", builtin.Name, param.Name)
		}
	}
}

// runtimeDefaults reads each documented default from the arguments that a call gets when it leaves the keyword out, as the call unpacks them.
func runtimeDefaults(t *testing.T) map[string]string {
	t.Helper()

	named := func(name string) *starlark.Builtin { return starlark.NewBuiltin(name, nil) }
	pair := func(keyword string, value starlark.Value) starlark.Tuple {
		return starlark.Tuple{starlark.String(keyword), value}
	}
	words := func(items ...string) starlark.Value {
		values := make([]starlark.Value, 0, len(items))
		for _, item := range items {
			values = append(values, starlark.String(item))
		}

		return starlark.NewList(values)
	}

	agent, _, err := agentCall(named("agent"), nil, []starlark.Tuple{pair("prompt", starlark.String("p")), pair("model", starlark.String("m"))})
	require.NoError(t, err)

	command, err := commandArgs(named("command"), nil, []starlark.Tuple{pair("run", words("true"))})
	require.NoError(t, err)

	write, err := writeCall(named("write"), nil, []starlark.Tuple{pair("run", words("true"))})
	require.NoError(t, err)

	read, err := earlierReadsCall(named("earlier_reads"), nil, []starlark.Tuple{pair("kind", starlark.String("wait")), pair("name", starlark.String("n"))})
	require.NoError(t, err)

	wait, err := waitArgs(named("wait"), nil, []starlark.Tuple{pair("to", words("alice"))})
	require.NoError(t, err)

	return map[string]string{
		"agent.output_tries":    strconv.Itoa(agent.tries),
		"agent.edits":           starlark.Bool(agent.edits).String(),
		"agent.subagents":       starlark.Bool(agent.subagents).String(),
		"agent.timeout_as_stop": starlark.Bool(agent.timeoutAsStop).String(),
		"command.retries":       strconv.Itoa(command.retries),
		"command.failure":       strconv.Quote(command.failure),
		"earlier_reads.own_run": starlark.Bool(read.own).String(),
		"wait.quorum":           strconv.Itoa(wait.asked.Quorum),
		"write.retries":         strconv.Itoa(write.retries),
	}
}

func TestStepModule_EachDocumentedDefaultIsTheValueTheRuntimeTakesWhenTheCallLeavesTheKeywordOut(t *testing.T) {
	t.Parallel()

	documented := map[string]string{}

	for _, builtin := range StepModule().Builtins {
		for _, param := range builtin.Params {
			if param.Default != "" {
				documented[builtin.Name+"."+param.Name] = param.Default
			}
		}
	}

	assert.Equal(t, runtimeDefaults(t), documented)
}

func TestDocs_EveryTextThatNamesTheRunsOfSpawnNamesTheRunsOfRoundPassToo(t *testing.T) {
	t.Parallel()

	docs := builtinDocs()
	keywordDocs := workflow.KeywordDocs()
	checked := 0

	for _, name := range workflow.Signed() {
		params, _ := workflow.Signature(name)
		texts := []string{docs[name]}
		takesRuns := false

		for _, p := range workflow.Described(keywordDocs, name, params) {
			texts = append(texts, p.Doc)
			takesRuns = takesRuns || p.Name == "runs" || p.Name == "run" || p.Name == "to"
		}

		if !takesRuns {
			continue
		}

		for _, text := range texts {
			if !strings.Contains(text, "spawn") {
				continue
			}

			checked++

			assert.Contains(t, text, "round_pass", "%s names the runs of spawn and not those of round_pass: %s", name, text)
		}
	}

	assert.Positive(t, checked)
}

// returnedFields reads the names that a builtin text lists after "return", joined by commas and "and". An article or a word with no joint ends the list.
func returnedFields(doc string) []string {
	item := regexp.MustCompile(`^([a-z][a-z0-9_]*)(, and | and |, |)`)

	start := regexp.MustCompile(`\b[Rr]eturn `).FindStringIndex(doc)
	if start == nil {
		return nil
	}

	var listed []string

	for rest := doc[start[1]:]; ; {
		found := item.FindStringSubmatch(rest)
		if found == nil || slices.Contains([]string{"a", "an", "the"}, found[1]) {
			return listed
		}

		rest = rest[len(found[0]):]

		if found[2] == "" && rest != "" && !strings.ContainsAny(rest[:1], ".:") {
			return listed
		}

		listed = append(listed, found[1])

		if found[2] == "" {
			return listed
		}
	}
}

// returnProblems compares the fields that a builtin text returns with the result fields of the table. Each name in the list is a field of the table,
// and each field of the table is a word of the text, so a list that leaves a field out must say it elsewhere in the text.
func returnProblems(doc string, fields []string) []string {
	listed := returnedFields(doc)
	if len(listed) == 0 {
		return nil
	}

	var problems []string

	for _, name := range listed {
		if !slices.Contains(fields, name) {
			problems = append(problems, "the text returns "+name+", which is no result field")
		}
	}

	for _, field := range fields {
		if !regexp.MustCompile(`\b` + regexp.QuoteMeta(field) + `\b`).MatchString(doc) {
			problems = append(problems, "the text never names the result field "+field)
		}
	}

	return problems
}

func TestDocs_TheFieldsThatABuiltinTextReturnsAreTheResultFieldsOfTheTable(t *testing.T) {
	t.Parallel()

	docs := builtinDocs()
	checked := 0

	for _, name := range workflow.Results() {
		fields, _ := workflow.ResultFields(name)
		if len(returnedFields(docs[name])) > 0 {
			checked++
		}

		assert.Empty(t, returnProblems(docs[name], fields), "the text of %s: %s", name, docs[name])
	}

	assert.Greater(t, checked, 30)
}

func TestDocs_ATextThatReturnsOtherFieldsThanTheTableIsRefused(t *testing.T) {
	t.Parallel()

	fields := []string{"passed", "head", "host_loss", "step"}

	assert.Equal(t, []string{"passed", "head", "step"}, returnedFields("Run it and return passed, head and step. The gate passes."))
	assert.Equal(t, []string{"value", "timed_out"}, returnedFields("Return value and timed_out, which is true at the deadline."))
	assert.Equal(t, []string{"lines"}, returnedFields("Return lines, and a refusal ends the item."))
	assert.Equal(t, []string{"recorded"}, returnedFields("Record it and return recorded. The run goes on."))
	assert.Equal(t, []string{"state"}, returnedFields("Read it and return state: OPEN or CLOSED."))
	assert.Empty(t, returnedFields("Return the issues that the text closes."))
	assert.Empty(t, returnedFields("It has no list."))

	assert.Empty(t, returnProblems("Run it and return passed, head, host_loss and step.", fields))
	assert.Empty(t, returnProblems("It has no list.", fields), "a text with no list makes no claim")
	assert.Equal(t, []string{"the text never names the result field host_loss"}, returnProblems("Run it and return passed, head and step.", fields))
	assert.Equal(t, []string{"the text returns cost, which is no result field"}, returnProblems("Run it and return passed, head, cost, host_loss and step.", fields))
	assert.Empty(t, returnProblems("Return passed, head and step. A lost host sets host_loss.", fields), "a field that the text names after the list is named")
}

func runStruct(r spawnedRun) starlark.Value {
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{itemName: starlark.String(r.Item), "run": starlark.String(r.Run)})
}

func TestRunSet_ARunThatRoundPassReturnedIsAChildForTheCallSitesOfEachBuiltinThatTakesRuns(t *testing.T) {
	t.Parallel()

	adopted := spawnedRun{Item: "21", Run: "item-21-r1"}
	stranger := spawnedRun{Item: "22", Run: "item-22-r1"}
	s := &script{}
	s.adopt([]spawnedRun{adopted})

	sites := map[string]func(spawnedRun) (spawnedRun, error){
		"gather and first_of": func(r spawnedRun) (spawnedRun, error) {
			refs, err := runRefs(starlark.NewList([]starlark.Value{runStruct(r)}))
			if err != nil {
				return spawnedRun{}, err
			}

			got, err := s.checkChildren(refs)
			if err != nil {
				return spawnedRun{}, err
			}

			return got[0], nil
		},
		"progress and stream": func(r spawnedRun) (spawnedRun, error) {
			got, err := s.childrenOf(starlark.NewList([]starlark.Value{runStruct(r)}), "key")
			if err != nil {
				return spawnedRun{}, err
			}

			return got[0], nil
		},
		"cancel": func(r spawnedRun) (spawnedRun, error) { return s.childRef(runStruct(r)) },
		"send":   func(r spawnedRun) (spawnedRun, error) { return s.destination(runStruct(r), "") },
	}

	for name, site := range sites {
		got, err := site(adopted)
		require.NoError(t, err, name)
		assert.Equal(t, adopted, got, name)

		_, err = site(stranger)
		require.ErrorContains(t, err, "run item-22-r1 is not a child of this run", name)
	}
}
