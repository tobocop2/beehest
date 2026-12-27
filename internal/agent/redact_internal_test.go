package agent

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedact_RemovesSecretsAndKeyShapedTokens(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a [redacted] b [redacted]", Redactor("s3cret-value")("a s3cret-value b sk-ant-abcdefgh12"))
	assert.Equal(t, "plain", Redactor()("plain"))
}

func TestRedact_RemovesTheForgeTokenPrefixesWithNoSecretGiven(t *testing.T) {
	t.Parallel()

	for _, token := range []string{"ghp_abcdefgh12", "gho_abcdefgh12", "ghs_abcdefgh12", "github_pat_abcdefgh12_x", "glpat-abcdefgh12", "ATATT3xFfGF0abcdefgh12=ABCD1234"} {
		assert.Equal(t, "a [redacted] b", Redactor()("a "+token+" b"), token)
	}

	assert.Equal(t, "ghp_short", Redactor()("ghp_short"))
}

func TestRedact_KeepsAValueShorterThanTheFloor(t *testing.T) {
	t.Parallel()

	short, exact := strings.Repeat("a", MinSecretLen-1), strings.Repeat("b", MinSecretLen)

	assert.Equal(t, "x "+short+" y [redacted]", Redactor(short, exact)("x "+short+" y "+exact))
}

func TestRedact_RemovesTheJSONEscapedAndTheURLEscapedFormsOfASecret(t *testing.T) {
	t.Parallel()

	const sample = `pa"ss<w>ord&AB/CD`

	redact := Redactor(sample)
	forms := map[string]string{
		"raw":       sample,
		"json":      `pa\"ss<w>ord&AB/CD`,
		"json_html": `pa\"ss` + `<` + `w` + `>` + `ord` + `&` + `AB/CD`,
		"url_query": `pa%22ss%3Cw%3Eord%26AB%2FCD`,
		"url_path":  `pa%22ss%3Cw%3Eord&AB%2FCD`,
	}

	for name, form := range forms {
		assert.Equal(t, "a [redacted] b", redact("a "+form+" b"), name)
	}

	assert.Equal(t, "https://h/?p=[redacted]&x=1", redact("https://h/?p="+forms["url_query"]+"&x=1"))
}

func TestRedact_RemovesEachLineOfAMultiLineSecretAndItsJSONForm(t *testing.T) {
	t.Parallel()

	const pem = "-----BEGIN KEY-----\nMIIEvQIBADANBgkqhkiG9w0B\nAQEFAASCBKcwggSjAgEAAoIB\n-----END KEY-----"

	redact := Redactor(pem)

	assert.Equal(t, "[redacted]\n[redacted]\n[redacted]\n", redact("MIIEvQIBADANBgkqhkiG9w0B\nAQEFAASCBKcwggSjAgEAAoIB\n-----END KEY-----\n"), "a line writer sees one line at a time")
	assert.JSONEq(t, `{"k":"[redacted]"}`, redact(`{"k":"`+strings.ReplaceAll(pem, "\n", `\n`)+`"}`), "the whole key in a JSON line")
}

func TestRedact_RemovesTheLongerSecretFirstWhateverTheOrderOfTheValues(t *testing.T) {
	t.Parallel()

	const short, long = "SECRETAB", "SECRETAB-SUFFIXSECRET"

	for range 50 {
		assert.Equal(t, "[redacted]", Redactor(short, long)(long))
		assert.Equal(t, "[redacted]", Redactor(long, short)(long))
	}
}

func TestRedactWriter_DropsALineLongerThanTheLimitAndKeepsTheNext(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	writer := &redactWriter{out: &out, redactor: newRedactor("s3cret-value"), limit: 10}
	_, err := writer.Write([]byte("0123456789ab"))
	require.NoError(t, err)
	_, err = writer.Write([]byte("cdef s3cret-value\nnext s3cret-value\n"))
	require.NoError(t, err)

	assert.Equal(t, droppedLine+"next [redacted]\n", out.String())
}

func TestRedactWriter_FlushOfADroppedLineWritesTheMarker(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	writer := &redactWriter{out: &out, redactor: newRedactor(), limit: 4}
	_, err := writer.Write([]byte("0123456789"))
	require.NoError(t, err)
	require.NoError(t, writer.flush())

	assert.Equal(t, droppedLine, out.String())
}

func TestRedactWriter_ADroppedLineThatStartsTheConfigEndsTheOutput(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	writer := &redactWriter{out: &out, redactor: newRedactor(), echo: &Echo{Begin: []string{"got"}, Instead: "see by hand"}, limit: 10}
	for _, part := range []string{"first\n", "got a long ", "value of a config\n", "more of it\n", "rest"} {
		_, err := writer.Write([]byte(part))
		require.NoError(t, err)
	}

	require.NoError(t, writer.flush())
	assert.Equal(t, "first\nsee by hand\n", out.String())
}

func TestRedactWriter_WritesFromTwoGoroutinesAtOnceReachTheSinkAsWholeLines(t *testing.T) {
	t.Parallel()

	const linesEach = 200

	var (
		out   bytes.Buffer
		group sync.WaitGroup
	)

	writer := &redactWriter{out: &out, redactor: newRedactor(), limit: 100}

	for _, line := range []string{"server line\n", "step line\n"} {
		group.Go(func() {
			for range linesEach {
				_, err := writer.Write([]byte(line))
				assert.NoError(t, err)
			}
		})
	}

	group.Wait()
	require.NoError(t, writer.flush())

	assert.Equal(t, linesEach, strings.Count(out.String(), "server line\n"))
	assert.Equal(t, linesEach, strings.Count(out.String(), "step line\n"))
	assert.Len(t, out.String(), linesEach*len("server line\nstep line\n"))
}

// heldSink keeps each write, and holds the first one until release closes.
type heldSink struct {
	mu               sync.Mutex
	writes           []string
	entered, release chan struct{}
}

func (s *heldSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.writes = append(s.writes, string(p))
	first := len(s.writes) == 1
	s.mu.Unlock()

	if first {
		close(s.entered)
		<-s.release
	}

	return len(p), nil
}

func TestRedactWriter_FlushWaitsForTheWriteInProgress(t *testing.T) {
	t.Parallel()

	sink := &heldSink{entered: make(chan struct{}), release: make(chan struct{})}
	writer := &redactWriter{out: sink, redactor: newRedactor(), limit: 100}
	wrote, flushed := make(chan error, 1), make(chan error, 1)

	go func() {
		_, err := writer.Write([]byte("first\nrest"))
		wrote <- err
	}()

	<-sink.entered

	go func() { flushed <- writer.flush() }()

	assert.Never(t, func() bool { return len(flushed) == 1 }, 200*time.Millisecond, 10*time.Millisecond, "flush waits for the write in progress")
	close(sink.release)
	require.NoError(t, <-wrote)
	require.NoError(t, <-flushed)
	assert.Equal(t, []string{"first\n", "rest"}, sink.writes)
}

func TestRedactWriter_FlushWithNothingPendingWritesNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	writer := &redactWriter{out: &out, redactor: newRedactor(), limit: 4}
	require.NoError(t, writer.flush())
	assert.Empty(t, out.String())
}

func TestBuildEnv_KeepsOnlyTheAllowlistTheLoginAndTheToken(t *testing.T) {
	t.Parallel()

	base := map[string]string{"PATH": "/bin", "LC_CTYPE": "UTF-8", "AWS_SECRET_ACCESS_KEY": "x", "CLAUDE_CONFIG_DIR": "/old"}
	p := Profile{ //nolint:gosec // the token variable name, not a credential
		ConfigVars: []string{"CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR"},
		TokenVar:   "CLAUDE_CODE_OAUTH_TOKEN",
	}

	got := buildEnv(base, p, "/login", "tok")

	assert.Equal(t, []string{
		"CLAUDE_CODE_OAUTH_TOKEN=tok", "CLAUDE_CONFIG_DIR=/login", "CLAUDE_SECURESTORAGE_CONFIG_DIR=/login",
		"LC_CTYPE=UTF-8", "PATH=/bin",
	}, got)
}

func TestLoginEnv_HoldsTheAllowlistAndTheLoginButNoToken(t *testing.T) {
	t.Parallel()

	base := map[string]string{"PATH": "/bin", "CLAUDE_CODE_OAUTH_TOKEN": "x", "AWS_SECRET_ACCESS_KEY": "x"}
	p := Profile{ConfigVars: []string{"CLAUDE_CONFIG_DIR"}, TokenVar: "CLAUDE_CODE_OAUTH_TOKEN"} //nolint:gosec // the token variable name, not a credential

	assert.Equal(t, []string{"CLAUDE_CONFIG_DIR=/login", "PATH=/bin"}, LoginEnv(base, p, "/login"))
}

func TestLoginEnv_ALoginWithNoFolderLeavesTheConfigVariablesUnset(t *testing.T) {
	t.Parallel()

	base := map[string]string{"PATH": "/bin", "CLAUDE_CONFIG_DIR": "/owner"}
	p := Profile{ConfigVars: []string{"CLAUDE_CONFIG_DIR"}}

	assert.Equal(t, []string{"PATH=/bin"}, LoginEnv(base, p, ""), "the CLI then reads its default folder, and the variable of the owner never passes")
}

func TestLoginEnv_DropsTheSocketOfTheSSHAgentAndEveryGitOrTokenVariable(t *testing.T) {
	t.Parallel()

	base := map[string]string{"SSH_AUTH_SOCK": "/tmp/agent.sock", "GH_TOKEN": "x", "GITHUB_TOKEN": "x", "GIT_SSH_COMMAND": "ssh -i k"}

	assert.Empty(t, LoginEnv(base, Profile{}, ""))
}

type refusingWriter struct{}

func (refusingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestRedactWriter_ASinkErrorOnACompleteLineStopsTheWrite(t *testing.T) {
	t.Parallel()

	writer := &redactWriter{out: refusingWriter{}, redactor: newRedactor(), limit: 100}
	written, err := writer.Write([]byte("line\n"))

	require.Error(t, err)
	assert.Zero(t, written)
}
