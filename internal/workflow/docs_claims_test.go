package workflow

import (
	"fmt"
	"maps"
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
	docs := KeywordDocs()

	for _, builtin := range Signed() {
		params, _ := Signature(builtin)

		for _, p := range Described(docs, builtin, params) {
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

func TestKeywordDocs_ADocThatSaysAKeywordIsOptionalOrRequiredAgreesWithTheSignature(t *testing.T) {
	t.Parallel()

	optionalWords := regexp.MustCompile(`(?i)\bomit|\bleave|\bleft out|\bNo value|\bdefault|\boptional|\babsent|\bmissing`)
	requiredWords := regexp.MustCompile(`(?i)\brequired\b|\bmandatory|must be given|must give|always needs`)
	required, optional := 0, 0

	eachKeyword(func(builtin string, p Param) {
		switch {
		case p.Members:
			// the member fields of a list keyword are checked by the member test
		case p.Required:
			required++

			assert.Empty(t, optionalWords.FindString(p.Doc), "%s.%s is required, and its doc speaks of leaving it out", builtin, p.Name)
		default:
			optional++

			assert.Empty(t, requiredWords.FindString(p.Doc), "%s.%s may be left out, and its doc calls it required", builtin, p.Name)
		}
	})

	assert.Positive(t, required)
	assert.Positive(t, optional)
}

func TestKeywordDocs_ADocThatSaysAKeywordIsNotEmptyNamesARequiredKeywordWhoseRuleRefusesEmpty(t *testing.T) {
	t.Parallel()

	notEmpty := regexp.MustCompile(`(?i)\b(?:is|be|are) (?:not|never) empty|\b(?:cannot|can not|may not|must not|should not) be empty|non-empty`)
	selector := "Any text that is not empty"
	seen := 0

	eachKeyword(func(builtin string, p Param) {
		if notEmpty.MatchString(strings.ReplaceAll(p.Doc, selector, "")) {
			seen++

			assert.True(t, p.Required && refusesEmpty(p), "%s.%s takes an empty value or may be left out, and its doc says that it is not empty", builtin, p.Name)
		}
	})

	assert.Positive(t, seen)
}

func TestKeywordDocs_AValueSetClaimNamesEachValueOfTheSignatureAndNoOther(t *testing.T) {
	t.Parallel()

	quoted := regexp.MustCompile(`"([^"]+)"`)
	unquotedListed := regexp.MustCompile(`"\s+or\s+[^"\s]|",\s+[^"\s]`)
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

		assert.Empty(t, unquotedListed.FindString(p.Doc), "the doc of %s.%s lists a value with no quotes, and the check cannot read it", builtin, p.Name)
	})

	assert.Positive(t, seen)
}

// acceptedRange scans the integers that the rule of a keyword accepts. bounded is false when the rule accepts every integer up to the limit of the scan.
func acceptedRange(p Param) (low, high int, bounded bool) {
	const limit = 200000

	low, high = limit+1, -3

	for n := -2; n <= limit; n++ {
		if p.Rule(starlark.MakeInt(n)) == nil {
			low, high = min(low, n), max(high, n)
		}
	}

	return low, high, high < limit
}

func TestKeywordDocs_ARangeClaimIsTheRangeThatTheRuleOfTheKeywordAccepts(t *testing.T) {
	t.Parallel()

	claim := regexp.MustCompile(`(?i)\d|at most|at least|or more|or less|\bfrom\b`)
	number := regexp.MustCompile(`\d+`)
	seen := 0

	eachKeyword(func(builtin string, p Param) {
		if p.Kind != KindInt || p.Rule == nil || !claim.MatchString(p.Doc) {
			return
		}

		seen++

		low, high, bounded := acceptedRange(p)
		canonical, allowed := fmt.Sprintf("%d or more", low), []string{strconv.Itoa(low)}

		if bounded {
			canonical, allowed = fmt.Sprintf("from %d to %d", low, high), append(allowed, strconv.Itoa(high))
		}

		if p.Default != "" {
			allowed = append(allowed, p.Default)
		}

		assert.Contains(t, p.Doc, canonical, "the doc of %s.%s does not say %q, the range that its rule accepts", builtin, p.Name, canonical)

		for _, n := range number.FindAllString(p.Doc, -1) {
			assert.Contains(t, allowed, n, "the doc of %s.%s names %s, which is no end of the range %q that its rule accepts", builtin, p.Name, n, canonical)
		}
	})

	assert.Positive(t, seen)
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

// memberClaims reads the fields that the doc of a list of members calls required and optional, and returns the text that no pattern read.
// The fields in struct(...), the field after "required field" and the field after "each member needs" are required. The fields after "optional fields" are optional.
func memberClaims(doc string) (required, optional []string, residual string) {
	patterns := map[string]*regexp.Regexp{
		"struct":   regexp.MustCompile(`struct\(([^)]*)\)`),
		"required": regexp.MustCompile(`required fields? (\w+)`),
		"needs":    regexp.MustCompile(`each member needs (\w+)`),
		"optional": regexp.MustCompile(`optional fields ([\w, ]+)\.`),
	}

	if inner := patterns["struct"].FindStringSubmatch(doc); inner != nil {
		for _, m := range regexp.MustCompile(`(\w+) = `).FindAllStringSubmatch(inner[1], -1) {
			required = append(required, m[1])
		}
	}

	for _, key := range []string{"required", "needs"} {
		for _, m := range patterns[key].FindAllStringSubmatch(doc, -1) {
			required = append(required, m[1])
		}
	}

	for _, m := range patterns["optional"].FindAllStringSubmatch(doc, -1) {
		optional = append(optional, strings.FieldsFunc(strings.ReplaceAll(m[1], " and ", ","), func(r rune) bool { return r == ',' || r == ' ' })...)
	}

	residual = doc
	for _, pattern := range patterns {
		residual = pattern.ReplaceAllString(residual, "")
	}

	return required, optional, residual
}

// checkMembers reads which fields of a member the rule of the keyword requires, and checks the doc of the keyword against that.
func checkMembers(t *testing.T, builtin, keyword string) {
	t.Helper()

	param := keywordOf(t, builtin, keyword)
	all := slices.Sorted(maps.Keys(memberSample()))
	byRule := map[string]bool{}

	require.NoError(t, param.Rule(memberValue(t, all)), "%s.%s refuses a member that holds every field", builtin, keyword)

	for _, f := range all {
		rest := slices.DeleteFunc(slices.Clone(all), func(g string) bool { return g == f })
		byRule[f] = param.Rule(memberValue(t, rest)) != nil
	}

	required, optional, residual := memberClaims(param.Doc)

	for _, f := range all {
		assert.Equal(t, byRule[f], slices.Contains(required, f), "%s.%s: the rule requires the field %s is %v, and the doc calls it required is %v", builtin, keyword, f, byRule[f], !byRule[f])
	}

	for _, f := range optional {
		assert.False(t, byRule[f], "the doc of %s.%s calls %s optional, and the rule requires it", builtin, keyword, f)
	}

	assert.Empty(t, regexp.MustCompile(`(?i)\bomit|\bleave|\bleft out|\boptional|\brequired|\bmay\b|\bneeds?\b`).FindAllString(residual, -1), "the doc of %s.%s has a claim about its fields that the check cannot read", builtin, keyword)
}

func TestKeywordDocs_AMemberFieldClaimMatchesTheFieldsThatTheRuleRequires(t *testing.T) {
	t.Parallel()

	checked := 0

	eachKeyword(func(builtin string, p Param) {
		if p.Members {
			checked++

			checkMembers(t, builtin, p.Name)
		}
	})

	assert.Positive(t, checked)
}

func TestKeywordDocs_AMemberClaimInOtherWordsIsReadOrRefused(t *testing.T) {
	t.Parallel()

	reworded := []string{
		"The list of members. A member may leave out closes.",
		"The list of members. Each member can omit head.",
		"The list of members. The field item is optional.",
		"The list of members. A member must give closes.",
	}

	for _, doc := range reworded {
		_, _, residual := memberClaims(strings.Replace(doc, "struct(", "", 1) + " struct(item = 1)")
		assert.Regexp(t, `(?i)omit|leave|optional|must|may`, residual, doc)
	}
}
