//go:build linux && (amd64 || arm64)

package landlock

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// childMarker is the argument that makes the helper test below act as the child that loads the filter.
const childMarker = "beehest-filter-child"

func TestRawCall_ReturnsTheErrorNumberOfTheKernel(t *testing.T) {
	t.Parallel()

	pid, err := rawCall(unix.SYS_GETPID, 0, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, uintptr(os.Getpid()), pid)

	_, err = rawCall(unix.SYS_CLOSE, ^uintptr(0), 0, nil)
	require.ErrorIs(t, err, unix.EBADF)
}

// flags are the two flags that a program may add to the type argument of socket(2).
const flags = unix.SOCK_NONBLOCK | unix.SOCK_CLOEXEC

// seccompCall is one system call as the filter sees it. high is the upper word of the protocol argument, which the kernel does not read.
type seccompCall struct {
	arch, number, domain, sotype, protocol, high uint32
}

// socketCall is a socket(2) call of the native interface.
func socketCall(domain, sotype, protocol uint32) seccompCall {
	return seccompCall{arch: auditArch, number: unix.SYS_SOCKET, domain: domain, sotype: sotype, protocol: protocol}
}

// answerOf gives call to the filter for abi and returns its answer.
func answerOf(t *testing.T, abi int, call seccompCall) int {
	t.Helper()

	program := socketProgram(abi)
	_, err := bpf.Assemble(program)
	require.NoError(t, err)

	vm, err := bpf.NewVM(program)
	require.NoError(t, err)

	// A seccomp_data is the number, the architecture, the instruction pointer and six 64-bit arguments. The test machine of the BPF interpreter reads
	// words in network order, so the words are written in that order.
	data := make([]byte, 64)
	binary.BigEndian.PutUint32(data[offsetNumber:], call.number)
	binary.BigEndian.PutUint32(data[offsetArch:], call.arch)
	binary.BigEndian.PutUint32(data[offsetDomain:], call.domain)
	binary.BigEndian.PutUint32(data[offsetType:], call.sotype)
	binary.BigEndian.PutUint32(data[offsetProtocol:], call.protocol)
	binary.BigEndian.PutUint32(data[offsetProtocol+wordSize:], call.high)

	got, err := vm.Run(data)
	require.NoError(t, err)

	return got
}

func TestSocketProgram_RefusesTheSocketsThatLandlockDoesNotSeeAtEveryABI(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		call seccompCall
		want uint32
	}{
		{"a TCP socket with protocol 0", socketCall(unix.AF_INET, unix.SOCK_STREAM, 0), allowed},
		{"a TCP socket with IPPROTO_TCP", socketCall(unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_TCP), allowed},
		{"a TCP socket of AF_INET6 with the two flags", socketCall(unix.AF_INET6, unix.SOCK_STREAM|flags, unix.IPPROTO_TCP), allowed},
		{"a TCP socket whose protocol has a high word", seccompCall{auditArch, unix.SYS_SOCKET, unix.AF_INET, unix.SOCK_STREAM, 0, 0xffffffff}, allowed},
		{"an MPTCP socket", socketCall(unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_MPTCP), refused},
		{"an MPTCP socket of AF_INET6 with the two flags", socketCall(unix.AF_INET6, unix.SOCK_STREAM|flags, unix.IPPROTO_MPTCP), refused},
		{"an MPTCP socket whose protocol has a high word", seccompCall{auditArch, unix.SYS_SOCKET, unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_MPTCP, 0xffffffff}, refused},
		{"an SCTP stream socket", socketCall(unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_SCTP), refused},
		{"an SMC socket of AF_INET", socketCall(unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_SMC), refused},
		{"an SCTP SOCK_SEQPACKET socket", socketCall(unix.AF_INET, unix.SOCK_SEQPACKET, unix.IPPROTO_SCTP), refused},
		{"an SCTP SOCK_SEQPACKET socket of AF_INET6 with the two flags", socketCall(unix.AF_INET6, unix.SOCK_SEQPACKET|flags, unix.IPPROTO_SCTP), refused},
		{"a SOCK_SEQPACKET socket with protocol 0", socketCall(unix.AF_INET, unix.SOCK_SEQPACKET, 0), refused},
		{"a DCCP socket", socketCall(unix.AF_INET, unix.SOCK_DCCP|flags, 0), refused},
		{"a SOCK_RDM socket", socketCall(unix.AF_INET6, unix.SOCK_RDM, 0), refused},
		{"a SOCK_PACKET socket", socketCall(unix.AF_INET, unix.SOCK_PACKET, 0), refused},
		{"an AF_SMC socket", socketCall(unix.AF_SMC, unix.SOCK_STREAM, 0), refused},
		{"an AF_RDS socket", socketCall(unix.AF_RDS, unix.SOCK_SEQPACKET, 0), refused},
		{"a UDP socket with protocol 0", socketCall(unix.AF_INET, unix.SOCK_DGRAM, 0), allowed},
		{"a UDP socket with IPPROTO_UDP and the two flags", socketCall(unix.AF_INET6, unix.SOCK_DGRAM|flags, unix.IPPROTO_UDP), allowed},
		{"a ping socket", socketCall(unix.AF_INET, unix.SOCK_DGRAM, unix.IPPROTO_ICMP), allowed},
		{"a ping socket of AF_INET6", socketCall(unix.AF_INET6, unix.SOCK_DGRAM, unix.IPPROTO_ICMPV6), allowed},
		{"a raw socket", socketCall(unix.AF_INET, unix.SOCK_RAW, unix.IPPROTO_TCP), allowed},
		{"an AF_NETLINK socket", socketCall(unix.AF_NETLINK, unix.SOCK_RAW, 0), allowed},
		{"io_uring_setup", seccompCall{arch: auditArch, number: unix.SYS_IO_URING_SETUP}, refused},
		{"another call", seccompCall{arch: auditArch, number: unix.SYS_GETPID, domain: unix.AF_UNIX}, allowed},
		{"a call of another interface", seccompCall{arch: auditArch + 1, number: unix.SYS_GETPID}, foreignCall},
		{"a call of the x32 interface", seccompCall{arch: auditArch, number: x32Flag | unix.SYS_GETPID}, foreignCall},
	}

	for _, abi := range []int{4, unixABI - 1, unixABI, unixABI + 2} {
		for _, c := range cases {
			t.Run(fmt.Sprintf("%s at ABI %d", c.name, abi), func(t *testing.T) {
				t.Parallel()

				assert.Equal(t, int(c.want), answerOf(t, abi, c.call))
			})
		}
	}
}

func TestSocketProgram_RefusesUnixAndTheOtherOddFamiliesOnlyBelowABI9(t *testing.T) {
	t.Parallel()

	for _, domain := range []uint32{unix.AF_UNIX, unix.AF_KEY, unix.AF_PACKET} {
		call := socketCall(domain, unix.SOCK_STREAM|flags, 0)

		assert.Equal(t, int(refused), answerOf(t, unixABI-1, call), "domain %d below ABI 9, where the kernel does not govern unix sockets", domain)
		assert.Equal(t, int(allowed), answerOf(t, unixABI, call), "domain %d from ABI 9, where the kernel governs unix sockets", domain)
	}
}

func TestInstall_EachStepThatFailsStopsTheInstallation(t *testing.T) {
	t.Parallel()

	failure := errors.New("refused")
	calls := []uintptr{}

	recording := func(by uintptr) filterKernel {
		return filterKernel{
			assemble: bpf.Assemble,
			call: func(number, _, _ uintptr, _ unsafe.Pointer) (uintptr, error) {
				calls = append(calls, number)
				if number == by {
					return 0, failure
				}

				return 0, nil
			},
		}
	}

	require.NoError(t, recording(0).install(unixABI))
	assert.Equal(t, []uintptr{unix.SYS_PRCTL, unix.SYS_SECCOMP}, calls)

	err := recording(unix.SYS_PRCTL).install(unixABI)
	require.ErrorIs(t, err, failure)
	require.ErrorContains(t, err, "no_new_privs")

	err = recording(unix.SYS_SECCOMP).install(unixABI)
	require.ErrorIs(t, err, failure)
	require.ErrorContains(t, err, "load the socket filter")

	broken := filterKernel{assemble: func([]bpf.Instruction) ([]bpf.RawInstruction, error) { return nil, failure }}
	err = broken.install(unixABI)
	require.ErrorIs(t, err, failure)
	assert.ErrorContains(t, err, "assemble the socket filter")
}

func TestInstall_APartialThreadSyncStopsTheInstallation(t *testing.T) {
	t.Parallel()

	const failedThread = 4242

	partial := filterKernel{
		assemble: bpf.Assemble,
		call: func(number, _, _ uintptr, _ unsafe.Pointer) (uintptr, error) {
			if number == unix.SYS_SECCOMP {
				return failedThread, nil
			}

			return 0, nil
		},
	}

	err := partial.install(unixABI)
	require.Error(t, err)
	assert.ErrorContains(t, err, "4242")
}

func TestInstall_AnErrorNumberWinsOverAThreadId(t *testing.T) {
	t.Parallel()

	failure := errors.New("refused")
	both := filterKernel{
		assemble: bpf.Assemble,
		call: func(number, _, _ uintptr, _ unsafe.Pointer) (uintptr, error) {
			if number == unix.SYS_SECCOMP {
				return 4242, failure
			}

			return 0, nil
		},
	}

	err := both.install(unixABI)
	require.ErrorIs(t, err, failure)
	assert.NotContains(t, err.Error(), "4242")
}

// filterChild runs a child of the test binary that loads the real filter of abi and then asks for each kind of socket, and returns what it printed. The
// test process itself stays unfiltered.
func filterChild(t *testing.T, abi int) string {
	t.Helper()

	self, err := os.Executable()
	require.NoError(t, err)

	out, err := exec.CommandContext(t.Context(), self, "-test.v", "-test.run=^TestHelperProcess_LoadsTheFilterAndOpensSockets$", childMarker, strconv.Itoa(abi)).CombinedOutput() //nolint:gosec // the program is the test binary
	require.NoError(t, err, string(out))

	return string(out)
}

func TestKernel_TheFilterRefusesAUnixSocketInAChildThatLoadedIt(t *testing.T) {
	t.Parallel()

	assert.Contains(t, filterChild(t, unixABI-1), "unix refused, mptcp sctp-stream sctp-seqpacket smc refused, tcp udp allowed")
}

func TestKernel_TheFilterOfABI9LeavesUnixSocketsAndRefusesTheOtherKindsInAChildThatLoadedIt(t *testing.T) {
	t.Parallel()

	assert.Contains(t, filterChild(t, unixABI), "unix allowed, mptcp sctp-stream sctp-seqpacket smc refused, tcp udp allowed")
}

func TestHelperProcess_LoadsTheFilterAndOpensSockets(t *testing.T) {
	t.Parallel()

	at := slices.Index(os.Args, childMarker)
	if at < 0 || len(os.Args) < at+2 {
		t.Skip("runs only as the child of the test above")
	}

	abi, err := strconv.Atoi(os.Args[at+1])
	require.NoError(t, err)
	require.NoError(t, newKernel().install(abi))

	for _, refusedKind := range [][3]int{
		{unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_MPTCP},
		{unix.AF_INET6, unix.SOCK_STREAM | unix.SOCK_CLOEXEC, unix.IPPROTO_SCTP},
		{unix.AF_INET, unix.SOCK_SEQPACKET | unix.SOCK_NONBLOCK, unix.IPPROTO_SCTP},
		{unix.AF_SMC, unix.SOCK_STREAM, 0},
	} {
		_, err := unix.Socket(refusedKind[0], refusedKind[1], refusedKind[2])
		require.ErrorIs(t, err, unix.EPERM, "socket %v under the filter of ABI %d", refusedKind, abi)
	}

	for _, allowedKind := range [][3]int{{unix.AF_INET, unix.SOCK_STREAM, 0}, {unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_TCP}, {unix.AF_INET, unix.SOCK_DGRAM, unix.IPPROTO_UDP}} {
		fd, err := unix.Socket(allowedKind[0], allowedKind[1], allowedKind[2])
		require.NoError(t, err, "socket %v under the filter of ABI %d", allowedKind, abi)
		require.NoError(t, unix.Close(fd))
	}

	unixResult := "unix allowed"

	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		require.ErrorIs(t, err, unix.EPERM)

		unixResult = "unix refused"
	} else {
		require.NoError(t, unix.Close(fd))
	}

	t.Log(unixResult + ", mptcp sctp-stream sctp-seqpacket smc refused, tcp udp allowed")
}
