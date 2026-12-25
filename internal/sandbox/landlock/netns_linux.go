package landlock

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/bubblewrap"
)

// netnsArg is the one argument that makes beehest act as the helper inside the network namespace of a command.
const netnsArg = "--beehest-landlock-netns"

// bridgeFD is the descriptor on which the namespace helper finds its end of the socket pair: the second extra file of the helper process.
const bridgeFD = 4

// namespaceProgram is the program that makes the network namespace and the read-only mounts, looked up on the search path of beehest.
const namespaceProgram = "bwrap"

// portBytes is the length of one message of the socket pair: a TCP port.
const portBytes = 2

// rightsBytes is the length of the control data of a message that carries one descriptor.
const rightsBytes = 4

// listenPoll is the pause between two connects of the namespace helper to a port that the command does not listen on yet.
const listenPoll = 50 * time.Millisecond

// portNote is the note of a start whose port of Listen is in use.
type portNote struct{ note }

// Unwrap returns sandbox.ErrPortTaken, so a caller can start the command again on another port.
func (portNote) Unwrap() error { return sandbox.ErrPortTaken }

// notReserved is the note of a start whose port of Listen beehest could not bind, for the cause err.
func notReserved(port int, err error) error {
	refused := note(fmt.Sprintf("The step did not start. Its command listens on the loopback port %d, and that port is not free on this machine (%v). Run the step again.", port, err))
	if errors.Is(err, syscall.EADDRINUSE) {
		return portNote{refused}
	}

	return refused
}

// namespaced reports whether the plan has a loopback port, so the command runs in a network namespace that holds only the loopback device.
func namespaced(plan sandbox.Plan) bool {
	return len(plan.Loopback) > 0 || plan.Listen != 0
}

// mounts returns the arguments of program, a bubblewrap, that keep the file system as it is, mount each folder that holds a closed path of the plan, and mount each
// closed path read only. It opens those folders with no link followed and gives them to child, the first one as the descriptor first. The caller closes them, also
// after an error.
func mounts(ctx context.Context, child *exec.Cmd, program string, plan sandbox.Plan, first int) ([]string, error) {
	closed := plan.ClosedWrites()
	args := []string{namespaceProgram, "--dev-bind", "/", "/"}

	files, err := openHolders(ctx, program, sandbox.Plan{Write: plan.Write, DenyWrite: closed}.Holders())
	child.ExtraFiles = files

	for i, file := range files {
		args = append(args, "--bind-fd", strconv.Itoa(first+i), file.Name())
	}

	for _, path := range closed {
		args = append(args, "--ro-bind", path, path)
	}

	return args, err
}

// openHolders opens each folder, or returns why program cannot mount an open folder. With no folder it does not ask program.
func openHolders(ctx context.Context, program string, folders []string) ([]*os.File, error) {
	if len(folders) == 0 {
		return nil, nil
	}

	if err := bubblewrap.New(filepath.Dir(program)).CheckFor(ctx); err != nil {
		return nil, note("The step did not start. " + err.Error())
	}

	return openWrites(folders)
}

// loopbackAddress is the address of the port on 127.0.0.1.
func loopbackAddress(port int) string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

// startNamespaced starts the namespace helper in a new network namespace, with the spec and one end of a socket pair, and serves the other end until the helper ends.
func (e Enforcer) startNamespaced(ctx context.Context, s spec, cmd sandbox.Command) (*exec.Cmd, error) {
	child, raw, err := e.namespaceCommand(ctx, s, cmd)
	if err != nil {
		return nil, err
	}

	defer func() { closeAll(child.ExtraFiles) }()

	bridge := hostBridge{connect: connectPorts(s), listen: s.Plan.Listen}
	if err := bridge.reserve(e.bind); err != nil {
		return nil, notReserved(s.Plan.Listen, err)
	}

	bridge.control, err = e.startBridged(ctx, child, raw, cmd.Scope)
	if err != nil {
		return nil, errors.Join(err, bridge.reserved.Close()) // the step does not start, so its port is free again
	}

	go bridge.serve(context.WithoutCancel(ctx))

	return child, nil
}

// namespaceCommand makes the process that runs the namespace program with this program as the namespace helper, and the spec text that the helper reads.
func (e Enforcer) namespaceCommand(ctx context.Context, s spec, cmd sandbox.Command) (*exec.Cmd, []byte, error) {
	program, err := e.lookPath(namespaceProgram)
	if err != nil {
		return nil, nil, note("The step did not start. Its sandbox plan has a loopback port, and Landlock needs bubblewrap to keep such a step on the loopback address (" + err.Error() + "). Install bubblewrap, then run the step again.")
	}

	child, raw, err := e.helperCommand(ctx, s, cmd)
	if err != nil {
		return nil, nil, err
	}

	args, err := mounts(ctx, child, program, s.Plan, bridgeFD+1)
	if err != nil {
		closeAll(child.ExtraFiles)

		return nil, nil, err
	}

	child.Args, child.Path = slices.Concat(args, []string{"--unshare-net", "--", child.Path, netnsArg}), program

	return child, raw, nil
}

// startBridged starts child with one end of a new socket pair as its extra file, and returns the other end.
func (e Enforcer) startBridged(ctx context.Context, child *exec.Cmd, raw []byte, scope string) (*net.UnixConn, error) {
	outer, inner, err := e.socketPair()
	if err != nil {
		return nil, fmt.Errorf("open the socket pair for the network namespace: %w", err)
	}

	child.ExtraFiles = slices.Concat([]*os.File{inner}, child.ExtraFiles)
	err = e.startInScope(ctx, child, raw, scope)
	_ = inner.Close() // the helper holds its own copy; with this one closed, the outer end reads the end of the helper

	if err != nil {
		return nil, errors.Join(err, outer.Close())
	}

	return outer, nil
}

// connectPorts returns the ports that the command connects to: the loopback ports of the plan and the proxy port.
func connectPorts(s spec) []int {
	if s.Port > 0 {
		return append(slices.Clone(s.Plan.Loopback), s.Port)
	}

	return s.Plan.Loopback
}

// socketPair returns the two ends of a new unix socket pair that keeps message boundaries: the first as a connection, the second as a file for a child.
func (e Enforcer) socketPair() (*net.UnixConn, *os.File, error) {
	fds, err := e.socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}

	outer, err := controlOf(os.NewFile(uintptr(fds[0]), "namespace bridge"))

	return outer, os.NewFile(uintptr(fds[1]), "namespace bridge"), err
}

// controlOf returns the unix connection of file, and closes file.
func controlOf(file *os.File) (*net.UnixConn, error) {
	conn, err := net.FileConn(file)
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, fmt.Errorf("open the namespace bridge: %w", err)
	}

	control, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, errors.Join(errors.New("the descriptor of the namespace bridge is not a unix socket"), conn.Close())
	}

	return control, nil
}

// send writes one message to the socket pair: the port, and the descriptor of conn when conn is not nil.
func send(control *net.UnixConn, port int, conn *net.TCPConn) error {
	body := binary.BigEndian.AppendUint16(nil, uint16(port)) //nolint:gosec // Start refuses a plan with a port outside 1 to 65535

	if conn == nil {
		_, err := control.Write(body)

		return err
	}

	raw, _ := conn.SyscallConn() //nolint:errcheck // only a connection that is nil has no descriptor

	var sent error

	err := raw.Control(func(fd uintptr) { _, _, sent = control.WriteMsgUnix(body, syscall.UnixRights(int(fd)), nil) })

	return errors.Join(err, sent)
}

// receive reads one message of the socket pair: the port, and the TCP connection of the descriptor when the message carries one.
func receive(control *net.UnixConn) (int, *net.TCPConn, error) {
	body, oob := make([]byte, portBytes), make([]byte, syscall.CmsgSpace(rightsBytes))

	n, oobn, _, _, err := control.ReadMsgUnix(body, oob)
	if err != nil {
		return 0, nil, err
	}

	if n != portBytes {
		return 0, nil, io.EOF
	}

	return int(binary.BigEndian.Uint16(body)), passedConn(oob[:oobn]), nil
}

// passedConn returns the TCP connection of the descriptor in the control data of a message, or nil when the message carries none.
func passedConn(oob []byte) *net.TCPConn {
	messages, err := syscall.ParseSocketControlMessage(oob)
	if err != nil || len(messages) == 0 {
		return nil
	}

	fds, err := syscall.ParseUnixRights(&messages[0])
	if err != nil || len(fds) == 0 {
		return nil
	}

	file := os.NewFile(uintptr(fds[0]), "bridged connection")
	conn, _ := net.FileConn(file) //nolint:errcheck // a descriptor that is no socket gives no connection
	_ = file.Close()              // the connection holds its own copy
	tcp, _ := conn.(*net.TCPConn) //nolint:errcheck // a descriptor that is no TCP connection gives none

	return tcp
}

// listenLoopback listens on the port on 127.0.0.1.
func listenLoopback(ctx context.Context, port int) (*net.TCPListener, error) {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", loopbackAddress(port))
	if err != nil {
		return nil, err
	}

	tcp, _ := ln.(*net.TCPListener) //nolint:errcheck // a tcp listen returns a TCP listener

	return tcp, nil
}

// pipe copies both ways between two connections until each side ended, then closes both.
func pipe(a, b *net.TCPConn) {
	done := make(chan struct{})

	go func() {
		copyHalf(a, b)
		close(done)
	}()

	copyHalf(b, a)
	<-done

	_ = a.Close() // both directions ended
	_ = b.Close() // both directions ended
}

// copyHalf copies from src to dst until src ends, then ends the write side of dst.
func copyHalf(dst, src *net.TCPConn) {
	_, _ = io.Copy(dst, src) //nolint:errcheck // a connection that breaks ends the copy
	_ = dst.CloseWrite()     //nolint:errcheck // a connection that broke has no reader to tell
}

// dialPipe connects to the port on 127.0.0.1 and copies between that connection and conn. A connect that fails closes conn.
func dialPipe(ctx context.Context, port int, conn *net.TCPConn) {
	target, err := (&net.Dialer{}).DialContext(ctx, "tcp4", loopbackAddress(port))
	if err != nil {
		_ = conn.Close() // the peer sees a closed connection, as for a port with no listener

		return
	}

	tcp, _ := target.(*net.TCPConn) //nolint:errcheck // a tcp dial returns a TCP connection
	pipe(conn, tcp)
}

// forward accepts connections on ln and hands each to the other side of the socket pair, with the port.
func forward(ln *net.TCPListener, control *net.UnixConn, port int) {
	for {
		conn, err := ln.AcceptTCP()
		if err != nil {
			return
		}

		_ = send(control, port, conn) //nolint:errcheck // a socket pair that ended drops the connection
		_ = conn.Close()              // the other side holds its own copy
	}
}

// hostBridge is the side of the socket pair outside the namespace. It connects each connection that the namespace helper hands over to the same port on
// 127.0.0.1 of the host, when the plan names the port. It holds the port of the command on the host from the start, so no other process takes it, and listens
// on it only when the helper says that the command listens. It then hands each connection in.
type hostBridge struct {
	control  *net.UnixConn
	connect  []int
	listen   int
	reserved *net.TCPListener
}

// reserve binds a socket to the port of the command on 127.0.0.1 of the host with bind and does not listen on it yet: no other process can take the port, and
// a connect to it is refused. A bridge with no such port reserves nothing.
func (b *hostBridge) reserve(bind func(port int) (*net.TCPListener, error)) error {
	if b.listen == 0 {
		return nil
	}

	var err error

	b.reserved, err = bind(b.listen)

	return err
}

// bindLoopback binds a socket to the port on 127.0.0.1 and does not listen on it.
func bindLoopback(port int) (*net.TCPListener, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	file := os.NewFile(uintptr(fd), "host port") // a socket that the kernel refused gives no file
	err = errors.Join(err, syscall.Bind(fd, &syscall.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}))

	ln, fileErr := net.FileListener(file)
	_ = file.Close() // the listener holds its own copy

	socket, _ := ln.(*net.TCPListener) //nolint:errcheck // a file that is no TCP socket gives no listener

	if err = errors.Join(err, fileErr); err != nil {
		_ = socket.Close() // the port is not held

		return nil, err
	}

	return socket, nil
}

// serve reads the socket pair until the namespace helper ends, then closes the port of the host and the socket pair.
func (b hostBridge) serve(ctx context.Context) {
	listens := false

	for {
		port, conn, err := receive(b.control)
		if err != nil {
			break
		}

		listens = b.handle(ctx, port, conn, listens)
	}

	_ = b.reserved.Close() // the command ended, so its port closes
	_ = b.control.Close()  // the namespace helper ended
}

// handle acts on one message: a connection to a port of the plan is connected to the host, any other connection is closed, and the word that the command
// listens makes the reserved port of the host listen once. It reports whether that port listens.
func (b hostBridge) handle(ctx context.Context, port int, conn *net.TCPConn, listens bool) bool {
	switch {
	case conn != nil && slices.Contains(b.connect, port):
		go dialPipe(ctx, port, conn)
	case conn != nil:
		_ = conn.Close() // the plan does not name the port
	case b.reserved != nil && port == b.listen && !listens:
		return b.open()
	}

	return listens
}

// open makes the reserved port of the host listen and hands each connection in. It reports whether the port listens.
func (b hostBridge) open() bool {
	raw, _ := b.reserved.SyscallConn() //nolint:errcheck // a reserved port has a descriptor

	var refused error

	err := raw.Control(func(fd uintptr) { refused = syscall.Listen(int(fd), syscall.SOMAXCONN) })
	if errors.Join(err, refused) != nil {
		return false
	}

	go forward(b.reserved, b.control, b.listen)

	return true
}

// runNamespace is the namespace helper: it bridges the ports of the spec over the socket pair, runs self as the Landlock helper with the same spec and the
// same standard files, and returns the exit code of the command. A command that did not start has its reason on stderr.
func runNamespace(specFile, controlFile *os.File, self string, stderr io.Writer) int {
	code, err := namespaceRun(specFile, controlFile, self)
	if err != nil {
		fmt.Fprintf(stderr, "beehest sandbox: %v. The command did not start.\n", err)
	}

	return code
}

// namespaceRun does the work of runNamespace and returns the exit code with the reason why the command did not start, if any.
func namespaceRun(specFile, controlFile *os.File, self string) (int, error) {
	raw, err := io.ReadAll(specFile)
	control, bridgeErr := controlOf(controlFile)

	var s spec

	if err := errors.Join(err, specFile.Close(), bridgeErr, json.Unmarshal(raw, &s)); err != nil {
		return helperFailed, fmt.Errorf("read the sandbox plan: %w", err)
	}

	listeners, err := listenEach(context.Background(), connectPorts(s))
	if err != nil {
		return helperFailed, err
	}

	bridgeInside(context.Background(), control, listeners, s.Plan.Listen)

	return runLandlocked(self, raw)
}

// listenEach listens on each of the ports on 127.0.0.1 and returns the listeners in the order of the ports.
func listenEach(ctx context.Context, ports []int) ([]*net.TCPListener, error) {
	listeners := make([]*net.TCPListener, 0, len(ports))

	for _, port := range ports {
		ln, err := listenLoopback(ctx, port)
		if err != nil {
			return nil, fmt.Errorf("listen on the loopback port %d inside the network namespace: %w", port, err)
		}

		listeners = append(listeners, ln)
	}

	return listeners, nil
}

// bridgeInside hands out each connection of the listeners, which hold the ports that the command connects to, with the port of its listener. For the port that
// the command listens on, it tells the host when the command listens and connects each connection that the host hands in.
func bridgeInside(ctx context.Context, control *net.UnixConn, listeners []*net.TCPListener, listen int) {
	for _, ln := range listeners {
		addr, _ := ln.Addr().(*net.TCPAddr) //nolint:errcheck // a TCP listener has a TCP address

		go forward(ln, control, addr.Port)
	}

	if listen != 0 {
		go announce(ctx, control, listen)
		go admit(ctx, control, listen)
	}
}

// announce waits until a connect to the port succeeds, then tells the other side of the socket pair that the command listens.
func announce(ctx context.Context, control *net.UnixConn, port int) {
	for {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", loopbackAddress(port))
		if err == nil {
			_ = conn.Close()             // the connect was the question
			_ = send(control, port, nil) //nolint:errcheck // a socket pair that ended has no host to tell

			return
		}

		if proc.Sleep(ctx, listenPoll) != nil {
			return
		}
	}
}

// admit connects each connection that the host hands in to the port that the command listens on.
func admit(ctx context.Context, control *net.UnixConn, port int) {
	for {
		_, conn, err := receive(control)
		if err != nil {
			return
		}

		if conn != nil {
			go dialPipe(ctx, port, conn)
		}
	}
}

// runLandlocked runs self as the Landlock helper with the spec text, in the process group and with the standard files of this process, and returns its exit code.
func runLandlocked(self string, raw []byte) (int, error) {
	child := exec.CommandContext(context.Background(), self, helperArg)
	child.Env = []string{}
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr //nolint:forbidigo // the namespace helper runs before main and writes to none of them: the command gets its own standard files

	err := New().runHelper(child, raw)

	var exited *exec.ExitError
	if errors.As(err, &exited) {
		return codeOf(exited), nil
	}

	if err != nil {
		return helperFailed, fmt.Errorf("start the sandbox helper: %w", err)
	}

	return 0, nil
}
