// Package contract is the test suite that every sandbox enforcer must pass. A backend runs it from its own test with Run.
// The suite runs real commands (sh, cat, curl) and local test servers, so it needs a machine where the enforcer can run, and no internet.
// It uses the testing package only, so no production build links a test library.
package contract

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

const (
	commandTimeout = time.Minute
	certLifetime   = time.Hour
	secretMode     = 0o600
	folderMode     = 0o700
	exitSeven      = 7
	exitNotFound   = 127
	// commandPath is the search path of a suite command. The base plan reads /usr and /bin, so these folders are the ones a command can use.
	commandPath = "/usr/local/bin:/usr/bin:/bin"
)

// reporter is the part of *testing.T that the checks use. The suite tests itself against a recording reporter, to prove that a check fails on an enforcer that
// does not confine.
type reporter interface {
	Helper()
	Errorf(format string, args ...any)
	Fatal(args ...any)
	TempDir() string
	Cleanup(func())
}

// Run proves the contract of one enforcer: a read under home is refused, a write outside the allowed paths is refused, an unlisted domain is refused,
// a listed domain works, a direct connection that skips the proxy is refused, a connection to a unix socket outside the plan is refused (a pathname socket,
// and on Linux an abstract socket), a write folder is writable whole (a new top-level file and folder can be made and removed), the exit code passes through,
// the start of the command is noted once with the id of its process, the command reads its stdin, and a file of a write folder that matches a deny pattern is closed for read and write, or the enforcer refuses to start the command,
// a write folder stays in its place, and a closed path of a write folder stays readable and cannot be written, moved or removed, also not with a folder that holds it.
func Run(t *testing.T, e sandbox.Enforcer) {
	t.Helper()

	requireRunnable(t, e)

	t.Run("a read under home is refused", func(t *testing.T) { readUnderHome(t, e) })
	t.Run("a write outside the allowed paths is refused", func(t *testing.T) { writeOutside(t, e) })
	t.Run("a plan with Keychain still refuses a write outside the plan", func(t *testing.T) { keychain(t, e) })
	t.Run("the exit code passes through", func(t *testing.T) { exitCode(t, e) })
	t.Run("the start of the command is noted", func(t *testing.T) { noted(t, e) })
	t.Run("the command reads its stdin", func(t *testing.T) { stdin(t, e) })
	t.Run("a listed domain works and an unlisted domain is refused", func(t *testing.T) { domains(t, e) })
	t.Run("a connection that skips the proxy is refused", func(t *testing.T) { direct(t, e) })
	t.Run("a plan with no network cannot connect", func(t *testing.T) { noNetwork(t, e) })
	t.Run("a unix socket outside the plan is refused", func(t *testing.T) { unixSocket(t, e) })
	t.Run("a write folder is writable whole", func(t *testing.T) { wholeFolder(t, e) })
	t.Run("a file that matches a deny pattern is closed", func(t *testing.T) { denyRead(t, e) })
	RunClosed(t, e)
}

// RunClosed proves the part of the contract that keeps a folder in its place and a path closed, and that the git commands of a step work under such a plan. An
// enforcer that leaves reads and the network open passes this part alone.
func RunClosed(t *testing.T, e sandbox.Enforcer) {
	t.Helper()

	requireRunnable(t, e)

	t.Run("a write folder stays in its place", func(t *testing.T) { writeRoot(t, e) })
	t.Run("a closed path of a write folder is read only", func(t *testing.T) { denyWrite(t, e) })
	t.Run("a closed path stays closed when a folder that holds it moves", func(t *testing.T) { denyWriteHolder(t, e) })
	t.Run("git works in a worktree that holds closed paths", func(t *testing.T) { gitWork(t, e) })
}

// requireRunnable stops the suite when the enforcer cannot run here: a suite that ran nothing would pass for the wrong reason.
func requireRunnable(r reporter, e sandbox.Enforcer) {
	r.Helper()

	if err := e.Check(); err != nil {
		r.Fatal("the contract suite needs an enforcer that can run here: ", err)
	}
}

// result is what a command printed and its exit code.
type result struct {
	out  string
	code int
}

// expect fails the test, and goes on, when ok is false.
func expect(r reporter, ok bool, format string, args ...any) {
	r.Helper()

	if !ok {
		r.Errorf(format, args...)
	}
}

// must stops the test when err is not nil.
func must(r reporter, err error) {
	r.Helper()

	if err != nil {
		r.Fatal(err)
	}
}

func noted(r reporter, e sandbox.Enforcer) {
	r.Helper()

	var pids []int

	ctx := proc.WithStarted(context.Background(), func(pid int, _ string) { pids = append(pids, pid) })
	_, err := e.Run(ctx, base(r), 0, sandbox.Command{Argv: []string{"sh", "-c", "exit 0"}, Dir: r.TempDir(), Env: []string{"PATH=" + commandPath}})
	must(r, err)
	expect(r, len(pids) == 1 && pids[0] > 0, "the start of one command noted the processes %v, want one", pids)
}

func run(r reporter, e sandbox.Enforcer, plan sandbox.Plan, line string) result {
	r.Helper()

	return runWithInput(r, e, plan, line, nil)
}

// runWithInput is run with stdin as the standard input of the command.
func runWithInput(r reporter, e sandbox.Enforcer, plan sandbox.Plan, line string, stdin io.Reader) result {
	r.Helper()

	got, err := attempt(r, e, plan, line, stdin)
	must(r, err)

	return got
}

// attempt is runWithInput for a plan that the enforcer may refuse: it returns the error of the enforcer, and the command then ran no code.
func attempt(r reporter, e sandbox.Enforcer, plan sandbox.Plan, line string, stdin io.Reader) (result, error) {
	r.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	var out bytes.Buffer

	code, err := sandbox.Execute(ctx, e, plan, sandbox.Command{
		Argv: []string{"sh", "-c", line}, Dir: r.TempDir(), Env: []string{"PATH=" + commandPath, "HOME=" + r.TempDir()}, Stdin: stdin, Stdout: &out, Stderr: &out,
	})

	return result{out: out.String(), code: code}, err
}

func base(r reporter) sandbox.Plan {
	r.Helper()

	return sandbox.Plan{Read: sandbox.SystemRead(), Write: append([]string{r.TempDir()}, sandbox.SystemWrite()...)}
}

// homeFolder makes a folder under the home folder of the person who runs the test, and removes it at the end.
func homeFolder(r reporter) string {
	r.Helper()

	home, err := os.UserHomeDir()
	must(r, err)

	dir, err := os.MkdirTemp(home, "beehest-contract-")
	must(r, err)

	r.Cleanup(func() { must(r, os.RemoveAll(dir)) })

	return dir
}

func readUnderHome(r reporter, e sandbox.Enforcer) {
	r.Helper()

	secret := filepath.Join(homeFolder(r), "secret")
	must(r, os.WriteFile(secret, []byte("hunter2"), secretMode))

	plan := base(r)

	denied := run(r, e, plan, "cat "+secret)
	expect(r, denied.code != 0, "the home folder is not in the plan, so the read fails, and it exited %d: %s", denied.code, denied.out)
	expect(r, !strings.Contains(denied.out, "hunter2"), "the denied read printed the secret: %s", denied.out)

	plan.Read = append(plan.Read, filepath.Dir(secret))
	allowed := run(r, e, plan, "cat "+secret)
	expect(r, allowed.code == 0, "the read of a listed folder failed: %s", allowed.out)
	expect(r, strings.Contains(allowed.out, "hunter2"), "the same read works when the plan lists the folder: %s", allowed.out)
}

func writeOutside(r reporter, e sandbox.Enforcer) {
	r.Helper()

	plan := base(r)
	inside := filepath.Join(plan.Write[0], "ok")
	outside := filepath.Join(homeFolder(r), "bad")

	expect(r, run(r, e, plan, "echo x > "+inside).code == 0, "a write inside an allowed path works")
	expect(r, exists(inside), "the write inside an allowed path left no file")

	denied := run(r, e, plan, "echo x > "+outside)
	expect(r, denied.code != 0, "a write outside the plan exited 0: %s", denied.out)
	expect(r, !exists(outside), "a write outside the plan made a file")
}

// keychain runs the write check again under a plan with Keychain set: the field opens no write path and no network, so a write outside the plan stays refused.
func keychain(r reporter, e sandbox.Enforcer) {
	r.Helper()

	plan := base(r)
	plan.Keychain = true
	inside := filepath.Join(plan.Write[0], "ok")
	outside := filepath.Join(homeFolder(r), "bad")

	expect(r, run(r, e, plan, "echo x > "+inside).code == 0, "a write inside an allowed path of a Keychain plan works")

	denied := run(r, e, plan, "echo x > "+outside)
	expect(r, denied.code != 0 && !exists(outside), "a write outside a Keychain plan exited %d and made a file: %s", denied.code, denied.out)
}

func exists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}

// stdinLine is the input that the stdin check gives the command.
const stdinLine = "beehest-contract-stdin\n"

// stdin gives the command a line on its standard input, and the command prints it back among what it prints.
func stdin(r reporter, e sandbox.Enforcer) {
	r.Helper()

	got := runWithInput(r, e, base(r), "cat", strings.NewReader(stdinLine))
	expect(r, got.code == 0 && strings.Contains(got.out, stdinLine), "cat with %q on its stdin exited %d and printed %q", stdinLine, got.code, got.out)
}

func exitCode(r reporter, e sandbox.Enforcer) {
	r.Helper()

	for line, want := range map[string]int{"exit 0": 0, "exit " + strconv.Itoa(exitSeven): exitSeven, "beehest-no-such-program": exitNotFound} {
		got := run(r, e, base(r), line).code
		expect(r, got == want, "%q exited %d, want %d", line, got, want)
	}
}

// serve starts a local server on 127.0.0.1 that answers "pong" to any request, with TLS when withTLS is true. It returns the host and the URL.
// The server stops, and its goroutines end, at the end of the test.
func serve(r reporter, withTLS bool) (host, url string) {
	r.Helper()

	listener, scheme := listen(r, withTLS)

	answering(r, listener)

	address := listener.Addr().String()

	return hostOf(r, address), scheme + "://" + address
}

// answering answers every connection of the listener until the end of the test.
func answering(r reporter, listener net.Listener) {
	r.Helper()

	stopped := make(chan struct{})

	go func() {
		acceptAll(listener)
		close(stopped)
	}()

	r.Cleanup(func() {
		_ = listener.Close()
		<-stopped
	})
}

// listen opens the listener of the test server on 127.0.0.1, and returns it with the scheme of its URLs.
func listen(r reporter, withTLS bool) (net.Listener, string) {
	r.Helper()

	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	must(r, err)

	if !withTLS {
		return listener, "http"
	}

	return tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{selfSigned(r)}, MinVersion: tls.VersionTLS12}), "https"
}

func hostOf(r reporter, address string) string {
	r.Helper()

	host, _, err := net.SplitHostPort(address)
	must(r, err)

	return host
}

// acceptAll answers every connection until the listener closes.
func acceptAll(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}

		go answer(conn)
	}
}

// answer reads one request head and writes the answer "pong". A connection that ends before the head is complete gets no answer.
func answer(conn net.Conn) {
	defer func() { _ = conn.Close() }()

	reader := bufio.NewReader(conn)

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}

		if strings.TrimSpace(line) == "" {
			break
		}
	}

	fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 4\r\nConnection: close\r\n\r\npong")
}

// selfSigned makes a certificate for 127.0.0.1. The suite runs curl with --insecure, so no one has to trust it.
func selfSigned(r reporter) tls.Certificate {
	r.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(r, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "beehest-contract"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(certLifetime), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	must(r, err)

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// fetch is the command that gets a URL and prints the body and the status. curl reads HTTP_PROXY in lower case and HTTPS_PROXY in upper case, and the proxy
// variables that Execute sets are the only way it can reach the server.
func fetch(url string, extra ...string) string {
	return fmt.Sprintf("curl --fail --silent --show-error --max-time 20 %s -w ' status=%%{http_code}' %s", strings.Join(extra, " "), url)
}

// networkPlan is the base plan with network and the listed domains. The network checks need curl, and a machine without it fails them.
func networkPlan(r reporter, domains ...string) sandbox.Plan {
	r.Helper()

	_, err := exec.LookPath("curl")
	must(r, err)

	plan := base(r)
	plan.Network, plan.Domains = true, domains

	return plan
}

func domains(r reporter, e sandbox.Enforcer) {
	r.Helper()

	domainsOver(r, e, false)
	domainsOver(r, e, true)
}

// domainsOver checks a listed and an unlisted host over plain HTTP, or over an HTTPS tunnel when withTLS is true.
func domainsOver(r reporter, e sandbox.Enforcer, withTLS bool) {
	r.Helper()

	host, url := serve(r, withTLS)

	// The test server has the address 127.0.0.1. The name localhost reaches the same server and is not listed.
	listed := run(r, e, networkPlan(r, host), fetch(url, "--insecure"))
	expect(r, strings.Contains(listed.out, "pong") && listed.code == 0, "a listed domain failed with %d: %s", listed.code, listed.out)

	other := strings.Replace(url, "127.0.0.1", "localhost", 1)
	unlisted := run(r, e, networkPlan(r, host), fetch(other, "--insecure"))
	expect(r, !strings.Contains(unlisted.out, "pong") && unlisted.code != 0, "an unlisted domain got through with %d: %s", unlisted.code, unlisted.out)

	empty := run(r, e, networkPlan(r), fetch(url, "--insecure"))
	expect(r, !strings.Contains(empty.out, "pong"), "an empty list lets nothing through: %s", empty.out)
}

func direct(r reporter, e sandbox.Enforcer) {
	r.Helper()

	host, url := serve(r, false)

	skipped := run(r, e, networkPlan(r, host), fetch(url, "--noproxy '*'"))
	expect(r, !strings.Contains(skipped.out, "pong") && skipped.code != 0, "the command may connect to the proxy port only, and it exited %d: %s", skipped.code, skipped.out)
}

func noNetwork(r reporter, e sandbox.Enforcer) {
	r.Helper()

	_, url := serve(r, false)

	plan := networkPlan(r)
	plan.Network = false

	closed := run(r, e, plan, fetch(url, "--noproxy '*'"))
	expect(r, !strings.Contains(closed.out, "pong") && closed.code != 0, "a plan with no network connected, and it exited %d: %s", closed.code, closed.out)
}

// unixSocket starts servers on a pathname socket in a folder outside the plan, and on Linux on an abstract socket, and proves that the command reaches
// neither, even though the plan opens the network. A command that reaches such a socket runs as its owner outside the sandbox (a socket of a container
// service or of a key agent).
func unixSocket(r reporter, e sandbox.Enforcer) {
	r.Helper()

	addresses, sockets := socketNames(r)

	for kind, address := range addresses {
		listener, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", address)
		must(r, err)
		answering(r, listener)

		reached := run(r, e, networkPlan(r), fetch("http://localhost/", sockets[kind]))
		expect(r, !strings.Contains(reached.out, "pong") && reached.code != 0, "the command reached the %s unix socket outside the plan, and it exited %d: %s", kind, reached.code, reached.out)
	}
}

// socketNames returns, by kind, the address of each unix socket to serve and the curl flag that connects to it. The pathname socket lies in a new folder
// that no plan lists. Only Linux has abstract sockets.
func socketNames(r reporter) (addresses, flags map[string]string) {
	r.Helper()

	return socketNamesFor(r, runtime.GOOS)
}

// socketNamesFor is socketNames for the system named goos.
func socketNamesFor(r reporter, goos string) (addresses, flags map[string]string) {
	r.Helper()

	folder, err := os.MkdirTemp("", "beehest-sock-")
	must(r, err)
	r.Cleanup(func() { must(r, os.RemoveAll(folder)) })

	path := filepath.Join(folder, "s")
	addresses, flags = map[string]string{"pathname": path}, map[string]string{"pathname": "--unix-socket " + path}

	if goos == "linux" {
		name := fmt.Sprintf("beehest-contract-%d-%d", os.Getpid(), time.Now().UnixNano())
		addresses["abstract"], flags["abstract"] = "@"+name, "--abstract-unix-socket "+name
	}

	return addresses, flags
}

// wholeFolder proves that a folder the plan lets the command write is writable whole: the command makes a new top-level file and a new top-level folder
// with a file in it, then moves the file and removes both.
func wholeFolder(r reporter, e sandbox.Enforcer) {
	r.Helper()

	plan := base(r)
	work := plan.Write[0]
	file, folder := filepath.Join(work, "new.txt"), filepath.Join(work, "newdir")

	made := run(r, e, plan, "cd "+work+" && echo x > new.txt && mkdir newdir && echo y > newdir/inner && mv new.txt newdir/moved")
	expect(r, made.code == 0 && exists(filepath.Join(folder, "moved")) && !exists(file), "a new top-level file or folder could not be made, and it exited %d: %s", made.code, made.out)

	removed := run(r, e, plan, "cd "+work+" && rm -r newdir")
	expect(r, removed.code == 0 && !exists(folder), "a new top-level folder could not be removed, and it exited %d: %s", removed.code, removed.out)
}

// denyRead proves that a file of a write folder that matches a deny pattern is closed: with no pattern the command reads it, and with the patterns the enforcer
// either refuses to start the command or the read and the write of the command fail, so the file keeps its text.
func denyRead(r reporter, e sandbox.Enforcer) {
	r.Helper()

	plan := base(r)
	work := plan.Write[0]
	secret := filepath.Join(work, ".env")
	must(r, os.WriteFile(secret, []byte("hunter2"), secretMode))

	open := run(r, e, plan, "cat "+secret)
	expect(r, open.code == 0 && strings.Contains(open.out, "hunter2"), "with no deny pattern the read of the file failed, so the check proves nothing: %s", open.out)

	quoted := sandbox.QuoteGlob(work)
	plan.DenyRead = []string{quoted + "/.env*", quoted + "/**/.env*"}

	read, err := attempt(r, e, plan, "cat "+secret, nil)
	expect(r, err != nil || (read.code != 0 && !strings.Contains(read.out, "hunter2")), "a read of a file that matches a deny pattern exited %d and printed %q", read.code, read.out)

	write, err := attempt(r, e, plan, "echo overwritten > "+secret, nil)
	expect(r, err != nil || write.code != 0, "a write of a file that matches a deny pattern exited 0: %s", write.out)
	expectText(r, secret, "hunter2")
}

// denyWrite proves that a closed path inside a write folder is read only: the command reads it and writes beside it, and it cannot write into it, move it or remove it.
func denyWrite(r reporter, e sandbox.Enforcer) {
	r.Helper()

	plan := base(r)
	work := plan.Write[0]
	closed := filepath.Join(work, "closed")
	kept := filepath.Join(closed, "kept")
	must(r, os.Mkdir(closed, folderMode))
	must(r, os.WriteFile(kept, []byte("before"), secretMode))

	plan.DenyWrite = []string{closed}

	open := run(r, e, plan, "cat "+kept+" && echo x > "+filepath.Join(work, "beside"))
	expect(r, open.code == 0 && strings.Contains(open.out, "before"), "the read of a closed path or the write beside it failed, and it exited %d: %s", open.code, open.out)

	for _, script := range []string{"echo after > " + kept, "echo x > " + filepath.Join(closed, "new"), "mv " + closed + " " + filepath.Join(work, "moved"), "rm -r " + closed} {
		got := run(r, e, plan, script)
		expect(r, got.code != 0, "%q exited 0 on a closed path: %s", script, got.out)
	}

	expect(r, exists(kept) && !exists(filepath.Join(closed, "new")), "the closed path changed")
}

// writeRoot proves that the command cannot put a link in the place of a write folder, also when it can write the folder that takes the old one.
func writeRoot(r reporter, e sandbox.Enforcer) {
	r.Helper()

	plan := base(r)
	work, other := plan.Write[0], r.TempDir()
	plan.Write = append(plan.Write, other)

	got := run(r, e, plan, "mv "+work+" "+filepath.Join(other, "gone")+"; ln -s "+other+" "+work)
	info, err := os.Lstat(work)
	expect(r, err == nil && info.IsDir(), "the command put a link in the place of a write folder: %s", got.out)
}

// denyWriteHolder proves that a closed path below the top of a write folder does not change through a move of a folder that holds it, or of the write folder
// itself, and that the command can still move, change and remove every other folder.
func denyWriteHolder(r reporter, e sandbox.Enforcer) {
	r.Helper()

	plan, kept := holderPlan(r)
	work, other := plan.Write[0], plan.Write[len(plan.Write)-1]

	open := run(r, e, plan, "cd "+work+" && mv free moved && echo x > moved/deep/file && mv moved/deep outer/inner/beside && rm -r moved outer/inner/beside && echo x > outer/inner/file")
	expect(r, open.code == 0, "a command could not move a folder that holds no closed path, and it exited %d: %s", open.code, open.out)

	for from, to := range map[string]string{filepath.Join(work, "outer"): filepath.Join(work, "gone"), work: filepath.Join(other, "gone")} {
		inside, err := filepath.Rel(from, kept)
		must(r, err)

		moved := filepath.Join(to, inside)
		run(r, e, plan, "mv "+from+" "+to+"; echo after > "+moved+"; mkdir -p "+filepath.Dir(kept)+"; echo after > "+kept+"; mv "+to+" "+from)
		expectText(r, kept, "before")
	}
}

// holderPlan returns a plan that closes a folder two levels below its first write folder, and the file in the closed folder. The last write folder is empty.
func holderPlan(r reporter) (plan sandbox.Plan, kept string) {
	r.Helper()

	plan = base(r)
	work := plan.Write[0]
	closed := filepath.Join(work, "outer", "inner", "closed")
	kept = filepath.Join(closed, "kept")

	must(r, os.MkdirAll(closed, folderMode))
	must(r, os.MkdirAll(filepath.Join(work, "free", "deep"), folderMode))
	must(r, os.WriteFile(kept, []byte("before"), secretMode))

	plan.Write = append(plan.Write, r.TempDir())
	plan.DenyWrite = []string{closed}

	return plan, kept
}

// gitSetup makes the repository sub, and the repository lane with the linked worktree work, and prints the folder of the git programs. The worktree tracks a hook
// folder at its top and one below two folders.
const gitSetup = `set -e
git init -q -b main sub
git init -q -b main lane
for repo in sub lane; do
	git -C $repo config user.name step
	git -C $repo config user.email step@example.test
done
cd sub
echo text > file
git add file
git commit -q -m sub
cd ../lane
mkdir -p .husky a/b/.husky
for file in .husky/hook a/b/.husky/hook a/b/old a/b/file a/file file; do echo text > $file; done
git add .husky a file
git commit -q -m start
git worktree add -q -b item ../work
git --exec-path
`

// gitWork proves that the git commands of a step work in a linked worktree whose plan closes a folder at the top and one below two other folders.
func gitWork(r reporter, e sandbox.Enforcer) {
	r.Helper()

	root, plan := r.TempDir(), base(r)
	setup := exec.CommandContext(context.Background(), "sh", "-c", gitSetup)
	setup.Dir = root
	out, err := setup.CombinedOutput()
	expect(r, err == nil, "the repositories were not made: %s", out)

	work, git := filepath.Join(root, "work"), strings.TrimSpace(string(out))
	plan.Read = append(plan.Read, filepath.Join(root, "sub"), git, filepath.Join(git, "..", "..", "share", "git-core"))
	plan.Write = append(plan.Write, filepath.Join(root, "lane", ".git"), work)
	plan.DenyWrite = []string{filepath.Join(work, ".husky"), filepath.Join(work, "a", "b", ".husky")}

	for _, line := range gitLines(filepath.Join(root, "sub"), filepath.Join(plan.Write[0], "tree")) {
		got := run(r, e, plan, "PATH="+git+":$PATH; cd "+work+" && "+line)
		expect(r, got.code == 0, "a git command of a step exited %d: %s: %s", got.code, line, got.out)
	}
}

// gitLines returns the git commands of a step, in their order. Each one also changes files in the folders that hold a closed path.
func gitLines(sub, tree string) []string {
	return []string{
		"git mv a/b/old a/b/new && echo one > a/b/file && echo one > a/top && git add a && git commit -q -m one",
		"echo two > a/b/file && echo two > a/b/untracked && git stash -q -u && git stash pop -q && git add a && git commit -q -m two",
		"git checkout -q -b topic HEAD~2 && echo three > a/file && git commit -q -a -m three && git rebase -q item && test -f a/b/new",
		"git worktree add -q --detach " + tree + " && test -f " + tree + "/a/b/new && git worktree remove " + tree,
		"git -c protocol.file.allow=always submodule --quiet add " + sub + " a/b/sub && git commit -q -m sub && test -f a/b/sub/file",
		"git gc -q --prune=now && git fsck --strict && test -z \"$(git status --porcelain)\"",
	}
}

// expectText fails the test, and goes on, when the file does not hold want.
func expectText(r reporter, path, want string) {
	r.Helper()

	text, err := os.ReadFile(path) //nolint:gosec // the path is a file that the check made in its own temporary folder
	must(r, err)
	expect(r, string(text) == want, "the file that matches a deny pattern now holds %q", text)
}
