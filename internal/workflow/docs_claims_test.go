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

// nameClaim is what the doc of a name keyword says about the names that it takes: the length range, the characters, and the reserved prefix.
type nameClaim struct {
	low, high int
	allowed   string
	prefix    string
}

// expandSet lists the characters that a set such as "a-z, 0-9, _, . and -" names.
func expandSet(set string) string {
	var chars strings.Builder

	for _, item := range strings.Split(strings.ReplaceAll(set, " and ", ", "), ", ") {
		if len(item) == 3 && item[1] == '-' {
			for c := item[0]; c <= item[2]; c++ {
				chars.WriteByte(c)
			}

			continue
		}

		chars.WriteString(item)
	}

	return chars.String()
}

// readNameClaim reads the two sentences that describe a name. ok is false when the doc says it in other words.
func readNameClaim(doc string) (claim nameClaim, ok bool) {
	sentence := regexp.MustCompile(`It has (\d+) to (\d+) characters from (.+), and starts with a letter or a digit\. An? \w+ that starts with "([^"]+)" is reserved\.`)

	found := sentence.FindStringSubmatch(doc)
	if found == nil {
		return nameClaim{}, false
	}

	low, lowErr := strconv.Atoi(found[1])
	high, highErr := strconv.Atoi(found[2])

	if lowErr != nil || highErr != nil {
		return nameClaim{}, false
	}

	return nameClaim{low: low, high: high, allowed: expandSet(found[3]), prefix: found[4]}, true
}

// nameProbes lists the names that the claim says the rule takes, and the names that it says the rule refuses.
func nameProbes(c nameClaim) (accepted, refused []string) {
	isLead := func(r rune) bool { return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' }

	for _, r := range c.allowed {
		if isLead(r) {
			accepted = append(accepted, string(r))

			continue
		}

		accepted = append(accepted, "a"+string(r))
		refused = append(refused, string(r)+"a")
	}

	accepted = append(accepted, strings.Repeat("a", c.high), strings.TrimSuffix(c.prefix, c.prefix[len(c.prefix)-1:])+"x")
	refused = append(refused, strings.Repeat("a", c.high+1), c.prefix, c.prefix+"x")

	if c.low == 0 {
		accepted = append(accepted, "")
	} else {
		refused = append(refused, strings.Repeat("a", c.low-1))
	}

	for _, outside := range []string{"A", "!", " ", "/", "~"} {
		if !strings.Contains(c.allowed, outside) {
			refused = append(refused, "a"+outside)
		}
	}

	return accepted, refused
}

// nameProbeFailures runs the probes of the claim against the rule and lists each name that the rule treats other than the claim says.
func nameProbeFailures(rule func(starlark.Value) error, c nameClaim) []string {
	accepted, refused := nameProbes(c)

	var failures []string

	for _, name := range accepted {
		if rule(starlark.String(name)) != nil {
			failures = append(failures, "the rule refuses "+strconv.Quote(name))
		}
	}

	for _, name := range refused {
		if rule(starlark.String(name)) == nil {
			failures = append(failures, "the rule accepts "+strconv.Quote(name))
		}
	}

	return failures
}

// isNameKeyword tells a keyword that takes a name from every other keyword: its rule takes "a", refuses a name of the engine that starts with "beehest." and refuses a name of 65 characters.
func isNameKeyword(p Param) bool {
	rule := p.Rule

	return p.Kind == KindText && rule != nil && rule(starlark.String("a")) == nil && rule(starlark.String("beehest.a")) != nil && rule(starlark.String(strings.Repeat("a", 65))) != nil
}

func TestKeywordDocs_TheKeywordsWhoseRuleTakesANameAreTheFourKeywordsOfTheNameGrammar(t *testing.T) {
	t.Parallel()

	var found []string

	eachKeyword(func(builtin string, p Param) {
		if isNameKeyword(p) {
			found = append(found, builtin+"."+p.Name)
		}
	})

	assert.ElementsMatch(t, []string{"send.topic", "recv.topic", "publish.key", "progress.key"}, found)
	assert.False(t, isNameKeyword(Param{Name: "x", Kind: KindText}), "a keyword with no rule takes no name")
	assert.False(t, isNameKeyword(Param{Name: "x", Kind: KindAny, Rule: eventKeyRule}), "only a text keyword takes a name")
}

func TestKeywordDocs_ANameGrammarClaimIsTheGrammarThatTheRuleOfTheKeywordAccepts(t *testing.T) {
	t.Parallel()

	seen := 0

	eachKeyword(func(builtin string, p Param) {
		if !isNameKeyword(p) && !strings.Contains(p.Doc, "characters from") {
			return
		}

		seen++

		claim, ok := readNameClaim(p.Doc)
		require.True(t, ok, "the doc of %s.%s describes a name in words that the check cannot read", builtin, p.Name)
		assert.Empty(t, nameProbeFailures(p.Rule, claim), "the doc of %s.%s says a name that its rule treats otherwise", builtin, p.Name)
	})

	assert.Positive(t, seen)
}

func TestKeywordDocs_AWrongNameGrammarIsCaughtByTheProbesAndANameClaimInOtherWordsIsRefused(t *testing.T) {
	t.Parallel()

	key := keywordOf(t, "publish", "key")
	claim, ok := readNameClaim(key.Doc)
	require.True(t, ok)
	assert.Empty(t, nameProbeFailures(key.Rule, claim))

	wrong := map[string]nameClaim{
		"a longer name":        {low: claim.low, high: claim.high + 1, allowed: claim.allowed, prefix: claim.prefix},
		"an empty name":        {low: 0, high: claim.high, allowed: claim.allowed, prefix: claim.prefix},
		"a character too many": {low: claim.low, high: claim.high, allowed: claim.allowed + "!", prefix: claim.prefix},
		"another prefix":       {low: claim.low, high: claim.high, allowed: claim.allowed, prefix: "beehex."},
	}

	for name, c := range wrong {
		assert.NotEmpty(t, nameProbeFailures(key.Rule, c), name)
	}

	_, ok = readNameClaim(strings.Replace(key.Doc, `starts with "beehest."`, "does not start with beehest", 1))
	assert.False(t, ok, "a key sentence that says the prefix in other words is not read")

	_, ok = readNameClaim("the key to set.")
	assert.False(t, ok, "a text that holds no sentence of the grammar is not read")
}
