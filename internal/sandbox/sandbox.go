// Package sandbox is the contract between beehest and the mechanisms that confine one command: a plan of what the command may read, write and reach,
// an enforcer that runs the command under the plan, and the one allow-list proxy that every enforcer shares.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// ErrUnavailable is wrapped by the error of an enforcer that cannot run here.
var ErrUnavailable = errors.New("the sandbox enforcer cannot run here")

// Plan is what one command may do. It is recorded with the step, so a replay reads the recorded plan.
// A path outside Read and Write is closed. Network false closes every network connection; Network true opens only the allow-list proxy,
// and the proxy lets through only Domains. A domain is a host name, or *.name for every subdomain of name.
// Developer is the developer folder of Xcode or the Command Line Tools when Read holds it, or "" when no tool of Apple runs under the plan.
// DenyRead lists absolute glob patterns ("*" inside a name, "**/" for any depth) of files that the command may not use, even inside a folder of Read or Write.
// A backslash quotes the character after it, so QuoteGlob makes a folder safe to join to a pattern. Check refuses a pattern that the enforcers would read in
// different ways, and an enforcer calls it before it starts the command.
// Seatbelt denies the read and the write of a matching file, also one that does not exist yet. Landlock cannot close a file inside a granted folder,
// so it refuses to start the command when a file matches. An enforcer that cannot apply the field refuses the plan.
// DenyReadExcept lists whole file names, in ASCII case only, with no "/" and no glob character. Landlock does not count a regular file with one link and one of
// these names as a match of DenyRead, so the command can start. A symbolic link, a file with a second hard link or another file that is not regular still counts. The other enforcers do not read the field and keep
// every match closed: an enforcer may close more than the list lets through, and never less.
// DenyWrite lists absolute paths that stay readable and that the command may not write, move or remove, even inside a folder of Write. A folder is closed with all that
// lies below it. Seatbelt also closes a path that does not exist yet. The Linux enforcers mount each path that exists read only, so a path that is missing at the start stays open.
// CloseNetwork is true for a command that must have no network at all, also under an enforcer that leaves the network open when Network is false (bubblewrap, the outer layer
// of a CLI with a sandbox of its own). The other enforcers close the network when Network is false, so they do not read the field.
// Keychain is true for a command that reads the login Keychain of macOS. Seatbelt then allows the lookup of the one service that keeps it (securityd), and a read of
// one file: the login keychain of the user who runs beehest. The other enforcers have no such service and do not read the field. Describe names the field only when it is set.
// Loopback lists the TCP ports on the loopback address that the command may connect to, such as the port of a server that the runner starts for the command.
// Listen is the one loopback port that the command may bind, take connections on and connect to, or 0 for none. Each port is in 1 to 65535, and no other loopback port opens.
// Landlock runs a plan with such a port in a network namespace that holds only the loopback device, and carries these ports and the proxy port to 127.0.0.1 of the host.
// Seatbelt cannot limit a port to the loopback address: such a port also opens on every other address of the host itself, and on no other host. Describe names each field only when it is set.
type Plan struct {
	Read           []string `json:"read"`
	Write          []string `json:"write"`
	Network        bool     `json:"network"`
	Domains        []string `json:"domains"`
	Developer      string   `json:"developer"`
	DenyRead       []string `json:"deny_read"`
	DenyReadExcept []string `json:"deny_read_except"`
	DenyWrite      []string `json:"deny_write,omitempty"`
	CloseNetwork   bool     `json:"close_network"`
	Keychain       bool     `json:"keychain"`
	Loopback       []int    `json:"loopback,omitempty"`
	Listen         int      `json:"listen,omitempty"`
	// Direct are the hosts that the command calls itself, not through the proxy. Only a port of Loopback is open on them.
	Direct []string `json:"direct,omitempty"`
}

// Command is one program to run: its words, its folder, its whole environment, what it reads on its standard input and where its output goes.
// A nil Stdin gives the command an empty input.
// Scope, when set, is the name of a systemd user scope. The Start of a Linux enforcer then runs the process that it builds in that scope,
// so the scope holds the enforcer and the command inside it, and a stop of the scope ends every process of the command, also one that called setsid.
type Command struct {
	Argv   []string
	Dir    string
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Scope  string
}

// Enforcer runs one command under a plan, with the mechanism of one operating system.
//
// Call order: Check first. Run only after Check returned nil. Run may be called from several goroutines at once, each with its own plan.
// proxyPort is the port of the allow-list proxy on 127.0.0.1, or 0 when the plan has no network. The enforcer lets the command connect to that port and to no other.
// Run returns the exit code of the command, passed through. A signal that ended the command gives 128 plus the signal number.
// The error is not nil only when the command could not run under the plan; the command then ran no code.
// Start is Run for a caller that reads the output and ends the command itself: it returns the process after it started and does not wait. The caller waits with
// Wait of the process, and the context kills the process group. The error is not nil only when the command could not start under the plan.
type Enforcer interface {
	Name() string
	// Check returns nil when this enforcer can run here, and an error that wraps ErrUnavailable and says why when it cannot.
	Check() error
	Run(ctx context.Context, plan Plan, proxyPort int, cmd Command) (int, error)
	Start(ctx context.Context, plan Plan, proxyPort int, cmd Command) (*exec.Cmd, error)
}

// Execute starts the allow-list proxy for a plan with network, gives the command the proxy in HTTPS_PROXY and HTTP_PROXY, and runs it under the enforcer.
// The proxy stops when the command ends.
func Execute(ctx context.Context, e Enforcer, plan Plan, cmd Command) (int, error) {
	return execute(ctx, e, plan, cmd, StartProxy)
}

// execute is Execute with the function that starts the proxy, so a test can make the start fail.
func execute(ctx context.Context, e Enforcer, plan Plan, cmd Command, start proxyStarter) (int, error) {
	plan, err := plan.exactWrites()
	if err != nil {
		return 0, err
	}

	cmd, port, stop, err := proxied(ctx, plan, cmd, start)
	if err != nil {
		return 0, err
	}
	defer stop()

	return e.Run(ctx, plan, port, cmd)
}

// Launch is Execute for a caller that waits for the command itself: it starts the allow-list proxy for a plan with network, gives the command the proxy,
// starts the command under the enforcer and returns the process. The caller calls stop after it waited for the process, and stop closes the proxy.
func Launch(ctx context.Context, e Enforcer, plan Plan, cmd Command) (*exec.Cmd, func(), error) {
	return launch(ctx, e, plan, cmd, StartProxy)
}

// launch is Launch with the function that starts the proxy, so a test can make the start fail.
func launch(ctx context.Context, e Enforcer, plan Plan, cmd Command, start proxyStarter) (*exec.Cmd, func(), error) {
	plan, err := plan.exactWrites()
	if err != nil {
		return nil, nil, err
	}

	cmd, port, stop, err := proxied(ctx, plan, cmd, start)
	if err != nil {
		return nil, nil, err
	}

	child, err := e.Start(ctx, plan, port, cmd)
	if err != nil {
		stop()

		return nil, nil, err
	}

	return child, stop, nil
}

// proxyStarter starts the allow-list proxy for the domains.
type proxyStarter func(context.Context, []string) (*Proxy, error)

// proxied starts the proxy of a plan with network and returns the command with the proxy in its environment, the proxy port, and the function that stops the proxy.
// A plan with no network has no proxy: the port is 0 and stop does nothing.
func proxied(ctx context.Context, plan Plan, cmd Command, start proxyStarter) (Command, int, func(), error) {
	if !plan.Network {
		return cmd, 0, func() {}, nil
	}

	proxy, err := start(ctx, plan.Domains)
	if err != nil {
		return cmd, 0, nil, err
	}

	cmd.Env = withDirect(withProxy(cmd.Env, proxy.Port()), plan.Direct)

	return cmd, proxy.Port(), func() { _ = proxy.Close() }, nil
}

// proxyLines is the number of proxy variables that withProxy adds: two names in two cases.
const proxyLines = 4

// isProxyVariable reports whether name is a proxy variable that a program reads, in any case.
func isProxyVariable(name string) bool {
	switch strings.ToUpper(name) {
	case "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY":
		return true
	}

	return false
}

// withProxy removes every proxy variable from env and adds the proxy of beehest, in both cases that programs read.
func withProxy(env []string, port int) []string {
	out := make([]string, 0, len(env)+proxyLines)

	for _, pair := range env {
		name, _, _ := strings.Cut(pair, "=")
		if !isProxyVariable(name) {
			out = append(out, pair)
		}
	}

	url := "http://127.0.0.1:" + strconv.Itoa(port)
	for _, name := range []string{"HTTPS_PROXY", "HTTP_PROXY"} {
		out = append(out, name+"="+url, strings.ToLower(name)+"="+url)
	}

	return out
}

// withDirect adds the hosts that the command calls itself, not through the proxy, in both cases that programs read.
func withDirect(env, hosts []string) []string {
	if len(hosts) == 0 {
		return env
	}

	list := strings.Join(hosts, ",")

	return append(env, "NO_PROXY="+list, "no_proxy="+list)
}

// Describe is the line that the report of a step carries, so the plan is recorded with the step.
func (p Plan) Describe(enforcer string) string {
	keychain := ""
	if p.Keychain {
		keychain = "keychain: true, "
	}

	closed := ""
	if len(p.DenyWrite) > 0 {
		closed = fmt.Sprintf("deny_write: %q, ", p.DenyWrite)
	}

	loopback := ""
	if len(p.Loopback) > 0 {
		loopback = fmt.Sprintf("loopback: %v, ", p.Loopback)
	}

	if p.Listen != 0 {
		loopback += fmt.Sprintf("listen: %d, ", p.Listen)
	}

	return fmt.Sprintf("sandbox %s plan: {read: %q, write: %q, network: %t, close_network: %t, %s%s%sdomains: %q, deny_read: %q, deny_read_except: %q}", enforcer, p.Read, p.Write, p.Network, p.CloseNetwork, closed, keychain, loopback, p.Domains, p.DenyRead, p.DenyReadExcept)
}

// ErrDenyPattern is the error for a deny pattern that an enforcer cannot read the same way as the others.
var ErrDenyPattern = errors.New("a deny pattern must start with /, must write each of ? [ and { with a backslash before it, and may use ** only as a whole folder name that is not the last")

// ErrLoopbackPort is the error for a loopback port of a plan that is not a TCP port.
var ErrLoopbackPort = errors.New("a loopback port must be in the range 1 to 65535")

// ErrPortTaken is in the error of a start that did not happen because the port of Listen is in use.
var ErrPortTaken = errors.New("the loopback port is in use")

// maxPort is the highest TCP port.
const maxPort = 65535

// QuoteGlob returns path with a backslash before each of its glob characters, so a deny pattern that holds it names that path and nothing else. A caller
// that joins a folder to a deny pattern quotes the folder first.
func QuoteGlob(path string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`, `]`, `\]`, `{`, `\{`, `}`, `\}`).Replace(path)
}

// UnquoteGlob is the reverse of QuoteGlob: it removes each backslash that quotes the character after it.
func UnquoteGlob(pattern string) string {
	var b strings.Builder

	for rest := pattern; rest != ""; {
		if rest[0] == '\\' && len(rest) > 1 {
			rest = rest[1:]
		}

		b.WriteByte(rest[0])

		rest = rest[1:]
	}

	return b.String()
}

// EqualASCIIFold reports whether two names are the same when the letters A to Z are read as a to z. No other character folds: strings.EqualFold folds U+017F to s
// and U+212A to k, so it would let a name that only looks like an open name through.
func EqualASCIIFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range len(a) {
		if asciiLower(a[i]) != asciiLower(b[i]) {
			return false
		}
	}

	return true
}

// asciiLower returns the byte with A to Z turned into a to z.
func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}

	return c
}

// Check returns ErrDenyPattern, with the pattern, when a pattern of DenyRead is not one that every enforcer reads the same way, or when an entry of
// DenyReadExcept is not a plain file name: an empty entry, one with "/" or one with a glob character. An entry is also refused when it is the whole text before
// the "*" that ends a deny pattern, such as ".env" for ".env*": that name is the credential file itself and not an example. It returns ErrLoopbackPort, with
// the port, when a port of Loopback, or a Listen that is not 0, is outside 1 to 65535.
func (p Plan) Check() error {
	for _, pattern := range p.DenyRead {
		if !plainPattern(pattern) {
			return fmt.Errorf("%w: %s", ErrDenyPattern, pattern)
		}
	}

	for _, name := range p.DenyReadExcept {
		if name == "" || strings.Contains(name, "/") || QuoteGlob(name) != name {
			return fmt.Errorf("%w: the exception %q is not a plain file name", ErrDenyPattern, name)
		}

		if slices.ContainsFunc(p.DenyRead, func(pattern string) bool { return namesItself(pattern, name) }) {
			return fmt.Errorf("%w: the exception %q is the file that a deny pattern exists to close, not an example", ErrDenyPattern, name)
		}
	}

	return p.checkPorts()
}

// checkPorts returns ErrLoopbackPort, with the port, for the first port of Loopback, or a Listen that is not 0, outside 1 to maxPort.
func (p Plan) checkPorts() error {
	ports := p.Loopback
	if p.Listen != 0 {
		ports = append(slices.Clone(ports), p.Listen)
	}

	for _, port := range ports {
		if port < 1 || port > maxPort {
			return fmt.Errorf("%w: %d", ErrLoopbackPort, port)
		}
	}

	return nil
}

// namesItself reports whether the last name of the pattern is the name followed by "*", in ASCII case only.
func namesItself(pattern, name string) bool {
	last := pattern[strings.LastIndex(pattern, "/")+1:]

	return strings.HasSuffix(last, "*") && EqualASCIIFold(strings.TrimSuffix(last, "*"), name)
}

// SplitPattern splits an absolute pattern into the leading folder names that hold no glob character, as quoted text, and the rest of the pattern. The folder
// is "" for the root, and the rest is "" when no segment of the pattern is a glob.
func SplitPattern(pattern string) (folder, rest string) {
	parts := strings.Split(pattern, "/")
	fixed := 0

	for fixed < len(parts) && QuoteGlob(UnquoteGlob(parts[fixed])) == parts[fixed] {
		fixed++
	}

	return strings.Join(parts[:fixed], "/"), strings.Join(parts[fixed:], "/")
}

// plainPattern reports whether a deny pattern is absolute, is valid for doublestar, quotes every character that only one enforcer would read as a glob
// character, uses ** as a whole folder name that is not the last, and holds no quoted backslash after its first glob segment. A search reads the names of the
// plain folders as they are, and a quoted backslash in the rest would be read as two backslashes by one of the readers.
func plainPattern(pattern string) bool {
	if !strings.HasPrefix(pattern, "/") || !doublestar.ValidatePattern(pattern) || unquotedAny(pattern, "?[{") {
		return false
	}

	_, rest := SplitPattern(pattern)

	return wholeStars(pattern) && !strings.Contains(rest, `\\`)
}

// wholeStars reports whether ** appears in the pattern only as a whole folder name that is not the last segment.
func wholeStars(pattern string) bool {
	segments := strings.Split(pattern, "/")

	for i, segment := range segments {
		if strings.Contains(segment, "**") && (segment != "**" || i == len(segments)-1) {
			return false
		}
	}

	return true
}

// unquotedAny reports whether pattern holds one of the characters in set that no backslash quotes.
func unquotedAny(pattern, set string) bool {
	for i := 0; i < len(pattern); i++ {
		if pattern[i] == '\\' {
			i++
		} else if strings.IndexByte(set, pattern[i]) >= 0 {
			return true
		}
	}

	return false
}

// SystemRead lists the folders that a program needs to start: the system programs, libraries and settings. They hold no credential of a person.
func SystemRead() []string {
	return []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/opt", "/proc", "/sys", "/dev"}
}

// SystemWrite lists the device files that every program writes.
func SystemWrite() []string {
	return []string{"/dev/null", "/dev/tty", "/dev/zero"}
}

// Choose returns the key in the table of the enforcer that name asks for: auto picks the first of order that can run. It returns an error that wraps
// ErrUnavailable when none can run, or when the named one cannot.
func Choose(table map[string]Enforcer, order []string, name string) (string, error) {
	if name == "" || name == "auto" {
		return firstThatRuns(table, order)
	}

	e, ok := table[name]
	if !ok {
		return "", fmt.Errorf("%w: sandbox_enforcer names %q, and the enforcers are %s", ErrUnavailable, name, strings.Join(order, ", "))
	}

	return name, e.Check()
}

// firstThatRuns returns the name of the first enforcer of order that can run here, or an error that wraps ErrUnavailable with every reason.
func firstThatRuns(table map[string]Enforcer, order []string) (string, error) {
	var reasons []string

	for _, key := range order {
		err := table[key].Check()
		if err == nil {
			return key, nil
		}

		reasons = append(reasons, err.Error())
	}

	if len(reasons) == 0 {
		return "", fmt.Errorf("%w: this build has no enforcer for %s", ErrUnavailable, runtime.GOOS)
	}

	return "", fmt.Errorf("%w: %s", ErrUnavailable, strings.Join(reasons, "; "))
}
