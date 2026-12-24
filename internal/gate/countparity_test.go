package gate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// bothCounts runs one step that copies the report files into its clone. It returns the counts of a build host and of this machine for the same files.
func bothCounts(t *testing.T, files map[string]string) (host, local *TestCount) {
	t.Helper()

	repo, head, tip := stepsRepo(t)
	source := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(source, "r"), 0o750))

	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(source, "r", name), []byte(content), 0o600))
	}

	project := stepList(model.GateSpec{Name: "unit", Command: "cp -R " + source + "/r r", Report: "r/*.xml"})
	log := stepsJob(t, project, repo, head, "main", tip)
	steps := stepMarkerResults(log, project)
	require.Len(t, steps, 1)
	require.Equal(t, StatusPass, steps[0].Status, log)

	return steps[0].Tests, reportCounts(source, "r/*.xml", snapshot{})
}

const (
	open  = `<testsuites><testsuite>`
	shut  = `</testsuite></testsuites>`
	aCase = `<testcase name="a"/>`
)

func TestCounts_ABuildHostCountsWhatThisMachineCounts(t *testing.T) {
	t.Parallel()

	for name, report := range map[string]string{
		"plain":                      open + aCase + `<testcase name="b"></testcase><testcase name="c"><skipped/></testcase>` + shut,
		"a declaration and a space":  "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<testsuites>\n  <testsuite name='s'>\n    <testcase\n      name=\"a\"/>\n  </testsuite>\n</testsuites>\n",
		"cdata in system-out":        open + `<testcase name="a"><system-out><![CDATA[<testcase/> <testcase/> <skipped/> ]] > --]]></system-out></testcase>` + shut,
		"a case in a comment":        `<testsuite><testcase name="a"/><!-- <testcase name="old"/> --></testsuite>`,
		"a skipped attribute only":   `<testsuite tests="3" skipped="2"><testcase name="a"/><testcase name="b"/><testcase name="c"/></testsuite>`,
		"more elements than the sum": `<testsuite tests="5" skipped="1"><testcase><skipped/></testcase><testcase><skipped/></testcase></testsuite>`,
		"nested with attributes":     `<testsuites tests="9"><testsuite tests="0"><testsuite><testcase name="a"/><testcase name="b"><skipped message="x"/></testcase></testsuite></testsuite></testsuites>`,
		"a suite with no case":       `<testsuites><testsuite tests="4" failures="0"/></testsuites>`,
		"a greater-than in a name":   open + `<testcase name="a > b" classname='c>d'/>` + shut,
		"entities and unicode":       open + `<testcase name="a &amp; &#x41; &#10; é →"><system-out>&lt;testcase/&gt;</system-out></testcase>` + shut,
		"a case outside a suite":     `<testsuites><testcase name="lost"/><testsuite><testcase name="a"/></testsuite></testsuites>`,
		"a skipped below the case":   open + `<testcase><properties><skipped/></properties></testcase>` + shut,
		"two skips of one case":      open + `<testcase><skipped/><skipped/></testcase><testcase/>` + shut,
		"a byte order mark":          "\xef\xbb\xbf" + open + aCase + shut,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			host, local := bothCounts(t, map[string]string{"a.xml": report, "b.xml": open + aCase + shut})

			require.NotNil(t, local)
			assert.Equal(t, local, host)
		})
	}
}

func TestCounts_ABuildHostGivesNoCountForAReportThatThisMachineCannotRead(t *testing.T) {
	t.Parallel()

	for name, report := range map[string]string{
		"cut in a tag":             open + aCase + `<testca`,
		"cut after a case":         open + aCase,
		"cut in a comment":         open + aCase + `<!-- ` + shut,
		"cut in cdata":             open + aCase + `<![CDATA[x` + shut,
		"tags that do not match":   `<testsuite><testcase></testsuite></testcase>`,
		"a bare ampersand":         open + `<testcase name="a & b"/>` + shut,
		"an unknown entity":        open + `<testcase>&nbsp;</testcase>` + shut,
		"a control character":      open + "<testcase>\x1b[0m</testcase>" + shut,
		"a zero byte":              open + "<testcase>\x00</testcase>" + shut,
		"bytes that are not utf-8": open + "<testcase>\xff\xfe</testcase>" + shut,
		"an unquoted attribute":    open + `<testcase name=a/>` + shut,
		"a double dash comment":    open + aCase + `<!-- a -- b -->` + shut,
		"not a report":             `<html><testcase/></html>`,
		"no element":               "",
		"a number for no case":     `<testsuite tests="x"/>`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			host, local := bothCounts(t, map[string]string{"a.xml": report, "b.xml": open + aCase + shut})

			assert.Equal(t, local, host)

			if name != "a number for no case" {
				assert.Nil(t, host)
			}
		})
	}
}

// The program of a build host reads less XML than this machine does. It gives no count for a report past what it reads.
func TestCounts_ABuildHostGivesNoCountForAnUnusualReport(t *testing.T) {
	t.Parallel()

	for name, report := range map[string]string{
		"a doctype":                  `<!DOCTYPE testsuites>` + open + aCase + shut,
		"another encoding":           `<?xml version="1.0" encoding="latin1"?>` + open + aCase + shut,
		"another xml version":        `<?xml version="1.1"?>` + open + aCase + shut,
		"xml version two":            `<?xml version="2.0"?>` + open + aCase + shut,
		"a prefixed element":         open + `<x:extra/>` + aCase + shut,
		"a prefixed count":           `<testsuite a:tests="4"><testcase/></testsuite>`,
		"a count given twice":        `<testsuite tests="4" tests="5"><testcase/></testsuite>`,
		"a count of ten digits":      `<testsuites><testsuite tests="1000000000"/><testsuite tests="-999999999"/></testsuites>`,
		"a character xml bars":       open + "<testcase>\ufffe</testcase>" + shut,
		"a reference xml bars":       open + `<testcase name="&#0;"/>` + shut,
		"an end of cdata in text":    open + `<testcase>]]></testcase>` + shut,
		"a second root":              open + aCase + shut + open + aCase + shut,
		"text before the root":       `x` + open + aCase + shut,
		"an empty file among others": "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			host, _ := bothCounts(t, map[string]string{"a.xml": report, "b.xml": open + aCase + shut})

			assert.Nil(t, host)
		})
	}
}

// A shell glob does not match a file whose name starts with a dot, and the glob of this machine does. The count of a build host is then none.
func TestCounts_ABuildHostGivesNoCountWhenItsGlobCannotSeeAReport(t *testing.T) {
	t.Parallel()

	host, local := bothCounts(t, map[string]string{".h.xml": open + aCase + shut, "b.xml": open + aCase + shut})

	assert.Equal(t, &TestCount{Ran: 2}, local)
	assert.Nil(t, host)
}

// A class at the start of a name can match a leading dot on this machine and not in a shell.
func TestCounts_ABuildHostCountsNoGlobThatStartsANameWithAClass(t *testing.T) {
	t.Parallel()

	for _, glob := range []string{"[!a]*.xml", "r/[.h]*.xml"} {
		before, after := countWords(glob, 0)

		assert.Empty(t, before+after, glob)
	}
}
