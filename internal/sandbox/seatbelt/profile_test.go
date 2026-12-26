package seatbelt_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/seatbelt"
)

func TestProfile_DeniesByDefaultAndOpensNoNetworkWithoutAPort(t *testing.T) {
	t.Parallel()

	text, defines := seatbelt.Profile(sandbox.Plan{}, 0)

	assert.Contains(t, text, "(deny default)")
	assert.NotContains(t, text, "network", "a plan with no network allows no network operation")
	assert.NotContains(t, text, "unix", "no rule grants a unix socket")
	assert.NotContains(t, strings.Join(defines, " "), "PORT")
}

func TestProfile_ACommandReadsTheArgumentsAndTheEnvironmentOfItselfOnly(t *testing.T) {
	t.Parallel()

	text, _ := seatbelt.Profile(sandbox.Plan{}, 0)

	assert.Contains(t, text, "(allow sysctl-read)\n(deny sysctl-read (sysctl-name-prefix \"kern.procargs\"))\n", "the last rule that matches decides, so the denial follows")
	assert.Contains(t, text, "(deny process-info*)\n(allow process-info* (target self))\n")
	assert.Equal(t, 3, strings.Count(text, "sysctl-read")+strings.Count(text, "(allow process-info*"), "no later rule opens them again")
}

func TestProfile_ACommandSignalsTheProcessesOfItsOwnSandboxOnly(t *testing.T) {
	t.Parallel()

	text, _ := seatbelt.Profile(sandbox.Plan{}, 0)

	assert.Contains(t, text, "(allow signal (target same-sandbox))\n")
	assert.Equal(t, 1, strings.Count(text, "(allow signal"), "no other rule opens more")
}

func TestProfile_ALookupOfASystemServiceNamesTheService(t *testing.T) {
	t.Parallel()

	text, _ := seatbelt.Profile(sandbox.Plan{}, 0)

	assert.NotRegexp(t, `\(allow mach-lookup\s*\)`, text, "a bare mach-lookup rule reaches every service, launchd included")
	assert.Contains(t, text, `(global-name "com.apple.system.opendirectoryd.libinfo")`)
}

// The profile of a Keychain plan is the plain profile plus two lines and one -D argument: the lookup of securityd and the read of the login keychain. A rule
// that opens more (the network, a folder) is a third line, and this test fails on it.
func TestProfile_AKeychainPlanIsThePlainPlanPlusTheLookupOfSecurityDAndTheReadOfTheLoginKeychain(t *testing.T) {
	t.Setenv("HOME", "/beehest-no-such-home")

	plan := sandbox.Plan{Read: []string{"/r"}, Write: []string{"/w"}, Network: true, DenyRead: []string{"/d/*"}}
	plain, plainDefines := seatbelt.Profile(plan, 4321)

	plan.Keychain = true
	text, defines := seatbelt.Profile(plan, 4321)

	lookup := `(allow mach-lookup (global-name "com.apple.SecurityServer"))` + "\n"
	file := `(allow file-read* (literal (param "KEYCHAIN")))` + "\n"

	assert.NotContains(t, plain, "com.apple.SecurityServer", "a plan without Keychain keeps the service closed")
	assert.NotContains(t, plain, "KEYCHAIN")
	assert.Equal(t, plain, strings.Replace(strings.Replace(text, lookup, "", 1), file, "", 1), "no line but the two")
	assert.Equal(t, 1, strings.Count(text, lookup))
	assert.Equal(t, 1, strings.Count(text, file))
	key := slices.Index(defines, "KEYCHAIN=/beehest-no-such-home/Library/Keychains/login.keychain-db")
	require.GreaterOrEqual(t, key, 0, "the file of the login keychain is one argument")
	assert.Equal(t, plainDefines, slices.Delete(slices.Clone(defines), key, key+1), "the other arguments keep their order")
	assert.Less(t, key, slices.Index(defines, "PORT=4321"), "the allow rule comes before the proxy rule and the denials, as its argument does")
	assert.Less(t, key, slices.IndexFunc(defines, func(d string) bool { return strings.HasPrefix(d, "D0=") }), "an allow rule never follows a denial, so a deny pattern still closes the file")
	assert.Less(t, strings.Index(text, file), strings.Index(text, "(deny file-read*"), "the deny rules come last, so a pattern still closes the file")
	assert.NotContains(t, text, "Keychains", "the path stays out of the text")
}

func TestProfile_AKeychainPlanWithNoHomeFolderOpensTheLookupOnly(t *testing.T) {
	t.Setenv("HOME", "")

	plain, _ := seatbelt.Profile(sandbox.Plan{}, 0)
	text, defines := seatbelt.Profile(sandbox.Plan{Keychain: true}, 0)

	assert.NotContains(t, plain, "SecurityServer")
	assert.NotContains(t, text, "KEYCHAIN", "with no home folder the file stays closed")
	assert.Equal(t, 1, strings.Count(text, "com.apple.SecurityServer"))
	assert.NotContains(t, strings.Join(defines, " "), "KEYCHAIN")
}

func TestProfile_APortOpensTheProxyPortOnLocalhostOnly(t *testing.T) {
	t.Parallel()

	text, defines := seatbelt.Profile(sandbox.Plan{Network: true}, 4321)

	assert.Contains(t, text, `(allow network-outbound (remote ip (string-append "localhost:" (param "PORT"))))`)
	assert.Contains(t, defines, "PORT=4321")
	assert.Equal(t, 1, strings.Count(text, "network"), "one network rule")
}

func TestProfile_APlanWithLoopbackPortsAllowsBindInboundAndConnectOnThosePortsOnly(t *testing.T) {
	t.Parallel()

	text, defines := seatbelt.Profile(sandbox.Plan{Loopback: []int{4101, 4102}, Listen: 4103}, 0)

	for _, name := range []string{"L0", "L1", "LISTEN"} {
		assert.Contains(t, text, `(allow network-outbound (remote ip (string-append "localhost:" (param "`+name+`"))))`)
	}

	listen := `(string-append "localhost:" (param "LISTEN"))`
	assert.Contains(t, text, "(allow network-bind (local ip "+listen+"))")
	assert.Contains(t, text, "(allow network-inbound (local ip "+listen+"))")
	assert.Equal(t, 1, strings.Count(text, "network-bind"), "only the port that the command listens on is bound")
	assert.Equal(t, 1, strings.Count(text, "network-inbound"), "and takes connections")

	assert.Contains(t, defines, "L0=4101")
	assert.Contains(t, defines, "L1=4102")
	assert.Contains(t, defines, "LISTEN=4103")
	assert.Equal(t, 5, strings.Count(text, "network"), "one connect rule for each loopback port, three rules for the port of the listener, and no other network rule")
	assert.NotContains(t, text, "localhost:*")

	connect, _ := seatbelt.Profile(sandbox.Plan{Loopback: []int{4101}}, 0)
	assert.Equal(t, 1, strings.Count(connect, "network"), "a plan with no port to listen on has the connect rule only")

	plain, _ := seatbelt.Profile(sandbox.Plan{}, 0)
	assert.NotContains(t, plain, "network", "a plan with no loopback port has no network rule")
}

func TestProfile_APathNeverEntersTheTextOfTheProfile(t *testing.T) {
	t.Parallel()

	hostile := "/tmp/x\")) (allow default) (allow file-write* (subpath \"/\n"
	text, defines := seatbelt.Profile(sandbox.Plan{Read: []string{hostile}, Write: []string{hostile + "w"}}, 0)

	assert.NotContains(t, text, "allow default")
	assert.NotContains(t, text, "/tmp/x")
	assert.Contains(t, defines, "R"+indexOf(t, defines, hostile)+"="+hostile)
	assert.Contains(t, text, `(allow file-read* file-write* (subpath (param "W0")))`)
}

// indexOf returns the number in the name of the read parameter that holds value.
func indexOf(t *testing.T, defines []string, value string) string {
	t.Helper()

	for _, define := range defines {
		if name, got, _ := strings.Cut(define, "="); got == value {
			return strings.TrimPrefix(name, "R")
		}
	}

	require.Fail(t, "no parameter holds the path")

	return ""
}

// The plan names what the command reads: the profile adds the frameworks of macOS that every program loads, and no folder such as /opt or /etc that can
// hold what a project denies.
func TestProfile_ReadsOnlyThePlanAndTheFrameworksOfMacOS(t *testing.T) {
	t.Parallel()

	_, defines := seatbelt.Profile(sandbox.Plan{Read: []string{"/c"}}, 0)

	assert.Equal(t, []string{"/System", "/Library/Apple", "/private/var/db/dyld", "/private/var/db/timezone", "/private/var/select", "/c"}, readsOf(defines))
}

func TestProfile_AFileIsAllowedByItselfAndAFolderWithWhatLiesBelowIt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	text, _ := seatbelt.Profile(sandbox.Plan{Read: []string{file, dir, filepath.Join(dir, "missing")}}, 0)

	assert.Contains(t, text, `(literal (param "R`)
	assert.Contains(t, text, `(subpath (param "R`)
	assert.Equal(t, 1, strings.Count(text, "(literal (param"), "only the file is a literal")
}

func TestProfile_ASymbolicLinkIsFollowedBecauseSeatbeltComparesTheRealPath(t *testing.T) {
	t.Parallel()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(dir, link))

	_, defines := seatbelt.Profile(sandbox.Plan{Read: []string{link}, Write: []string{link, filepath.Join(link, "absent")}}, 0)

	assert.Contains(t, readsOf(defines), dir)
	assert.NotContains(t, defines, "W0="+dir, "the last name of a write path is never followed")
	assert.Contains(t, defines, "W0="+link)
	assert.Contains(t, defines, "W1="+filepath.Join(dir, "absent"), "the folder that holds a write path is followed")
}

// readsOf returns the paths of the read rules among the -D arguments of a profile.
func readsOf(defines []string) []string {
	var reads []string

	for _, define := range defines {
		if name, value, _ := strings.Cut(define, "="); strings.HasPrefix(name, "R") {
			reads = append(reads, value)
		}
	}

	return reads
}

func TestProfile_ADeveloperFolderAddsNoPreferenceReadAndNoPathToTheText(t *testing.T) {
	t.Parallel()

	with, _ := seatbelt.Profile(sandbox.Plan{Developer: "/d"}, 0)
	without, _ := seatbelt.Profile(sandbox.Plan{}, 0)

	assert.Equal(t, without, with, "the developer folder changes the read list of the plan and no rule of the profile")
	assert.NotContains(t, with, "user-preference-read")
}

func TestProfile_AFileThatMatchesADenyPatternIsDeniedForReadAndWriteAfterTheAllowRules(t *testing.T) {
	t.Parallel()

	text, _ := seatbelt.Profile(sandbox.Plan{Read: []string{"/w"}, Write: []string{"/w"}, Network: true, DenyRead: []string{"/w/.env*", "/w/**/.env*"}}, 4321)

	assert.Contains(t, text, `(deny file-read* file-write* (regex (param "D0")))`)
	assert.Contains(t, text, `(deny file-read* file-write* (regex (param "D1")))`)
	assert.Greater(t, strings.Index(text, `(deny file-read*`), strings.LastIndex(text, "(allow "), "the last matching rule decides, so every deny rule follows every allow rule")
}

func TestProfile_ANoPatternPlanHasNoDenyRule(t *testing.T) {
	t.Parallel()

	text, defines := seatbelt.Profile(sandbox.Plan{Read: []string{"/w"}}, 0)

	assert.NotContains(t, text, "(deny file-read*")
	assert.Empty(t, deniesOf(defines))
}

func TestProfile_TheDenyPatternsAreParametersAndLeaveNoPathInTheText(t *testing.T) {
	t.Parallel()

	hostile := "/tmp/x\")) (allow default) (allow file-write* (subpath \"/\n/**/.env*"
	text, defines := seatbelt.Profile(sandbox.Plan{DenyRead: []string{hostile}}, 0)

	assert.NotContains(t, text, "allow default")
	assert.NotContains(t, text, "/tmp/x")
	require.Len(t, deniesOf(defines), 1)
	assert.Contains(t, deniesOf(defines)[0], "allow default", "the pattern travels in the parameter, where it is data")
}

func TestProfile_AGlobBecomesARegexThatMatchesTheNamesAtEveryDepth(t *testing.T) {
	t.Parallel()

	_, defines := seatbelt.Profile(sandbox.Plan{DenyRead: []string{"/w/.env*", "/w/**/.env*", "/w/exact.txt"}}, 0)
	require.Len(t, deniesOf(defines), 3)

	cases := []struct {
		path string
		want bool
	}{
		{"/w/.env", true},
		{"/w/.env.local", true},
		{"/w/.envrc", true},
		{"/w/.environment", true},
		{"/w/a/b/.env", true},
		{"/w/a/.env.example", true},
		{"/w/.ENV", true},
		{"/w/a/.Env.Local", true},
		{"/w/env", false},
		{"/w/my.env", false},
		{"/w/a/my.env", false},
		{"/W/.env", false},
		{"/w/.env/inner", false},
		{"/other/.env", false},
		{"/wx/.env", false},
	}

	top, deep := regexp.MustCompile(deniesOf(defines)[0]), regexp.MustCompile(deniesOf(defines)[1])

	for _, c := range cases {
		assert.Equal(t, c.want, deep.MatchString(c.path), "the pattern of every depth on %s", c.path)

		if !strings.Contains(strings.TrimPrefix(c.path, "/w/"), "/") {
			assert.Equal(t, c.want, top.MatchString(c.path), "the top level pattern on %s", c.path)
		} else {
			assert.False(t, top.MatchString(c.path), "the top level pattern reaches no folder below %s", c.path)
		}
	}

	exact := regexp.MustCompile(deniesOf(defines)[2])
	assert.True(t, exact.MatchString("/w/exact.txt"))
	assert.True(t, exact.MatchString("/w/EXACT.TXT"), "the letters of the name match in either case")
	assert.False(t, exact.MatchString("/w/exactXtxt"), "a dot of the pattern is a dot")
}

func TestProfile_AFolderOfAPatternThatIsALinkIsFollowedBecauseSeatbeltComparesTheRealPath(t *testing.T) {
	t.Parallel()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	link := filepath.Join(elsewhere, "link")
	require.NoError(t, os.Symlink(dir, link))

	_, defines := seatbelt.Profile(sandbox.Plan{DenyRead: []string{link + "/**/.env*"}}, 0)
	require.Len(t, deniesOf(defines), 1)

	denied := regexp.MustCompile(deniesOf(defines)[0])
	assert.True(t, denied.MatchString(dir+"/a/.env"), "the real path of the folder is denied")
	assert.False(t, denied.MatchString(link+"/a/.env"), "the path through the link is not a real path")
}

func TestProfile_AGlobCharacterInTheFolderOfAPatternIsPartOfItsName(t *testing.T) {
	t.Parallel()

	cases := []struct {
		folder, same, other string
	}{
		{"/w/proj[1]", "/w/proj[1]/a/.env", "/w/proj1/a/.env"},
		{"/w/proj{a,b}", "/w/proj{a,b}/a/.env", "/w/proja/a/.env"},
		{"/w/proj*x", "/w/proj*x/a/.env", "/w/projAx/a/.env"},
		{"/w/proj?x", "/w/proj?x/a/.env", "/w/projAx/a/.env"},
		{`/w/proj\x`, `/w/proj\x/a/.env`, "/w/projx/a/.env"},
	}

	for _, c := range cases {
		_, defines := seatbelt.Profile(sandbox.Plan{DenyRead: []string{sandbox.QuoteGlob(c.folder) + "/**/.env*"}}, 0)
		require.Len(t, deniesOf(defines), 1)

		denied := regexp.MustCompile(deniesOf(defines)[0])
		assert.True(t, denied.MatchString(c.same), "the folder %s is denied", c.folder)
		assert.False(t, denied.MatchString(c.other), "the folder %s is not a pattern", c.folder)
	}
}

func TestProfile_ABackslashAtTheEndOfAPatternStandsForItself(t *testing.T) {
	t.Parallel()

	_, defines := seatbelt.Profile(sandbox.Plan{DenyRead: []string{`/w/a\`}}, 0)
	require.Len(t, deniesOf(defines), 1)

	denied := regexp.MustCompile(deniesOf(defines)[0])
	assert.True(t, denied.MatchString(`/w/a\`))
	assert.False(t, denied.MatchString("/w/a"))
}

func TestProfile_AFolderWithAGlobCharacterThatIsALinkIsFollowed(t *testing.T) {
	t.Parallel()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	folder := filepath.Join(dir, "proj[1]")
	require.NoError(t, os.Mkdir(folder, 0o700))

	link := filepath.Join(dir, "link{a,b}")
	require.NoError(t, os.Symlink(folder, link))

	_, defines := seatbelt.Profile(sandbox.Plan{DenyRead: []string{sandbox.QuoteGlob(link) + "/.env*"}}, 0)
	require.Len(t, deniesOf(defines), 1)

	denied := regexp.MustCompile(deniesOf(defines)[0])
	assert.True(t, denied.MatchString(folder+"/.env"), "the real path of the folder is denied, with its bracket as a bracket")
	assert.False(t, denied.MatchString(link+"/.env"))
}

// deniesOf returns the regular expressions of the deny rules among the -D arguments of a profile.
func deniesOf(defines []string) []string {
	var denies []string

	for _, define := range defines {
		if name, value, _ := strings.Cut(define, "="); strings.HasPrefix(name, "D") {
			denies = append(denies, value)
		}
	}

	return denies
}

func TestProfile_AClosedPathIsDeniedForWriteOnlyAfterTheAllowRules(t *testing.T) {
	t.Parallel()

	work := sandbox.RealPath(t.TempDir())
	text, defines := seatbelt.Profile(sandbox.Plan{Write: []string{work}, DenyWrite: []string{filepath.Join(work, ".git")}}, 0)

	allow, deny := strings.Index(text, `(param "W0")`), strings.Index(text, `(deny file-write* (subpath (param "C0")))`)
	assert.Positive(t, allow)
	assert.Greater(t, deny, allow, "the last rule that matches a path decides")
	assert.Contains(t, defines, "C0="+filepath.Join(work, ".git"))
}

func TestProfile_AWriteFolderAndAFolderThatHoldsAClosedPathCannotBeMovedOrRemoved(t *testing.T) {
	t.Parallel()

	work, other := sandbox.RealPath(t.TempDir()), sandbox.RealPath(t.TempDir())
	inner := filepath.Join(work, "a", "b")

	text, defines := seatbelt.Profile(sandbox.Plan{
		Write:     []string{work, filepath.Join(work, "a"), other},
		DenyWrite: []string{filepath.Join(inner, "one"), filepath.Join(inner, "two"), "/closed/by/default"},
	}, 0)

	var held []string

	for _, define := range defines {
		if name, value, _ := strings.Cut(define, "="); strings.HasPrefix(name, "H") {
			held = append(held, value)
			assert.Contains(t, text, `(deny file-write-unlink (literal (param "`+name+`")))`)
		}
	}

	assert.ElementsMatch(t, []string{inner, filepath.Join(work, "a"), work, other}, held, "each folder once, up to the outermost write folder")

	text, _ = seatbelt.Profile(sandbox.Plan{Write: []string{"/"}, DenyWrite: []string{"/closed"}}, 0)
	assert.Equal(t, 1, strings.Count(text, "file-write-unlink"), "the root holds a closed path at its top")

	text, _ = seatbelt.Profile(sandbox.Plan{Write: []string{os.DevNull, filepath.Join(work, "none")}}, 0)
	assert.NotContains(t, text, "file-write-unlink", "a file and a missing path can be replaced")
}
