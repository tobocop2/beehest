package sandbox

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stub struct {
	name string
	err  error
}

func (s stub) Name() string { return s.name }
func (s stub) Check() error { return s.err }
func (stub) Run(context.Context, Plan, int, Command) (int, error) {
	return 0, nil
}
func (s stub) Start(context.Context, Plan, int, Command) (*exec.Cmd, error) { return nil, s.err }

// recording is an enforcer that keeps what Execute gave it.
type recording struct {
	plan  Plan
	port  int
	cmd   Command
	alive bool
	code  int
	err   error
}

func (*recording) Name() string { return "recording" }
func (*recording) Check() error { return nil }
func (r *recording) Run(ctx context.Context, plan Plan, port int, cmd Command) (int, error) {
	r.note(ctx, plan, port, cmd)

	return r.code, r.err
}

func (r *recording) Start(ctx context.Context, plan Plan, port int, cmd Command) (*exec.Cmd, error) {
	r.note(ctx, plan, port, cmd)

	if r.err != nil {
		return nil, r.err
	}

	return exec.CommandContext(ctx, "true"), nil
}

// note keeps what the caller gave the enforcer, and whether the proxy listened at that time.
func (r *recording) note(ctx context.Context, plan Plan, port int, cmd Command) {
	r.plan, r.port, r.cmd = plan, port, cmd

	if port > 0 {
		conn, err := (&net.Dialer{Timeout: testTimeout}).DialContext(ctx, "tcp", "127.0.0.1:"+strconv.Itoa(port))
		r.alive = err == nil

		if err == nil {
			_ = conn.Close()
		}
	}
}

func TestExecute_APlanWithNoNetworkStartsNoProxyAndLeavesTheEnvironmentAlone(t *testing.T) {
	t.Parallel()

	e := &recording{code: 3}
	env := []string{"PATH=/bin", "HTTPS_PROXY=http://other:1"}

	code, err := Execute(t.Context(), e, Plan{Read: []string{"/usr"}}, Command{Argv: []string{"true"}, Env: env})
	require.NoError(t, err)
	assert.Equal(t, 3, code, "the exit code passes through")
	assert.Zero(t, e.port)
	assert.Equal(t, env, e.cmd.Env)
}

func TestExecute_APlanWithNetworkRunsTheCommandBehindALiveProxyThatStopsAfterwards(t *testing.T) {
	t.Parallel()

	failure := errors.New("the command could not run")
	e := &recording{err: failure}

	_, err := Execute(t.Context(), e, Plan{Network: true, Domains: []string{"a.example"}}, Command{Env: []string{"PATH=/bin"}})
	require.ErrorIs(t, err, failure, "the error of the enforcer passes through")
	assert.True(t, e.alive, "the proxy listened while the command ran")
	assert.Positive(t, e.port)
	assert.Contains(t, e.cmd.Env, "HTTPS_PROXY=http://127.0.0.1:"+strconv.Itoa(e.port))
	assert.Equal(t, []string{"a.example"}, e.plan.Domains)

	_, err = (&net.Dialer{Timeout: testTimeout}).DialContext(t.Context(), "tcp", "127.0.0.1:"+strconv.Itoa(e.port))
	assert.Error(t, err, "the proxy stopped when the command ended")
}

func TestExecute_AHostThatThePlanCallsItselfGoesNotThroughTheProxy(t *testing.T) {
	t.Parallel()

	e := &recording{}

	_, err := Execute(t.Context(), e, Plan{Network: true, Direct: []string{"127.0.0.1", "localhost"}}, Command{Env: []string{"NO_PROXY=*"}})
	require.NoError(t, err)
	assert.Contains(t, e.cmd.Env, "NO_PROXY=127.0.0.1,localhost")
	assert.Contains(t, e.cmd.Env, "no_proxy=127.0.0.1,localhost")
	assert.NotContains(t, e.cmd.Env, "NO_PROXY=*")
}

func TestExecute_AProxyThatCannotStartMeansTheCommandDoesNotRun(t *testing.T) {
	t.Parallel()

	failure := errors.New("no port")
	e := &recording{}

	_, err := execute(t.Context(), e, Plan{Network: true}, Command{}, func(context.Context, []string) (*Proxy, error) { return nil, failure })
	require.ErrorIs(t, err, failure)
	assert.Zero(t, e.port)
	assert.Empty(t, e.cmd.Argv)
}

func TestLaunch_APlanWithNoNetworkReturnsTheStartedProcessAndNoProxy(t *testing.T) {
	t.Parallel()

	e := &recording{}
	env := []string{"PATH=/bin", "HTTPS_PROXY=http://other:1"}

	child, stop, err := Launch(t.Context(), e, Plan{Read: []string{"/usr"}}, Command{Argv: []string{"true"}, Env: env})
	require.NoError(t, err)
	require.NotNil(t, child, "the caller gets the process of the enforcer")
	assert.Zero(t, e.port)
	assert.Equal(t, env, e.cmd.Env)

	stop()
}

func TestLaunch_APlanWithNetworkKeepsTheProxyAliveUntilStop(t *testing.T) {
	t.Parallel()

	e := &recording{}

	child, stop, err := Launch(t.Context(), e, Plan{Network: true, Domains: []string{"a.example"}}, Command{Env: []string{"PATH=/bin"}})
	require.NoError(t, err)
	require.NotNil(t, child)
	assert.True(t, e.alive, "the proxy listened when the command started")
	assert.Contains(t, e.cmd.Env, "HTTPS_PROXY=http://127.0.0.1:"+strconv.Itoa(e.port))

	conn, err := (&net.Dialer{Timeout: testTimeout}).DialContext(t.Context(), "tcp", "127.0.0.1:"+strconv.Itoa(e.port))
	require.NoError(t, err, "the proxy still listens after Launch returned")
	require.NoError(t, conn.Close())

	stop()

	_, err = (&net.Dialer{Timeout: testTimeout}).DialContext(t.Context(), "tcp", "127.0.0.1:"+strconv.Itoa(e.port))
	assert.Error(t, err, "stop closed the proxy")
}

func TestLaunch_ACommandThatCannotStartClosesTheProxyAndReturnsNoProcess(t *testing.T) {
	t.Parallel()

	failure := errors.New("the command could not start")
	e := &recording{err: failure}

	child, stop, err := Launch(t.Context(), e, Plan{Network: true}, Command{})
	require.ErrorIs(t, err, failure)
	assert.Nil(t, child)
	assert.Nil(t, stop)

	_, err = (&net.Dialer{Timeout: testTimeout}).DialContext(t.Context(), "tcp", "127.0.0.1:"+strconv.Itoa(e.port))
	assert.Error(t, err, "no proxy outlives a command that did not start")
}

func TestLaunch_AProxyThatCannotStartMeansTheCommandDoesNotStart(t *testing.T) {
	t.Parallel()

	failure := errors.New("no port")
	e := &recording{}

	child, _, err := launch(t.Context(), e, Plan{Network: true}, Command{}, func(context.Context, []string) (*Proxy, error) { return nil, failure })
	require.ErrorIs(t, err, failure)
	assert.Nil(t, child)
	assert.Empty(t, e.cmd.Argv)
}

func TestChoose_AnEmptyOrderNamesTheSystemThatHasNoEnforcer(t *testing.T) {
	t.Parallel()

	_, err := Choose(map[string]Enforcer{}, nil, "auto")
	require.ErrorIs(t, err, ErrUnavailable)
	require.ErrorContains(t, err, "this build has no enforcer for")

	_, err = Choose(map[string]Enforcer{"a": stub{name: "a"}}, []string{"a"}, "b")
	assert.ErrorContains(t, err, `names "b", and the enforcers are a`)
}

func TestDescribeAndSystemPaths_NameThePlanAndTheFoldersAProgramNeeds(t *testing.T) {
	t.Parallel()

	line := Plan{Read: []string{"/r"}, Write: []string{"/w"}, Network: true, Domains: []string{"d.example"}}.Describe("fake")
	assert.Equal(t, `sandbox fake plan: {read: ["/r"], write: ["/w"], network: true, close_network: false, domains: ["d.example"], deny_read: [], deny_read_except: []}`, line)
	assert.Contains(t, Plan{CloseNetwork: true}.Describe("fake"), "close_network: true")
	assert.Contains(t, Plan{Keychain: true}.Describe("fake"), "close_network: false, keychain: true, domains: ")
	assert.NotContains(t, Plan{}.Describe("fake"), "keychain")
	assert.Contains(t, Plan{Loopback: []int{4101, 4102}}.Describe("fake"), "close_network: false, loopback: [4101 4102], domains: ")
	assert.NotContains(t, Plan{}.Describe("fake"), "loopback")
	assert.Contains(t, Plan{Loopback: []int{4101}, Listen: 4102}.Describe("fake"), "close_network: false, loopback: [4101], listen: 4102, domains: ")
	assert.NotContains(t, Plan{}.Describe("fake"), "listen")

	assert.Contains(t, SystemRead(), "/usr")
	assert.NotContains(t, SystemRead(), "/home")
	assert.Contains(t, SystemWrite(), "/dev/null")
}

func TestQuoteGlob_WritesABackslashBeforeEachGlobCharacterAndUnquoteGlobTakesItAway(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"/w/plain", "/w/proj[1]", "/w/proj{a,b}", "/w/a*b?c", `/w/back\slash`, "/w/]}", "", `trailing\`} {
		assert.Equal(t, path, UnquoteGlob(QuoteGlob(path)), "the round trip of %q", path)
	}

	assert.Equal(t, `/w/proj\[1\]`, QuoteGlob("/w/proj[1]"))
	assert.Equal(t, `\*\?\[\]\{\}\\`, QuoteGlob(`*?[]{}\`))
	assert.Equal(t, `a\`, UnquoteGlob(`a\`), "a backslash at the end quotes nothing")
}

func TestSplitPattern_SeparatesTheFoldersWithNoGlobCharacterFromTheRest(t *testing.T) {
	t.Parallel()

	cases := []struct{ pattern, folder, rest string }{
		{"/w/.env*", "/w", ".env*"},
		{"/w/**/.env*", "/w", "**/.env*"},
		{"/w/exact.txt", "/w/exact.txt", ""},
		{"/*", "", "*"},
		{`/w/proj\[1\]/a/*/x`, `/w/proj\[1\]/a`, "*/x"},
		{`/w/p\\x/.env*`, `/w/p\\x`, ".env*"},
		{`/w/a\*b/.env*`, `/w/a\*b`, ".env*"},
	}

	for _, c := range cases {
		folder, rest := SplitPattern(c.pattern)
		assert.Equal(t, c.folder, folder, c.pattern)
		assert.Equal(t, c.rest, rest, c.pattern)
	}
}

func TestPlan_ALoopbackPortOutsideOneTo65535IsRefused(t *testing.T) {
	t.Parallel()

	for _, port := range []int{0, 65536, 103213, -1} {
		err := Plan{Loopback: []int{4101, port}}.Check()
		require.ErrorIs(t, err, ErrLoopbackPort, "loopback %d", port)
		require.ErrorContains(t, err, strconv.Itoa(port), "the error names the port")
	}

	for _, port := range []int{65536, 103213, -1} {
		require.ErrorIs(t, Plan{Listen: port}.Check(), ErrLoopbackPort, "listen %d", port)
	}

	require.NoError(t, Plan{Loopback: []int{1, 65535}, Listen: 65535}.Check(), "the first and the last TCP port")
	require.NoError(t, Plan{Loopback: []int{4101}}.Check(), "a Listen of 0 means that the command listens on no port")
}

func TestPlan_CheckRefusesAPatternThatTheEnforcersWouldReadInDifferentWays(t *testing.T) {
	t.Parallel()

	for _, pattern := range []string{
		"/w/.env*", "/w/**/.env*", "/w/exact.txt", QuoteGlob("/w/proj[1]{a}?") + "/.env*", `/w/a\*b`, `/w/a\\b`, QuoteGlob(`/w/p\x`) + "/.env*",
	} {
		require.NoError(t, Plan{DenyRead: []string{pattern}}.Check(), pattern)
	}

	for _, pattern := range []string{
		"", "w/.env*", "/w/[1]/.env", "/w/{a,b}/.env", "/w/?/.env", "/w/[", "/w/a**/x", "/w/**x/y", "/w/**", "/w/a/**", `/w/a\`, "/w/**/**", "/w/a]b}", `/w/**/a\\b`,
	} {
		require.ErrorIs(t, Plan{DenyRead: []string{"/w/.env*", pattern}}.Check(), ErrDenyPattern, pattern)
	}

	require.NoError(t, Plan{}.Check())
}

func TestPlan_DescribeShowsTheDenyPatterns(t *testing.T) {
	t.Parallel()

	line := Plan{DenyRead: []string{"/w/.env*", "/w/**/.env*"}}.Describe("fake")

	assert.Contains(t, line, `deny_read: ["/w/.env*" "/w/**/.env*"]`)
}

func TestPlan_DescribeShowsTheClosedWritePathsOnlyWhenThereAreSome(t *testing.T) {
	t.Parallel()

	assert.Contains(t, Plan{DenyWrite: []string{"/w/.git"}}.Describe("fake"), `deny_write: ["/w/.git"], `)
	assert.NotContains(t, Plan{}.Describe("fake"), "deny_write")
}

func TestPlan_DescribeShowsTheDenyExceptions(t *testing.T) {
	t.Parallel()

	line := Plan{DenyRead: []string{"/w/.env*"}, DenyReadExcept: []string{".env.example", ".env.dist"}}.Describe("fake")

	assert.Contains(t, line, `deny_read: ["/w/.env*"], deny_read_except: [".env.example" ".env.dist"]}`)
}

func TestPlan_CheckRefusesAnExceptionThatIsNotAPlainName(t *testing.T) {
	t.Parallel()

	require.NoError(t, Plan{DenyRead: []string{"/w/.env*"}, DenyReadExcept: []string{".env.example", ".ENV.Dist"}}.Check())

	for _, name := range []string{"", "a/.env.example", "/.env.example", ".env.*", ".env.exampl?", ".env.[a]", ".env.{a,b}", `.env\x`} {
		err := Plan{DenyRead: []string{"/w/.env*"}, DenyReadExcept: []string{".env.example", name}}.Check()

		require.ErrorIs(t, err, ErrDenyPattern, name)
		assert.ErrorContains(t, err, "is not a plain file name", name)
	}
}

func TestAllowed_MatchesExactHostsAndWildcardSubdomainsOnly(t *testing.T) {
	t.Parallel()

	list := []string{"proxy.golang.org", "*.example.org"}

	assert.True(t, allowed(list, "proxy.golang.org:443"))
	assert.True(t, allowed(list, "PROXY.golang.org."))
	assert.True(t, allowed(list, "a.example.org"))
	assert.False(t, allowed(list, "example.org"), "a wildcard does not name its apex")
	assert.False(t, allowed(list, "evilexample.org"))
	assert.False(t, allowed(list, "golang.org"))
	assert.False(t, allowed(nil, "proxy.golang.org"))
}

func TestWithProxy_ReplacesEveryProxyVariableInBothCases(t *testing.T) {
	t.Parallel()

	env := withProxy([]string{"PATH=/bin", "http_proxy=http://other:1", "NO_PROXY=*"}, 4000)

	assert.Contains(t, env, "PATH=/bin")
	assert.Contains(t, env, "HTTPS_PROXY=http://127.0.0.1:4000")
	assert.Contains(t, env, "https_proxy=http://127.0.0.1:4000")
	assert.Contains(t, env, "HTTP_PROXY=http://127.0.0.1:4000")
	assert.Contains(t, env, "http_proxy=http://127.0.0.1:4000")
	assert.NotContains(t, env, "NO_PROXY=*")
	assert.NotContains(t, env, "http_proxy=http://other:1")
}

func TestChoose_AutoTakesTheFirstThatCanRunAndANamedOneMustRun(t *testing.T) {
	t.Parallel()

	down := errors.Join(ErrUnavailable, errors.New("down"))
	table := map[string]Enforcer{"a": stub{name: "a", err: down}, "b": stub{name: "b"}}
	order := []string{"a", "b"}

	got, err := Choose(table, order, "auto")
	require.NoError(t, err)
	assert.Equal(t, "b", got)

	got, err = Choose(table, order, "")
	require.NoError(t, err)
	assert.Equal(t, "b", got)

	_, err = Choose(table, order, "a")
	require.ErrorIs(t, err, ErrUnavailable)

	_, err = Choose(table, order, "nope")
	require.ErrorIs(t, err, ErrUnavailable)

	_, err = Choose(map[string]Enforcer{"a": stub{name: "a", err: down}}, []string{"a"}, "auto")
	require.ErrorIs(t, err, ErrUnavailable)
	require.ErrorContains(t, err, "down")
}

func TestPlan_CheckRefusesAnExceptionThatIsTheFileTheDenyPatternExistsToClose(t *testing.T) {
	t.Parallel()

	for _, name := range []string{".env", ".ENV", ".Env"} {
		err := Plan{DenyRead: []string{"/w/.env*", "/w/**/.env*"}, DenyReadExcept: []string{".env.example", name}}.Check()

		require.ErrorIs(t, err, ErrDenyPattern, name)
		require.ErrorContains(t, err, "not an example", name)
	}

	require.NoError(t, Plan{DenyRead: []string{"/w/.env*"}, DenyReadExcept: []string{".env.example", ".envrc"}}.Check(), "a longer name is still an example")
	require.NoError(t, Plan{DenyRead: []string{"/w/secrets/key.pem", "/w/.env"}, DenyReadExcept: []string{".env", "key"}}.Check(), "a pattern with no star closes only its own file")
	require.NoError(t, Plan{DenyReadExcept: []string{".env"}}.Check(), "with no pattern, nothing is closed that the name could open")
}

func TestEqualASCIIFold_FoldsOnlyTheLettersOfASCII(t *testing.T) {
	t.Parallel()

	assert.True(t, EqualASCIIFold(".env.Example", ".ENV.example"))
	assert.True(t, EqualASCIIFold("A", "a"), "the first capital folds")
	assert.True(t, EqualASCIIFold("z", "Z"), "the last capital folds")
	assert.False(t, EqualASCIIFold(".env.sample", ".env.sampl"), "a different length")
	assert.False(t, EqualASCIIFold(".env.sample", ".env.samplf"), "a different letter")
	assert.False(t, EqualASCIIFold(".env.\xC5\xBFample", ".env.sample"), "U+017F folds to s in Unicode only")
	assert.False(t, EqualASCIIFold(".env.\xE2\x84\xAA", ".env.k"), "U+212A folds to k in Unicode only")
	assert.False(t, EqualASCIIFold("@", "`"), "the characters next to A and a do not fold")
	assert.False(t, EqualASCIIFold("[", "{"), "the characters next to Z and z do not fold")
}
