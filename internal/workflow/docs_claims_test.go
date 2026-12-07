package workflow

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
)

// eachKeyword calls visit for each keyword of each builtin, with the doc that the registry gives it.
func eachKeyword(visit func(builtin string, p Param)) {
	for _, builtin := range Signed() {
		params, _ := Signature(builtin)

		for _, p := range Described(builtin, params) {
			visit(builtin, p)
		}
	}
}

// keywordOf returns the keyword of a builtin, with its doc.
func keywordOf(t *testing.T, builtin, keyword string) Param {
	t.Helper()

	var found Param

	eachKeyword(func(b string, p Param) {
		if b == builtin && p.Name == keyword {
			found = p
		}
	})

	require.NotEmpty(t, found.Name, "%s has no keyword %s", builtin, keyword)

	return found
}

// refusesEmpty reports whether the rule of the keyword refuses an empty text or an empty list.
func refusesEmpty(p Param) bool {
	empty := starlark.Value(starlark.String(""))
	if p.Kind == KindList {
		empty = starlark.NewList(nil)
	}

	return p.Rule != nil && p.Rule(empty) != nil
}

func TestKeywordDocs_ADocThatSaysARequiredKeywordMayBeLeftOutIsRefused(t *testing.T) {
	t.Parallel()

	leftOut := regexp.MustCompile(`when left out|No value|is the default|The default is|The call uses`)
	seen := 0

	eachKeyword(func(builtin string, p Param) {
		if leftOut.MatchString(p.Doc) {
			seen++

			assert.False(t, p.Required, "%s.%s is required, and its doc says that a call may leave it out", builtin, p.Name)
		}
	})

	assert.Positive(t, seen)
}

func TestKeywordDocs_ADocThatSaysAKeywordIsNotEmptyNamesARequiredKeywordWhoseRuleRefusesEmpty(t *testing.T) {
	t.Parallel()

	notEmpty := regexp.MustCompile(`(?:\. (?:It|The list)|number of the round and) is not empty`)
	seen := 0

	eachKeyword(func(builtin string, p Param) {
		if notEmpty.MatchString(p.Doc) {
			seen++

			assert.True(t, p.Required && refusesEmpty(p), "%s.%s takes an empty value or may be left out, and its doc says that it is not empty", builtin, p.Name)
		}
	})

	assert.Equal(t, 17, seen)
}

func TestKeywordDocs_AValueSetClaimNamesEachValueOfTheSignatureAndNoOther(t *testing.T) {
	t.Parallel()

	quoted := regexp.MustCompile(`"([^"]+)"`)
	seen := 0

	eachKeyword(func(builtin string, p Param) {
		if p.Values == nil {
			return
		}

		seen++

		named := []string{}

		for _, m := range quoted.FindAllStringSubmatch(p.Doc, -1) {
			named = append(named, m[1])

			assert.Contains(t, p.Values, m[1], "the doc of %s.%s names the value %q, which the signature lacks", builtin, p.Name, m[1])
		}

		for _, v := range p.Values {
			assert.Contains(t, named, v, "the doc of %s.%s does not name the value %q of its signature", builtin, p.Name, v)
		}
	})

	assert.Positive(t, seen)
}

// numbersOf reads the integers that the first match of the pattern holds.
func numbersOf(pattern *regexp.Regexp, doc string) []int {
	var numbers []int

	for _, text := range pattern.FindStringSubmatch(doc) {
		if n, err := strconv.Atoi(text); err == nil {
			numbers = append(numbers, n)
		}
	}

	return numbers
}

func TestKeywordDocs_ARangeClaimIsTheRangeThatTheRuleOfTheKeywordAccepts(t *testing.T) {
	t.Parallel()

	between := regexp.MustCompile(`from (\d+) to (\d+)`)
	atLeast := regexp.MustCompile(`(\d+) or more`)
	seen := 0

	eachKeyword(func(builtin string, p Param) {
		if p.Kind != KindInt || p.Rule == nil {
			return
		}

		accepts := func(n int) bool { return p.Rule(starlark.MakeInt(n)) == nil }

		if ends := numbersOf(between, p.Doc); len(ends) == 2 {
			seen++

			assert.True(t, accepts(ends[0]) && accepts(ends[1]), "%s.%s refuses an end of the range %v that its doc names", builtin, p.Name, ends)
			assert.False(t, accepts(ends[0]-1) || accepts(ends[1]+1), "%s.%s takes a value outside the range %v that its doc names", builtin, p.Name, ends)
		}

		if least := numbersOf(atLeast, p.Doc); len(least) == 1 {
			seen++

			assert.True(t, accepts(least[0]), "%s.%s refuses %d, and its doc says %d or more", builtin, p.Name, least[0], least[0])
			assert.False(t, accepts(least[0]-1), "%s.%s takes %d, and its doc says %d or more", builtin, p.Name, least[0]-1, least[0])
		}
	})

	assert.Equal(t, 5, seen, "output_tries, max_context_percent, and the retries of command, write and spawn")
}

// memberSample is a valid value for each field of a member of a list of pull requests.
func memberSample() map[string]starlark.Value {
	return map[string]starlark.Value{
		"item": starlark.String("21"), "head": starlark.String("abc"), "closes": starlark.NewList(nil),
		"kept": starlark.NewList(nil), "closing": starlark.NewList(nil), "own_draft": starlark.MakeInt(1),
	}
}

// memberValue makes the list of one member that holds the named fields of memberSample.
func memberValue(t *testing.T, fields []string) starlark.Value {
	t.Helper()

	sample := memberSample()
	dict := starlark.StringDict{}

	for _, f := range fields {
		value, known := sample[f]
		require.True(t, known, "no sample value for the member field %s", f)

		dict[f] = value
	}

	return starlark.NewList([]starlark.Value{starlarkstruct.FromStringDict(starlarkstruct.Default, dict)})
}

// memberFields reads the fields that the doc of a list of members calls required and optional.
// The fields in struct(...) and the field after "required field" are required, and the fields after "optional fields" are optional.
func memberFields(doc string) (required, optional []string) {
	structFields := regexp.MustCompile(`struct\(([^)]*)\)`)
	fieldName := regexp.MustCompile(`(\w+) = `)
	requiredField := regexp.MustCompile(`required field (\w+)`)
	optionalFields := regexp.MustCompile(`optional fields ([\w, ]+)\.`)

	for _, m := range fieldName.FindAllStringSubmatch(structFields.FindStringSubmatch(doc)[1], -1) {
		required = append(required, m[1])
	}

	if m := requiredField.FindStringSubmatch(doc); m != nil {
		required = append(required, m[1])
	}

	if m := optionalFields.FindStringSubmatch(doc); m != nil {
		optional = strings.FieldsFunc(strings.ReplaceAll(m[1], " and ", ","), func(r rune) bool { return r == ',' || r == ' ' })
	}

	return required, optional
}

// checkMembers checks the member fields that the doc of a keyword calls required and optional against the rule of the keyword, and returns how many fields it checked.
func checkMembers(t *testing.T, builtin, keyword string) int {
	t.Helper()

	param := keywordOf(t, builtin, keyword)
	required, optional := memberFields(param.Doc)
	all := slices.Concat(required, optional)

	require.NoError(t, param.Rule(memberValue(t, all)), "%s.%s refuses a member with every field that its doc names", builtin, keyword)

	for _, f := range required {
		rest := slices.DeleteFunc(slices.Clone(all), func(g string) bool { return g == f })

		require.Error(t, param.Rule(memberValue(t, rest)), "the doc of %s.%s calls %s required, and a member without it is taken", builtin, keyword, f)
	}

	for _, f := range optional {
		rest := slices.DeleteFunc(slices.Clone(all), func(g string) bool { return g == f })

		require.NoError(t, param.Rule(memberValue(t, rest)), "the doc of %s.%s calls %s optional, and a member without it is refused", builtin, keyword, f)
	}

	return len(all)
}

func TestKeywordDocs_AMemberFieldClaimMatchesTheFieldsThatTheRuleRequires(t *testing.T) {
	t.Parallel()

	seen := checkMembers(t, mergeName, "members") + checkMembers(t, handOffName, "prs")

	assert.Equal(t, 9, seen, "item, head, closes, kept, closing and own_draft of merge, and item, head and closes of hand_off")
}
